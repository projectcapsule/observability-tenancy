// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package ruledistributor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"sigs.k8s.io/yaml"
)

const DefaultRulerAPIPath = "/api/v1/rules"

type Client struct {
	Address string
	APIPath string
	HTTP    *http.Client
	// Workers share this cache, but each tenant has at most one reconciliation
	// in flight. The cache contains hashes, never notification credentials.
	cache map[string]applied
	mu    sync.Mutex
}

type applied struct{ input, remote [32]byte }

func NewClient(address, apiPath string) (*Client, error) {
	u, err := url.Parse(address)
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(address, "#") {
		return nil, fmt.Errorf("invalid fixed ruler URL")
	}

	apiPath = strings.TrimRight(apiPath, "/")
	if apiPath == "" || !strings.HasPrefix(apiPath, "/") || strings.HasPrefix(apiPath, "//") || strings.ContainsAny(apiPath, "\\%?#") || strings.ContainsFunc(apiPath, func(r rune) bool { return r <= 32 || r == 127 }) || path.Clean(apiPath) != apiPath {
		return nil, fmt.Errorf("ruler API path must be an absolute URL path without traversal, escapes, query or fragment")
	}

	return &Client{Address: strings.TrimRight(address, "/"), APIPath: apiPath, HTTP: &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, cache: map[string]applied{}}, nil
}

// Reconcile owns source-qualified groups carrying its org/scope metadata and
// the previous reserved namespaces retained for migration. It never enumerates,
// overwrites or deletes Alertmanager or user-created configuration.
//
//nolint:cyclop,gocognit,gocyclo // Keep ownership checks and the load-before-delete transaction in one reviewable sequence.
func (c *Client) Reconcile(ctx context.Context, tenant string, desired map[string][]json.RawMessage) error {
	for namespace, groups := range desired {
		if !IsManagedNamespace(namespace) {
			return fmt.Errorf("refusing unmanaged rule namespace")
		}

		for _, group := range groups {
			if _, err := groupName(group); err != nil {
				return err
			}

			if !ownsGroup(tenant, namespace, group) {
				return fmt.Errorf("desired rule group lacks matching controller ownership metadata")
			}
		}
	}

	raw, err := c.request(ctx, http.MethodGet, tenant, "", "", nil)
	if err != nil {
		return err
	}

	remote, err := decodeGroups(raw)
	if err != nil {
		return fmt.Errorf("invalid ruler rule index")
	}

	index := map[string]map[string]json.RawMessage{}
	unmanaged := map[string]map[string]bool{}

	for namespace, groups := range remote {
		if !IsManagedNamespace(namespace) {
			continue
		}

		index[namespace] = map[string]json.RawMessage{}

		for _, raw := range groups {
			name, err := groupName(raw)
			if err != nil {
				return err
			}

			if !ownsGroup(tenant, namespace, raw) {
				if unmanaged[namespace] == nil {
					unmanaged[namespace] = map[string]bool{}
				}

				unmanaged[namespace][name] = true

				continue
			}

			index[namespace][name] = raw
		}
	}
	// Detect all unowned name collisions before making any changes. Never adopt
	// a user's group just because its namespace matches a Kubernetes source.
	for namespace, groups := range desired {
		if !strings.Contains(namespace, "/") && len(groups) > 0 && len(unmanaged[namespace]) > 0 {
			return fmt.Errorf("refusing to claim rule namespace %q containing unmanaged groups", namespace)
		}

		for _, raw := range groups {
			name, _ := groupName(raw)
			if unmanaged[namespace][name] {
				return fmt.Errorf("refusing to overwrite unmanaged rule group %q in %q", name, namespace)
			}
		}
	}

	var namespaces []string
	for namespace := range desired {
		namespaces = append(namespaces, namespace)
	}

	sort.Strings(namespaces)

	changed := false

	for _, namespace := range namespaces {
		for _, group := range desired[namespace] {
			name, _ := groupName(group)
			key := tenant + "\x00" + namespace + "\x00" + name
			before, exists := index[namespace][name]

			saved, known := c.cached(key)
			if exists && (canonical(before) == canonical(group) || (known && saved.input == canonical(group) && saved.remote == canonical(before))) {
				continue
			}

			body, err := yaml.JSONToYAML(group)
			if err != nil {
				return err
			}

			if _, err = c.request(ctx, http.MethodPost, tenant, namespace, "", body); err != nil {
				return err
			}

			changed = true
		}
	}
	// No removals happen until every desired group has been successfully loaded.
	for namespace, groups := range index {
		wanted := map[string]bool{}

		for _, raw := range desired[namespace] {
			name, _ := groupName(raw)
			wanted[name] = true
		}

		for name := range groups {
			if wanted[name] {
				continue
			}

			if _, err = c.request(ctx, http.MethodDelete, tenant, namespace, name, nil); err != nil {
				return err
			}

			c.forget(tenant + "\x00" + namespace + "\x00" + name)

			changed = true
		}
	}

	if changed {
		raw, err = c.request(ctx, http.MethodGet, tenant, "", "", nil)
		if err != nil {
			return err
		}

		remote, err = decodeGroups(raw)
		if err != nil {
			return fmt.Errorf("invalid post-write ruler rule index")
		}
	}
	// Remember the server's canonical representation, including default fields.
	for namespace, groups := range desired {
		actual := map[string]json.RawMessage{}

		for _, raw := range remote[namespace] {
			name, _ := groupName(raw)
			actual[name] = raw
		}

		for _, raw := range groups {
			name, _ := groupName(raw)
			if value, ok := actual[name]; ok {
				c.remember(tenant+"\x00"+namespace+"\x00"+name, applied{canonical(raw), canonical(value)})
			}
		}
	}

	return nil
}

func (c *Client) cached(key string) (applied, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	value, ok := c.cache[key]

	return value, ok
}

func (c *Client) remember(key string, value applied) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.cache[key] = value
}
func (c *Client) forget(key string) { c.mu.Lock(); defer c.mu.Unlock(); delete(c.cache, key) }

func (c *Client) request(ctx context.Context, method, tenant, namespace, group string, body []byte) ([]byte, error) {
	if !ValidTenant(tenant) {
		return nil, fmt.Errorf("invalid tenant")
	}

	endpoint := c.Address + c.APIPath
	if namespace != "" {
		endpoint += "/" + url.PathEscape(namespace)
	}

	if group != "" {
		endpoint += "/" + url.PathEscape(group)
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	req.Header.Set("X-Scope-Orgid", tenant)

	if body != nil {
		req.Header.Set("Content-Type", "application/yaml")
	}

	response, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ruler request failed")
	}
	defer response.Body.Close()

	if response.StatusCode == http.StatusNotFound && method == http.MethodGet {
		return []byte("{}"), nil
	}

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))

		return nil, fmt.Errorf("ruler request returned HTTP %d", response.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(response.Body, 32<<20))

	return raw, err
}

func decodeGroups(raw []byte) (map[string][]json.RawMessage, error) {
	converted, err := yaml.YAMLToJSON(raw)
	if err != nil {
		return nil, err
	}

	var result map[string][]json.RawMessage
	if err = json.Unmarshal(converted, &result); err != nil {
		return nil, err
	}

	if result == nil {
		result = map[string][]json.RawMessage{}
	}

	return result, nil
}

func groupName(raw json.RawMessage) (string, error) {
	var group struct {
		Name string `json:"name"`
	}

	err := json.Unmarshal(raw, &group)
	if err != nil || group.Name == "" || group.Name == "." || group.Name == parentSegment || strings.ContainsAny(group.Name, "/\\%") || strings.ContainsFunc(group.Name, func(r rune) bool { return r < 32 || r == 127 }) {
		return "", fmt.Errorf("invalid rule group")
	}

	return group.Name, nil
}

func canonical(raw json.RawMessage) [32]byte {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return sha256.Sum256(raw)
	}

	encoded, err := json.Marshal(value)
	if err != nil {
		return sha256.Sum256(raw)
	}

	return sha256.Sum256(encoded)
}

// ownsGroup recognizes readable source groups by the existing controller-set
// labels. A source-shaped namespace alone must not adopt a user's rule group.
func ownsGroup(tenant, namespace string, raw json.RawMessage) bool {
	if isLegacyNamespace(namespace) {
		return true
	}

	if !isSourceNamespace(namespace) {
		return false
	}

	var group struct {
		Rules []struct {
			Labels map[string]string `json:"labels"`
		} `json:"rules"`
	}
	if json.Unmarshal(raw, &group) != nil || len(group.Rules) == 0 {
		return false
	}

	for _, rule := range group.Rules {
		if rule.Labels[ownershipOrgLabel] != tenant {
			return false
		}

		switch rule.Labels[ownershipScopeLabel] {
		case scopeWorkload, scopeShared, scopeTargeted:
		default:
			return false
		}
	}

	return true
}
