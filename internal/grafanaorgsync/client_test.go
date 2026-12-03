// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package grafanaorgsync

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestClientAuthenticationEscapingRotationAndErrors(t *testing.T) {
	c := testConfig(t)
	password := "test-password"
	var status int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "admin" || pass != password {
			t.Error("credentials not reloaded correctly")
		}
		if status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte("sensitive server error body"))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/orgs/name/") {
			if r.URL.EscapedPath() != "/api/orgs/name/Team%20A%2Fblue" {
				t.Errorf("wrong escaped path %s", r.URL.EscapedPath())
			}
			_ = json.NewEncoder(w).Encode(Organization{ID: 17, Name: "Team A/blue"})
			return
		}
		if r.Method == http.MethodPut {
			var provider Provider
			if err := json.NewDecoder(r.Body).Decode(&provider); err != nil {
				t.Error(err)
			}
			if provider.Settings["clientSecret"] != "real-secret" {
				t.Error("provider update did not send the authoritative secret")
			}
			w.WriteHeader(204)
			return
		}
		_ = json.NewEncoder(w).Encode(Provider{Settings: map[string]any{"clientSecret": "********"}})
	}))
	defer server.Close()
	c.GrafanaURL = server.URL
	api := NewClient(c)
	if _, err := api.Organization(t.Context(), "Team A/blue"); err != nil {
		t.Fatal(err)
	}
	if err := api.Update(t.Context(), Provider{Settings: map[string]any{"clientSecret": "real-secret"}}); err != nil {
		t.Fatal(err)
	}
	password = "rotated-password"
	if err := os.WriteFile(c.CredentialsFile, []byte(`{"username":"admin","password":"rotated-password"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := api.Provider(t.Context()); err != nil {
		t.Fatal(err)
	}
	status = 404
	if _, err := api.Organization(t.Context(), "missing"); !errors.Is(err, ErrOrganizationNotFound) {
		t.Fatal(err)
	}
	status = 403
	if _, err := api.Provider(t.Context()); err == nil || strings.Contains(err.Error(), "sensitive") {
		t.Fatalf("wrong API error: %v", err)
	}
	if err := os.WriteFile(c.CredentialsFile, []byte(`{"password":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := api.Provider(t.Context()); err == nil {
		t.Fatal("bad credentials accepted")
	}
}
