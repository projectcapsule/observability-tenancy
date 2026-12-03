// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package grafanaorgsync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

const providerPath = "/api/v1/sso-settings/generic_oauth"

var ErrOrganizationNotFound = errors.New("grafana organization not found")

type Organization struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}
type Provider struct {
	Settings map[string]any `json:"settings"`
}
type API interface {
	Organization(ctx context.Context, name string) (Organization, error)
	Provider(context.Context) (Provider, error)
	Update(ctx context.Context, provider Provider) error
}
type Client struct {
	baseURL, credentialsFile string
	httpClient               *http.Client
}

func NewClient(c Config) *Client {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		base = &http.Transport{Proxy: http.ProxyFromEnvironment}
	}

	transport := base.Clone()
	transport.MaxConnsPerHost = 8
	transport.MaxIdleConnsPerHost = 8

	return &Client{baseURL: strings.TrimRight(c.GrafanaURL, "/"), credentialsFile: c.CredentialsFile, httpClient: &http.Client{Transport: transport, Timeout: c.RequestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c *Client) Organization(ctx context.Context, name string) (Organization, error) {
	var org Organization

	err := c.request(ctx, http.MethodGet, "/api/orgs/name/"+url.PathEscape(name), nil, &org)
	if err != nil {
		return org, err
	}

	if org.ID <= 0 || org.Name != name {
		return org, errors.New("grafana returned an unexpected organization identity")
	}

	return org, nil
}

func (c *Client) Provider(ctx context.Context) (Provider, error) {
	var p Provider

	err := c.request(ctx, http.MethodGet, providerPath, nil, &p)

	return p, err
}

func (c *Client) Update(ctx context.Context, p Provider) error {
	return c.request(ctx, http.MethodPut, providerPath, p, nil)
}

func (c *Client) request(ctx context.Context, method, path string, body any, result any) error {
	credentials, err := readFile(c.credentialsFile, 1<<20)
	if err != nil {
		return fmt.Errorf("read Grafana credentials: %w", err)
	}

	var auth struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err = json.Unmarshal(credentials, &auth); err != nil || auth.Username == "" || auth.Password == "" {
		return errors.New("grafana credentials must contain nonempty username and password strings")
	}

	var input io.Reader

	if body != nil {
		data, encodeErr := json.Marshal(body)
		if encodeErr != nil {
			return fmt.Errorf("encode Grafana request: %w", encodeErr)
		}

		input = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, input)
	if err != nil {
		return errors.New("construct Grafana request")
	}

	req.SetBasicAuth(auth.Username, auth.Password)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	response, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("grafana API request failed: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode == http.StatusNotFound && strings.HasPrefix(path, "/api/orgs/name/") {
		return ErrOrganizationNotFound
	}

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("grafana API %s failed with HTTP %d", method, response.StatusCode)
	}

	if result != nil {
		if err = json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(result); err != nil {
			return errors.New("decode Grafana API response")
		}
	}

	return nil
}

func readFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}

	if int64(len(data)) > limit {
		return nil, errors.New("configuration file exceeds size limit")
	}

	return data, nil
}
