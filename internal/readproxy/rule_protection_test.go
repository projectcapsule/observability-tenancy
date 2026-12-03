// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package readproxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-logr/logr"
)

func TestFlatControllerNamespacesStayReadOnly(t *testing.T) {
	index := `{"health":[{"name":"application","rules":[{"alert":"Down","expr":"up == 0","labels":{"mimir_org":"a","rule_scope":"shared"}}]}],"applications":[{"name":"custom","rules":[{"record":"custom_series","expr":"vector(1)"}]}],"other-org":[{"name":"foreign","rules":[{"record":"foreign_series","expr":"vector(1)","labels":{"mimir_org":"b","rule_scope":"shared"}}]}]}`
	for _, tc := range []struct {
		name, method, path, role string
		status, checks, writes   int
	}{
		{"read source", "GET", "/prometheus/config/v1/rules/health", "", 200, 0, 0},
		{"replace source group", "POST", "/prometheus/config/v1/rules/health", "grafana-admin", 403, 1, 0},
		{"delete source group", "DELETE", "/prometheus/config/v1/rules/health/application", "grafana-admin", 403, 1, 0},
		{"delete source namespace", "DELETE", "/prometheus/config/v1/rules/health", "grafana-editor", 403, 1, 0},
		{"encoded source name", "DELETE", "/prometheus/config/v1/rules/%68ealth", "grafana-admin", 403, 1, 0},
		{"new custom namespace", "POST", "/prometheus/config/v1/rules/new-custom", "grafana-editor", 200, 1, 1},
		{"update user namespace", "POST", "/prometheus/config/v1/rules/applications", "grafana-editor", 200, 1, 1},
		{"delete user group", "DELETE", "/prometheus/config/v1/rules/applications/custom", "grafana-editor", 200, 1, 1},
		{"wrong-org labels do not claim a group", "DELETE", "/prometheus/config/v1/rules/other-org/foreign", "grafana-admin", 200, 1, 1},
		{"reader rejected before lookup", "POST", "/prometheus/config/v1/rules/health", "", 403, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checks, writes := 0, 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Scope-OrgID") != "a" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Proxy-Authorization") != "" {
					t.Error("scope or credentials leaked in ownership check/write")
				}
				if r.Method == http.MethodGet && r.URL.Path == "/prometheus/config/v1/rules" {
					checks++
					_, _ = io.WriteString(w, index)
					return
				}
				if r.Method != http.MethodGet {
					writes++
				}
				_, _ = io.WriteString(w, "ok")
			}))
			defer upstream.Close()
			c := testConfig()
			c.UpstreamURL, c.EnableAlertingManagement = upstream.URL, true
			h, err := NewHandler(c, managerStore(c, tc.role), authFunc(fakeAuthenticator), logr.Discard(), nil)
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(tc.method, "http://proxy"+tc.path, strings.NewReader(`{"name":"custom","rules":[{"record":"custom_series","expr":"vector(1)"}]}`))
			r.Header.Set("Authorization", "Bearer valid")
			r.Header.Set(c.TenantHeader, "a")
			r.Header.Set("Cookie", "private-session")
			r.Header.Set("Proxy-Authorization", "private-token")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status || checks != tc.checks || writes != tc.writes {
				t.Fatalf("status/checks/writes=%d/%d/%d want=%d/%d/%d body=%s", w.Code, checks, writes, tc.status, tc.checks, tc.writes, w.Body)
			}
		})
	}
}

func TestOwnershipLookupFailureCannotReachAWriteOrFollowARedirect(t *testing.T) {
	for _, tc := range []struct {
		name, index    string
		upstream, want int
	}{
		{"missing index", "", 404, 200},
		{"backend failure", "", 500, 502},
		{"malformed index", "not-an-index", 200, 502},
		{"duplicate fields", "health: []\nhealth: []\n", 200, 502},
		{"redirect", "", 302, 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			redirects, writes := 0, 0
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirects++ }))
			defer target.Close()
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					writes++
					return
				}
				w.Header().Set("Location", target.URL)
				w.WriteHeader(tc.upstream)
				_, _ = io.WriteString(w, tc.index)
			}))
			defer upstream.Close()
			c := testConfig()
			c.UpstreamURL, c.EnableAlertingManagement = upstream.URL, true
			h, err := NewHandler(c, managerStore(c, "grafana-admin"), authFunc(fakeAuthenticator), logr.Discard(), nil)
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest("DELETE", "http://proxy/prometheus/config/v1/rules/custom", nil)
			r.Header.Set("Authorization", "Bearer valid")
			r.Header.Set(c.TenantHeader, "a")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			wantWrites := 0
			if tc.want == 200 {
				wantWrites = 1
			}
			if w.Code != tc.want || writes != wantWrites || redirects != 0 {
				t.Fatalf("status/writes/redirects=%d/%d/%d", w.Code, writes, redirects)
			}
		})
	}
}

func TestUIRulesCannotForgeControllerOwnership(t *testing.T) {
	for _, scope := range []string{"workload", "shared", "targeted"} {
		t.Run(scope, func(t *testing.T) {
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
			defer upstream.Close()
			c := testConfig()
			c.UpstreamURL, c.EnableAlertingManagement = upstream.URL, true
			h, err := NewHandler(c, managerStore(c, "grafana-admin"), authFunc(fakeAuthenticator), logr.Discard(), nil)
			if err != nil {
				t.Fatal(err)
			}
			body := `{"name":"forged","rules":[{"record":"forged_series","expr":"vector(1)","labels":{"mimir_org":"a","rule_scope":"` + scope + `"}}]}`
			r := httptest.NewRequest("POST", "http://proxy/prometheus/config/v1/rules/custom", strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer valid")
			r.Header.Set(c.TenantHeader, "a")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 400 || calls != 0 {
				t.Fatalf("forged ownership reached backend: %d %d", w.Code, calls)
			}
		})
	}
}
