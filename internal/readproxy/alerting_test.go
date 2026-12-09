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
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/types"
)

func managerStore(c Config, role string) *Store {
	s := configuredStore(c)
	if role != "" {
		s.SetRole("Role", "ns", "manager", []rbacv1.PolicyRule{{APIGroups: []string{c.AuthorizationGroup}, Resources: []string{c.AuthorizationResource}, ResourceNames: []string{"a"}, Verbs: []string{role}}})
		s.SetBinding(grantBinding("ns", "manager-binding", "Role", "manager", userSubject("alice")))
	}
	return s
}

func TestAlertingGatewaySeparatesQueryAndManagementCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name, role, method, path, scope string
		status                          int
	}{
		{"reader active alerts", "", "GET", "/alertmanager/api/v2/alerts", "a", 200},
		{"reader rules", "", "GET", "/prometheus/config/v1/rules", "a", 200},
		{"reader cannot read contact secrets", "", "GET", "/api/v1/alerts", "a", 403},
		{"reader cannot create rule", "", "POST", "/prometheus/config/v1/rules/custom", "a", 403},
		{"reader cannot create silence", "", "POST", "/alertmanager/api/v2/silences", "a", 403},
		{"editor create rule", "grafana-editor", "POST", "/prometheus/config/v1/rules/custom", "a", 200},
		{"admin create rule", "grafana-admin", "POST", "/prometheus/config/v1/rules/custom", "a", 200},
		{"editor delete custom rule", "grafana-editor", "DELETE", "/prometheus/config/v1/rules/custom/my-rule", "a", 200},
		{"editor contact config", "grafana-editor", "POST", "/api/v1/alerts", "a", 200},
		{"admin Grafana config alias", "grafana-admin", "GET", "/alertmanager/config/api/v1/alerts", "a", 200},
		{"editor silence", "grafana-editor", "POST", "/alertmanager/api/v2/silences", "a", 200},
		{"editor expires silence", "grafana-editor", "DELETE", "/alertmanager/api/v2/silence/id", "a", 200},
		{"admin cannot overwrite git rules", "grafana-admin", "POST", "/prometheus/config/v1/rules/git-workload-apps-abc", "a", 403},
		{"admin cannot delete git namespace", "grafana-admin", "DELETE", "/prometheus/config/v1/rules/git-shared-common", "a", 403},
		{"admin cannot overwrite static infra", "grafana-admin", "POST", "/prometheus/config/v1/rules/infrastructure-operators", "a", 403},
		{"encoded git prefix protected", "grafana-admin", "POST", "/prometheus/config/v1/rules/%67it-shared-common", "a", 403},
		{"legacy infra groups can be read", "", "GET", "/prometheus/config/v1/rules/infrastructure-operators%2Fobservability-system%2Fkps", "a", 200},
		{"source namespace can be read", "", "GET", "/prometheus/config/v1/rules/observability-system%2Fworkload-health", "a", 200},
		{"source group can be read", "", "GET", "/prometheus/config/v1/rules/observability-system%2Fworkload-health/application", "a", 200},
		{"source namespace cannot be overwritten", "grafana-admin", "POST", "/prometheus/config/v1/rules/observability-system%2Fworkload-health", "a", 405},
		{"source namespace cannot be deleted", "grafana-admin", "DELETE", "/prometheus/config/v1/rules/observability-system%2Fworkload-health", "a", 405},
		{"source group cannot be deleted", "grafana-admin", "DELETE", "/prometheus/config/v1/rules/observability-system%2Fworkload-health/application", "a", 405},
		{"legacy infra cannot be edited", "grafana-admin", "POST", "/prometheus/config/v1/rules/infrastructure-operators%2Fobservability-system%2Fkps", "a", 405},
		{"no alert injection", "grafana-admin", "POST", "/alertmanager/api/v2/alerts", "a", 405},
		{"no tenant config deletion", "grafana-admin", "DELETE", "/api/v1/alerts", "a", 405},
		{"no backend enumeration", "grafana-admin", "GET", "/multitenant_alertmanager/configs", "a", 404},
		{"no federation for alerts", "grafana-admin", "GET", "/alertmanager/api/v2/alerts", "a|b", 400},
		{"no federation for rules", "grafana-admin", "GET", "/prometheus/config/v1/rules", "a|a", 400},
		{"no federation for evaluated rules", "grafana-admin", "GET", "/prometheus/api/v1/rules", "a|b", 400},
		{"no federation for evaluated alerts", "grafana-admin", "GET", "/prometheus/api/v1/alerts", "a|b", 400},
		{"rule status is read only", "grafana-admin", "POST", "/prometheus/api/v1/rules", "a", 405},
		{"no cross-org writes", "grafana-admin", "POST", "/prometheus/config/v1/rules/custom", "b", 403},
		{"no traversal", "grafana-admin", "DELETE", "/prometheus/config/v1/rules/custom/%2e%2e", "a", 405},
		{"no encoded write slash", "grafana-admin", "POST", "/prometheus/config/v1/rules/custom%2F..%2Fgit-shared-common", "a", 405},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.method != http.MethodGet && r.Method == http.MethodGet && r.URL.Path == "/prometheus/config/v1/rules" {
					_, _ = io.WriteString(w, "{}")
					return
				}
				calls++
				if r.Header.Get("X-Scope-OrgID") != "a" {
					t.Error("wrong upstream scope")
				}
				if r.Header.Get("Authorization") != "" {
					t.Error("OAuth token leaked upstream")
				}
				if strings.Contains(tc.path, "config/api/v1/alerts") && r.URL.Path != "/api/v1/alerts" {
					t.Error("Grafana config alias not normalized")
				}
				_, _ = io.WriteString(w, "ok")
			}))
			defer upstream.Close()
			c := testConfig()
			c.UpstreamURL = upstream.URL
			c.EnableAlertingManagement = true
			h, err := NewHandler(c, managerStore(c, tc.role), authFunc(fakeAuthenticator), logr.Discard(), nil)
			if err != nil {
				t.Fatal(err)
			}
			body := `{"name":"custom","rules":[{"alert":"Down","expr":"up==0"}]}`
			if strings.Contains(tc.path, "api/v1/alerts") {
				body = `{"alertmanager_config":{"route":{"receiver":"default"},"receivers":[{"name":"default"}]}}`
			}
			r := httptest.NewRequest(tc.method, "http://proxy"+tc.path, strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer valid")
			r.Header.Set("X-Scope-OrgID", tc.scope)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("status=%d want=%d body=%s", w.Code, tc.status, w.Body)
			}
			if tc.status != 200 && calls != 0 {
				t.Fatal("rejected request reached Mimir")
			}
		})
	}
}

func TestAlertingManagementRevocationUsesSameInformerProjection(t *testing.T) {
	c := testConfig()
	c.EnableAlertingManagement = true
	s := managerStore(c, "grafana-admin")
	alice := Identity{Username: "alice"}
	if !s.CanManage(alice, []string{"a"}) {
		t.Fatal("admin grant missing")
	}
	s.DeleteBinding(types.NamespacedName{Namespace: "ns", Name: "manager-binding"})
	if s.CanManage(alice, []string{"a"}) {
		t.Fatal("revoked manager retained")
	}
	if !s.Allows(alice, []string{"a"}) {
		t.Fatal("independent reader grant removed")
	}
}

func TestAlertmanagerStatusCannotLeakNotificationSecretsOrPeerAddresses(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"config":{"original":"secret-webhook"},"cluster":{"status":"ready","peers":[{"address":"private-address"}]},"uptime":"now","versionInfo":{"version":"1"}}`)
	}))
	defer upstream.Close()
	c := testConfig()
	c.UpstreamURL = upstream.URL
	c.EnableAlertingManagement = true
	h, err := NewHandler(c, managerStore(c, ""), authFunc(fakeAuthenticator), logr.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "http://proxy/alertmanager/api/v2/status", nil)
	r.Header.Set("Authorization", "Bearer valid")
	r.Header.Set("X-Scope-OrgID", "a")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || strings.Contains(w.Body.String(), "secret-webhook") || strings.Contains(w.Body.String(), "private-address") || !strings.Contains(w.Body.String(), `"version":"1"`) {
		t.Fatalf("unexpected status response: %d %s", w.Code, w.Body)
	}
}

func TestManagementPayloadsCannotUseFederationOrServerFiles(t *testing.T) {
	for _, tc := range []struct {
		name, path, body string
		status           int
	}{
		{"federation", "/prometheus/config/v1/rules/custom", `{"name":"x","source_tenants":["other"],"rules":[]}`, 400},
		{"empty federation", "/prometheus/config/v1/rules/custom", `{"name":"x","source_tenants":[],"rules":[]}`, 200},
		{"path in group name", "/prometheus/config/v1/rules/custom", `{"name":"../git-shared-example","rules":[]}`, 400},
		{"encoded group name", "/prometheus/config/v1/rules/custom", `{"name":"%2e%2e","rules":[]}`, 400},
		{"file credential", "/api/v1/alerts", `{"alertmanager_config":{"receivers":[{"webhook_configs":[{"http_config":{"authorization":{"credentials_file":"/var/run/secrets/token"}}}]}]}}`, 400},
		{"embedded yaml file", "/api/v1/alerts", `{"alertmanager_config":"global:\n  smtp_auth_password_file: /var/run/secrets/token\n"}`, 400},
		{"escaping template filename", "/api/v1/alerts", `{"template_files":{"../token":"data"},"alertmanager_config":{}}`, 400},
		{"escaping template pattern", "/api/v1/alerts", `{"alertmanager_config":{"templates":["../../token"]}}`, 400},
		{"inline template", "/api/v1/alerts", `{"template_files":{"notification.tmpl":"{{ define \"message\" }}Hello{{ end }}"},"alertmanager_config":{"templates":["notification.tmpl"]}}`, 200},
		{"ambiguous duplicate field", "/api/v1/alerts", "alertmanager_config: {}\nalertmanager_config: {}\n", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/prometheus/config/v1/rules" {
					_, _ = io.WriteString(w, "{}")
					return
				}
				calls++
				raw, _ := io.ReadAll(r.Body)
				if string(raw) != tc.body {
					t.Error("valid body was altered")
				}
				w.WriteHeader(200)
			}))
			defer upstream.Close()
			c := testConfig()
			c.UpstreamURL = upstream.URL
			c.EnableAlertingManagement = true
			h, err := NewHandler(c, managerStore(c, "grafana-editor"), authFunc(fakeAuthenticator), logr.Discard(), nil)
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest("POST", "http://proxy"+tc.path, strings.NewReader(tc.body))
			r.Header.Set("Authorization", "Bearer valid")
			r.Header.Set("X-Scope-OrgID", "a")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("status=%d want=%d body=%s", w.Code, tc.status, w.Body)
			}
			if tc.status != 200 && calls != 0 {
				t.Fatal("unsafe configuration reached backend")
			}
		})
	}
}
