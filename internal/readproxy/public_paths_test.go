// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package readproxy

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
)

func TestPublicPathsBypassAuthenticationAndStripHeaders(t *testing.T) {
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		if (r.URL.Path != "/ready" && r.URL.Path != "/version") || r.URL.RawQuery != "probe=true" {
			t.Errorf("unexpected public request: %s", r.URL)
		}
		for _, name := range []string{"X-Tenant", "Authorization", "Cookie", "Proxy-Authorization", "X-ID-Token", "X-Forwarded-User", "X-Forwarded-Groups", "X-Grafana-User"} {
			if len(r.Header.Values(name)) != 0 {
				t.Errorf("public request forwarded %s", name)
			}
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, "public")
	}))
	defer upstream.Close()
	c := testConfig()
	c.UpstreamURL, c.TenantHeader, c.ForwardAuthorization = upstream.URL, "X-Tenant", true
	c.PublicPaths = []string{"/ready", "/version"}
	c.MaxBodyBytes = 3
	store := NewStore(c) // Deliberately unsynchronized and without any grants.
	authCalls := 0
	h, err := NewHandler(c, store, authFunc(func(context.Context, string) (Authentication, error) {
		authCalls++
		t.Error("public request attempted authentication")
		return Authentication{}, fmt.Errorf("unexpected authentication")
	}), logr.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path        string
		withHeaders bool
	}{{"/ready", false}, {"/ready", true}, {"/version", false}, {"/version", true}} {
		r := httptest.NewRequest("GET", "http://proxy"+tc.path+"?probe=true", nil)
		if tc.withHeaders {
			r.Header["Authorization"] = []string{"Bearer invalid", "Bearer second"}
			r.Header[c.TenantHeader] = []string{"a|forbidden", "b"}
			for _, name := range []string{"Cookie", "Proxy-Authorization", "X-ID-Token", "X-Forwarded-User", "X-Forwarded-Groups", "X-Grafana-User"} {
				r.Header.Set(name, "untrusted")
			}
			r.Header.Set("Connection", "X-Tenant, Authorization")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 202 || w.Body.String() != "public" {
			t.Fatalf("public response=%d %s", w.Code, w.Body.String())
		}
	}
	if authCalls != 0 {
		t.Fatalf("authentication calls=%d", authCalls)
	}
	if upstreamCalls.Load() != 4 {
		t.Fatalf("upstream calls=%d", upstreamCalls.Load())
	}
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/ready/extra", "", 404}, {"GET", "/not-ready", "", 404},
		{"GET", "/ready/../query", "", 400}, {"GET", "/ready%2f../query", "", 400},
		{"GET", "/ready%00", "", 400}, {"DELETE", "/ready", "", 405},
		{"POST", "/ready", "large", 413}, {"GET", "/query", "", 503},
	} {
		r := httptest.NewRequest(tc.method, "http://proxy"+tc.path, strings.NewReader(tc.body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Errorf("%s %s returned %d, want %d", tc.method, tc.path, w.Code, tc.status)
		}
	}
	if upstreamCalls.Load() != 4 || authCalls != 0 {
		t.Fatal("rejected public requests performed unexpected work")
	}
}

func TestPublicPathsStayOptInAndDoNotBroadenProtectedPaths(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Scope-OrgID") != "a" {
			t.Error("protected request lost its authorized scope")
		}
		if r.Header.Get("Authorization") != "Bearer valid" {
			t.Error("verified token forwarding changed on protected route")
		}
		w.WriteHeader(200)
	}))
	defer upstream.Close()
	for _, publicPaths := range [][]string{nil, {"/ready"}, {"/query"}} {
		c := testConfig()
		c.UpstreamURL, c.ForwardAuthorization, c.PublicPaths = upstream.URL, true, publicPaths
		authCalls := 0
		h, err := NewHandler(c, configuredStore(c), authFunc(func(ctx context.Context, token string) (Authentication, error) {
			authCalls++
			return fakeAuthenticator(ctx, token)
		}), logr.Discard(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(publicPaths) > 0 && publicPaths[0] == "/query" {
			// An explicitly public match takes precedence, even when it is also protected.
			h.proxy.Transport = publicResponseTransport{t: t}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "http://proxy/query", nil))
			if w.Code != 200 || authCalls != 0 {
				t.Fatalf("explicit public overlap returned %d with %d auth calls", w.Code, authCalls)
			}
			continue
		}
		for _, tc := range []struct {
			token, scope string
			status       int
		}{
			{"", "", 401}, {"invalid", "a", 401}, {"valid", "", 400}, {"valid", "b|forbidden", 403}, {"valid", "a", 200},
		} {
			r := httptest.NewRequest("GET", "http://proxy/query", nil)
			if tc.token != "" {
				r.Header.Set("Authorization", "Bearer "+tc.token)
			}
			if tc.scope != "" {
				r.Header.Set(c.TenantHeader, tc.scope)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("public=%v protected request returned %d, want %d", publicPaths, w.Code, tc.status)
			}
		}
	}
}

type publicResponseTransport struct{ t *testing.T }

func (t publicResponseTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	// Keep this test transport local to the overlap scenario; no network round trip.
	for _, name := range []string{"Authorization", "X-Scope-OrgID"} {
		if len(r.Header.Values(name)) > 0 {
			t.t.Errorf("public overlap forwarded %s", name)
		}
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: http.NoBody}, nil
}

func TestPublicPathsRetainRequestTimeout(t *testing.T) {
	cancelled := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done(); close(cancelled) }))
	defer upstream.Close()
	c := testConfig()
	c.UpstreamURL, c.PublicPaths, c.RequestTimeout = upstream.URL, []string{"/ready"}, 50*time.Millisecond
	h, err := NewHandler(c, NewStore(c), authFunc(fakeAuthenticator), logr.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "http://proxy/ready", nil))
	if w.Code != 502 {
		t.Fatalf("timed-out public response=%d", w.Code)
	}
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("public timeout did not cancel upstream")
	}
}

func BenchmarkPublicPathMatching(b *testing.B) {
	for _, count := range []int{1, 32, 256} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			patterns := make([]string, count)
			for i := range patterns {
				patterns[i] = fmt.Sprintf("/public/%d", i)
			}
			compiled, err := compilePaths("public-path", patterns)
			if err != nil {
				b.Fatal(err)
			}
			value := fmt.Sprintf("/public/%d", count-1)
			b.ReportAllocs()
			for b.Loop() {
				if !matchesPath(compiled, value) {
					b.Fatal("missing match")
				}
			}
		})
	}
}

func BenchmarkHandlerPublicForwarding(b *testing.B) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer upstream.Close()
	c := testConfig()
	c.UpstreamURL, c.PublicPaths = upstream.URL, []string{"/ready"}
	h, err := NewHandler(c, NewStore(c), authFunc(fakeAuthenticator), logr.Discard(), nil)
	if err != nil {
		b.Fatal(err)
	}
	request := httptest.NewRequest("GET", "http://proxy/ready", nil)
	b.ReportAllocs()
	for b.Loop() {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, request)
		if w.Code != http.StatusNoContent {
			b.Fatalf("status=%d", w.Code)
		}
	}
}
