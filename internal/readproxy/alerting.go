// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package readproxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"sigs.k8s.io/yaml"
)

type alertingRoute struct {
	known, allowed, singleTenant, manage, encodedRuleRead, protected bool
	rewrite                                                          string
	ruleNamespace                                                    string
}

//nolint:nestif // Keep tenant ownership and federation validation adjacent before forwarding management writes.
func validateManagementBody(r *http.Request, route alertingRoute) error {
	if r.Method != http.MethodPost {
		return nil
	}

	configuration := route.rewrite == alertmanagerConfigAPIPath

	ruler := strings.HasPrefix(r.URL.Path, "/prometheus/config/v1/rules/")
	if !configuration && !ruler {
		return nil
	}

	const limit = 2 << 20

	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil || len(raw) > limit {
		return fmt.Errorf("alerting configuration exceeds the request limit")
	}

	_ = r.Body.Close()

	converted, err := yaml.YAMLToJSONStrict(raw)
	if err != nil {
		return fmt.Errorf("invalid alerting configuration")
	}

	var value map[string]any
	if json.Unmarshal(converted, &value) != nil || value == nil {
		return fmt.Errorf("invalid alerting configuration")
	}

	if ruler {
		name, ok := value["name"].(string)
		if _, valid := safeRulePart(url.PathEscape(name), false); !ok || !valid {
			return fmt.Errorf("rule group names cannot contain path control characters")
		}

		if tenants, exists := value["source_tenants"]; exists && tenants != nil {
			if list, ok := tenants.([]any); !ok || len(list) > 0 {
				return fmt.Errorf("federated rule groups are not permitted")
			}
		}

		rules, _ := value["rules"].([]any)
		for _, rawRule := range rules {
			rule, _ := rawRule.(map[string]any)
			labels, _ := rule["labels"].(map[string]any)
			org, _ := labels[ownershipOrgLabel].(string)

			scope, _ := labels[ownershipScopeLabel].(string)
			if org != "" && (scope == scopeWorkload || scope == scopeShared || scope == scopeTargeted) {
				return fmt.Errorf("controller ownership labels are reserved")
			}
		}
	}

	if configuration {
		if err = rejectFileReferences(value); err != nil {
			return err
		}
	}

	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.ContentLength = int64(len(raw))
	r.TransferEncoding = nil
	r.Header.Del("Transfer-Encoding")

	return nil
}

//nolint:cyclop,gocognit,nestif // Embedded configuration must receive the same recursive server-file reference checks.
func rejectFileReferences(value any) error {
	switch current := value.(type) {
	case map[string]any:
		for key, entry := range current {
			if key == "template_files" {
				files, ok := entry.(map[string]any)
				if !ok && entry != nil {
					return fmt.Errorf("invalid notification templates")
				}

				for name := range files {
					if name == "" || name == "." || name == parentSegment || strings.ContainsAny(name, "/\\") {
						return fmt.Errorf("notification template names cannot reference server paths")
					}
				}

				continue
			}

			if strings.HasSuffix(key, "_file") || strings.HasSuffix(key, "_files") {
				return fmt.Errorf("server-side file references are not permitted")
			}

			if key == "templates" {
				if names, ok := entry.([]any); ok {
					for _, raw := range names {
						if name, ok := raw.(string); ok && (strings.ContainsAny(name, "/\\") || name == parentSegment || name == ".") {
							return fmt.Errorf("notification templates cannot reference server paths")
						}
					}
				}
			}

			if key == "alertmanager_config" {
				if text, ok := entry.(string); ok {
					converted, err := yaml.YAMLToJSONStrict([]byte(text))
					if err != nil {
						return fmt.Errorf("invalid notification configuration")
					}

					var decoded any
					if json.Unmarshal(converted, &decoded) != nil {
						return fmt.Errorf("invalid notification configuration")
					}

					if err = rejectFileReferences(decoded); err != nil {
						return err
					}

					continue
				}
			}

			if err := rejectFileReferences(entry); err != nil {
				return err
			}
		}
	case []any:
		for _, entry := range current {
			if err := rejectFileReferences(entry); err != nil {
				return err
			}
		}
	}

	return nil
}

func gitRuleNamespace(value string) bool {
	if strings.HasPrefix(value, "git-") {
		return true
	}

	for _, prefix := range []string{"infrastructure-operators", "infrastructure-virtualization", "tenant-workloads", "tenant-shared"} {
		if value == prefix || strings.HasPrefix(value, prefix+"/") {
			return true
		}
	}

	return false
}

func safeRulePart(raw string, legacyRead bool) (string, bool) {
	value, err := url.PathUnescape(raw)
	if err != nil || value == "" || strings.ContainsAny(value, "\\%\r\n\x00") || strings.ContainsFunc(value, func(r rune) bool { return r < 32 || r == 127 }) {
		return "", false
	}

	if !legacyRead && strings.Contains(value, "/") {
		return "", false
	}

	for part := range strings.SplitSeq(value, "/") {
		if part == "" || part == "." || part == parentSegment {
			return "", false
		}
	}

	return value, true
}

//nolint:nestif // Keep the explicit method/path permission matrix in one auditable function.
func classifyAlerting(r *http.Request) alertingRoute {
	const ruler = "/prometheus/config/v1/rules"

	path := r.URL.EscapedPath()

	read := r.Method == http.MethodGet
	if path == "/prometheus/api/v1/rules" || path == "/prometheus/api/v1/alerts" {
		return alertingRoute{known: true, allowed: read, singleTenant: true}
	}

	if path == ruler {
		return alertingRoute{known: true, allowed: read, singleTenant: true}
	}

	if strings.HasPrefix(path, ruler+"/") {
		route := alertingRoute{known: true, singleTenant: true}

		parts := strings.Split(strings.TrimPrefix(path, ruler+"/"), "/")
		if len(parts) < 1 || len(parts) > 2 {
			return route
		}

		namespace, valid := safeRulePart(parts[0], read)
		if !valid {
			return route
		}

		if len(parts) == 2 {
			if _, valid = safeRulePart(parts[1], false); !valid {
				return route
			}
		}

		route.allowed = read || (r.Method == http.MethodPost && len(parts) == 1) || r.Method == http.MethodDelete
		route.manage = !read
		route.encodedRuleRead = read
		route.protected = !read && gitRuleNamespace(namespace)
		route.ruleNamespace = namespace

		return route
	}
	// Grafana's external-AM config proxy can preserve the datasource base path.
	// Normalize these exact aliases only; Mimir's config API itself is at root.
	if path == alertmanagerConfigAPIPath || path == "/alertmanager/api/v1/alerts" || path == "/alertmanager/config/api/v1/alerts" {
		return alertingRoute{known: true, allowed: read || r.Method == http.MethodPost, singleTenant: true, manage: true, rewrite: alertmanagerConfigAPIPath}
	}

	if path == "/alertmanager/api/v2/alerts" || path == "/alertmanager/api/v2/alerts/groups" || path == "/alertmanager/api/v2/receivers" || path == "/alertmanager/api/v2/status" {
		return alertingRoute{known: true, allowed: read, singleTenant: true}
	}

	if path == "/alertmanager/api/v2/silences" {
		return alertingRoute{known: true, allowed: read || r.Method == http.MethodPost, singleTenant: true, manage: !read}
	}

	if after, ok := strings.CutPrefix(path, "/alertmanager/api/v2/silence/"); ok {
		_, valid := safeRulePart(after, false)

		return alertingRoute{known: true, allowed: valid && (read || r.Method == http.MethodDelete), singleTenant: true, manage: !read}
	}

	return alertingRoute{}
}

// Status is needed by Grafana's connection check. Never return the underlying
// notification configuration or shared Alertmanager peer addresses to readers.
func sanitizeAlertmanagerStatus(response *http.Response) error {
	if response.StatusCode != http.StatusOK || !strings.HasSuffix(response.Request.URL.Path, "/alertmanager/api/v2/status") {
		return nil
	}

	raw, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	_ = response.Body.Close()

	if err != nil || len(raw) > 1<<20 {
		return fmt.Errorf("invalid Alertmanager status response")
	}

	var value map[string]json.RawMessage
	if json.Unmarshal(raw, &value) != nil {
		return fmt.Errorf("invalid Alertmanager status response")
	}

	safe := map[string]json.RawMessage{"config": json.RawMessage(`{"original":""}`)}

	for _, key := range []string{"versionInfo", "uptime"} {
		if v, exists := value[key]; exists {
			safe[key] = v
		}
	}

	if raw, exists := value["cluster"]; exists {
		cluster, err := sanitizedClusterStatus(raw)
		if err != nil {
			return err
		}

		if cluster != nil {
			safe["cluster"] = cluster
		}
	}

	encoded, err := json.Marshal(safe)
	if err != nil {
		return err
	}

	response.Body = io.NopCloser(bytes.NewReader(encoded))
	response.ContentLength = int64(len(encoded))
	response.Header.Set("Content-Length", strconv.Itoa(len(encoded)))
	response.Header.Del("ETag")

	return nil
}

func sanitizedClusterStatus(raw json.RawMessage) (json.RawMessage, error) {
	var cluster map[string]json.RawMessage
	if json.Unmarshal(raw, &cluster) != nil {
		return nil, nil //nolint:nilerr // Omit malformed optional cluster data, preserving status redaction behavior.
	}

	status, ok := cluster["status"]
	if !ok {
		return nil, nil
	}

	encoded, err := json.Marshal(map[string]json.RawMessage{"status": status})
	if err != nil {
		return nil, fmt.Errorf("invalid Alertmanager cluster status: %w", err)
	}

	return encoded, nil
}
