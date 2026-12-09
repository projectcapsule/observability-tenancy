// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package readproxy

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-logr/logr"
	"go.yaml.in/yaml/v3"
)

func documentedSignalConfig(t *testing.T, filename string) Config {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "examples", filename))
	if err != nil {
		t.Fatal(err)
	}
	var values struct {
		Proxy struct {
			AuthorizationVerb string   `yaml:"authorizationVerb"`
			AllowedPaths      []string `yaml:"allowedPaths"`
			AllowedMethods    []string `yaml:"allowedMethods"`
			MaxTenants        int      `yaml:"maxTenants"`
		} `yaml:"proxy"`
	}
	if err := yaml.Unmarshal(data, &values); err != nil {
		t.Fatal(err)
	}
	c := testConfig()
	c.AuthorizationVerb = values.Proxy.AuthorizationVerb
	c.AllowedPaths = values.Proxy.AllowedPaths
	c.AllowedMethods = strings.Join(values.Proxy.AllowedMethods, ",")
	c.MaxTenants = values.Proxy.MaxTenants
	return c
}

func TestDocumentedTraceAndProfileHTTPGateways(t *testing.T) {
	for _, example := range []struct {
		file, verb, method, path, blocked, contentType string
		body                                           []byte
	}{
		{
			file: "tracing/tempo-read-proxy.values.yaml", verb: "query", method: http.MethodGet,
			path: "/api/traces/0123456789abcdef0123456789abcdef", blocked: "/ready", contentType: "application/protobuf",
		},
		{
			file: "profiling/pyroscope-read-proxy.values.yaml", verb: "query", method: http.MethodPost,
			path: "/querier.v1.QuerierService/SelectMergeStacktraces", blocked: "/push.v1.PusherService/Push",
			contentType: "application/proto", body: []byte{0x0a, 0x03, 0x00, 0x01, 0xff},
		},
		{
			file: "tracing/tempo-ingest-proxy.values.yaml", verb: "write-traces", method: http.MethodPost,
			path: "/v1/traces", blocked: "/api/search", contentType: "application/x-protobuf", body: []byte{0x0a, 0x02, 0x00, 0xff},
		},
		{
			file: "profiling/pyroscope-ingest-proxy.values.yaml", verb: "write-profiles", method: http.MethodPost,
			path: "/push.v1.PusherService/Push", blocked: "/querier.v1.QuerierService/ProfileTypes",
			contentType: "application/proto", body: []byte{0x0a, 0x02, 0x00, 0xff},
		},
	} {
		t.Run(example.file, func(t *testing.T) {
			c := documentedSignalConfig(t, example.file)
			if c.AuthorizationVerb != example.verb || c.MaxTenants != 1 {
				t.Fatal("example changed its single-org permission boundary")
			}
			var calls atomic.Int32
			responseBody := []byte{0x12, 0x01, 0xff}
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != example.path || r.Method != example.method || r.Header.Get(c.TenantHeader) != "a" {
					t.Error("upstream path, method or tenant changed")
				}
				if r.Header.Get("Content-Type") != example.contentType || r.Header.Get("Connect-Protocol-Version") != "1" {
					t.Error("HTTP/Connect content metadata changed")
				}
				if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
					t.Error("caller credentials reached the backend")
				}
				body, err := io.ReadAll(r.Body)
				if err != nil || !bytes.Equal(body, example.body) {
					t.Error("opaque protocol body changed")
				}
				w.Header().Set("Content-Type", example.contentType)
				_, _ = w.Write(responseBody)
			}))
			t.Cleanup(backend.Close)
			c.UpstreamURL = backend.URL
			for _, requestCase := range []struct {
				name, scope, path, grantVerb, token string
				want                                int
			}{
				{name: "allowed", scope: "a", path: example.path, grantVerb: example.verb, token: "valid", want: 200},
				{name: "wrong_org", scope: "c", path: example.path, grantVerb: example.verb, token: "valid", want: 403},
				{name: "no_federation", scope: "a|b", path: example.path, grantVerb: example.verb, token: "valid", want: 400},
				{name: "separate_permission", scope: "a", path: example.path, grantVerb: "unrelated", token: "valid", want: 403},
				{name: "query_never_grants_writes", scope: "a", path: example.path, grantVerb: "query", token: "valid", want: map[bool]int{true: 200, false: 403}[example.verb == "query"]},
				{name: "wrong_route", scope: "a", path: example.blocked, grantVerb: example.verb, token: "valid", want: 404},
				{name: "no_identity", scope: "a", path: example.path, grantVerb: example.verb, want: 401},
			} {
				t.Run(requestCase.name, func(t *testing.T) {
					store := configuredStore(c)
					grantConfig := c
					grantConfig.AuthorizationVerb = requestCase.grantVerb
					store.SetRole("Role", "ns", "reader", grantRole(grantConfig, "a", "b"))
					h, err := NewHandler(c, store, authFunc(fakeAuthenticator), logr.Discard(), nil)
					if err != nil {
						t.Fatal(err)
					}
					r := httptest.NewRequest(example.method, "http://proxy"+requestCase.path, bytes.NewReader(example.body))
					r.Header.Set(c.TenantHeader, requestCase.scope)
					r.Header.Set("Content-Type", example.contentType)
					r.Header.Set("Connect-Protocol-Version", "1")
					r.Header.Set("Cookie", "session=private")
					if requestCase.token != "" {
						r.Header.Set("Authorization", "Bearer "+requestCase.token)
					}
					before := calls.Load()
					response := httptest.NewRecorder()
					h.ServeHTTP(response, r)
					if response.Code != requestCase.want {
						t.Fatalf("status=%d, want %d: %s", response.Code, requestCase.want, response.Body)
					}
					if requestCase.want == 200 {
						if calls.Load() != before+1 || !bytes.Equal(response.Body.Bytes(), responseBody) {
							t.Fatal("successful forwarding changed response bytes")
						}
					} else if calls.Load() != before {
						t.Fatal("denied request reached the backend")
					}
				})
			}
		})
	}
}
