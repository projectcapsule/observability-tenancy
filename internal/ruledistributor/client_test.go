// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package ruledistributor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestConfiguredAPIPathPreservesTenantAndEscapedNames(t *testing.T) {
	for _, apiPath := range []string{DefaultRulerAPIPath, "/prometheus/config/v1/rules", "/custom/rules"} {
		t.Run(apiPath, func(t *testing.T) {
			var requests int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				if got, want := r.URL.EscapedPath(), "/gateway"+apiPath+"/apps%2Frules/application%20rules"; got != want {
					t.Errorf("request path = %q, want %q", got, want)
				}
				if r.Header.Get("X-Scope-OrgID") != "team-a" || r.Header.Get("Content-Type") != "application/yaml" {
					t.Error("tenant or YAML request headers missing")
				}
				w.WriteHeader(http.StatusAccepted)
			}))
			defer server.Close()
			client, err := NewClient(server.URL+"/gateway/", apiPath+"/")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := client.request(context.Background(), http.MethodPost, "team-a", "apps/rules", "application rules", []byte("name: application rules\n")); err != nil {
				t.Fatal(err)
			}
			if requests != 1 {
				t.Fatalf("sent %d requests, want 1", requests)
			}
		})
	}
}

func TestRejectInvalidRulerAddressOrAPIPath(t *testing.T) {
	for _, address := range []string{"", "/relative", "file:///tmp/rules", "https://user:pass@example.test", "https://example.test?", "https://example.test?path=x", "https://example.test#", "https://example.test#rules"} {
		if _, err := NewClient(address, DefaultRulerAPIPath); err == nil {
			t.Errorf("accepted invalid ruler URL %q", address)
		}
	}
	for _, apiPath := range []string{"", "/", "rules", "https://other.test/rules", "//other.test/rules", "/api/../rules", "/api/./rules", "/api//rules", "/api/%2e%2e/rules", "/api\\rules", "/api/rules?tenant=other", "/api/rules#fragment", "/api/ru\nles", "/api/rules "} {
		if _, err := NewClient("https://ruler.example.test", apiPath); err == nil {
			t.Errorf("accepted invalid ruler API path %q", apiPath)
		}
	}
}
