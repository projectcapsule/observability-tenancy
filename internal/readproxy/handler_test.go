// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package readproxy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-logr/logr"
)

type authFunc func(context.Context, string) (Authentication, error)

func (f authFunc) Authenticate(ctx context.Context, token string) (Authentication, error) {
	return f(ctx, token)
}
func fakeAuthenticator(_ context.Context, token string) (Authentication, error) {
	if token != "valid" {
		return Authentication{}, errors.New("invalid token")
	}
	return Authentication{Identity: Identity{Username: "alice"}, ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func configuredStore(c Config) *Store {
	s := NewStore(c)
	s.SetNamespace("ns", true)
	s.SetRole("Role", "ns", "reader", grantRole(c, "a", "b"))
	s.SetBinding(grantBinding("ns", "binding", "Role", "reader", userSubject("alice")))
	s.SetReady(true)
	return s
}

func TestHandlerAuthorizesExactRequestedScope(t *testing.T) {
	for _, tc := range []struct {
		name, scope string
		status      int
		upstream    string
	}{
		{"single", "a", 200, "a"}, {"federated", "b|a", 200, "a|b"}, {"duplicates", "a|a", 200, "a"},
		{"mixed unauthorized", "a|c", 403, ""}, {"unauthorized", "c", 403, ""}, {"missing", "", 400, ""},
		{"empty tenant", "a|", 400, ""}, {"comma", "a,b", 400, ""}, {"colon", "a:other", 400, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if got := r.Header.Get("X-Scope-OrgID"); got != tc.upstream {
					t.Errorf("scope=%q, want %q", got, tc.upstream)
				}
				if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-ID-Token") != "" {
					t.Error("credential leaked to upstream")
				}
				_, _ = io.WriteString(w, "ok")
			}))
			defer upstream.Close()
			c := testConfig()
			c.UpstreamURL = upstream.URL
			h, err := NewHandler(c, configuredStore(c), authFunc(fakeAuthenticator), logr.Discard(), nil)
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodGet, "http://proxy/query", nil)
			request.Header.Set("Authorization", "Bearer valid")
			request.Header.Set("Cookie", "session=secret")
			request.Header.Set("X-ID-Token", "secret")
			if tc.scope != "" {
				request.Header.Set(c.TenantHeader, tc.scope)
			}
			response := httptest.NewRecorder()
			h.ServeHTTP(response, request)
			if response.Code != tc.status {
				t.Fatalf("status=%d body=%s", response.Code, response.Body)
			}
			if tc.status != 200 && calls != 0 {
				t.Fatalf("unauthorized upstream calls=%d", calls)
			}
		})
	}
}

func TestHandlerRejectsBeforeUpstreamAndAuthentication(t *testing.T) {
	c := testConfig()
	s := configuredStore(c)
	authCalls := 0
	h, err := NewHandler(c, s, authFunc(func(ctx context.Context, token string) (Authentication, error) {
		authCalls++
		return fakeAuthenticator(ctx, token)
	}), logr.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, method, path string
		headers            http.Header
		ready              bool
		want               int
	}{
		{"method", "DELETE", "/query", nil, true, 405},
		{"admin path", "GET", "/config", nil, true, 404},
		{"dot traversal", "GET", "/a/../query", nil, true, 400},
		{"encoded slash", "GET", "/query%2fextra", nil, true, 400},
		{"control character", "GET", "/query%00", nil, true, 400},
		{"unready", "GET", "/query", nil, false, 503},
		{"no bearer", "GET", "/query", nil, true, 401},
		{"invalid bearer", "GET", "/query", http.Header{"Authorization": []string{"Bearer invalid"}}, true, 401},
		{"duplicate bearer", "GET", "/query", http.Header{"Authorization": []string{"Bearer valid", "Bearer valid"}}, true, 401},
		{"duplicate tenant header", "GET", "/query", http.Header{"Authorization": []string{"Bearer valid"}, "X-Scope-Orgid": []string{"a", "b"}}, true, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s.SetReady(tc.ready)
			r := httptest.NewRequest(tc.method, "http://proxy"+tc.path, nil)
			if tc.headers != nil {
				r.Header = tc.headers
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("status=%d, want %d", w.Code, tc.want)
			}
		})
	}
	if authCalls != 2 {
		t.Fatalf("auth calls=%d, want 2", authCalls)
	}
}

func TestHandlerForwardsBodyQueryAndRepairsHopHeaderRemoval(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/prefix/query" || r.URL.RawQuery != "time=123" || string(body) != "query=up" || r.Header.Get("X-Scope-OrgID") != "a" {
			t.Errorf("unexpected forwarded request: %s %s %s", r.URL, r.Header, string(body))
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(202)
		_, _ = w.Write([]byte{0, 1, 2})
	}))
	defer upstream.Close()
	c := testConfig()
	c.UpstreamURL = upstream.URL + "/prefix"
	h, err := NewHandler(c, configuredStore(c), authFunc(fakeAuthenticator), logr.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "http://proxy/query?time=123", strings.NewReader("query=up"))
	r.Header.Set("Authorization", "Bearer valid")
	r.Header.Set(c.TenantHeader, "a")
	r.Header.Set("Connection", c.TenantHeader)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 202 || w.Header().Get("Content-Type") != "application/x-protobuf" || w.Body.String() != string([]byte{0, 1, 2}) {
		t.Fatalf("response not preserved: %v", w)
	}
}

func TestHandlerLimitsAndBackendErrors(t *testing.T) {
	c := testConfig()
	c.MaxTenants = 1
	c.MaxBodyBytes = 3
	h, err := NewHandler(c, configuredStore(c), authFunc(fakeAuthenticator), logr.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		scope, body string
		want        int
	}{{"a|a", "", 400}, {"a", "large", 413}, {"a", "", 502}} {
		r := httptest.NewRequest(http.MethodPost, "http://proxy/query", strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer valid")
		r.Header.Set(c.TenantHeader, tc.scope)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("got %d, want %d", w.Code, tc.want)
		}
	}
}

func BenchmarkHandlerDecisions(b *testing.B) {
	c := testConfig()
	s := configuredStore(c)
	h, err := NewHandler(c, s, authFunc(fakeAuthenticator), logr.Discard(), nil)
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct{ name, path, token, scope string }{{"deny", "/query", "valid", "c"}, {"skip", "/config", "valid", "a"}, {"invalid_token", "/query", "invalid", "a"}} {
		b.Run(tc.name, func(b *testing.B) {
			r := httptest.NewRequest("GET", "http://proxy"+tc.path, nil)
			r.Header.Set("Authorization", "Bearer "+tc.token)
			r.Header.Set(c.TenantHeader, tc.scope)
			b.ReportAllocs()
			for b.Loop() {
				h.ServeHTTP(httptest.NewRecorder(), r)
			}
		})
	}
}

func TestHandlerFlushesStreamAndCancelsUpstream(t *testing.T) {
	cancelled := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: ready\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(cancelled)
	}))
	defer upstream.Close()
	c := testConfig()
	c.UpstreamURL = upstream.URL
	h, err := NewHandler(c, configuredStore(c), authFunc(fakeAuthenticator), logr.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(h)
	defer proxy.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, "GET", proxy.URL+"/query", nil)
	request.Header.Set("Authorization", "Bearer valid")
	request.Header.Set(c.TenantHeader, "a")
	response, err := proxy.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data := make([]byte, len("data: ready\n\n"))
	if _, err := io.ReadFull(response.Body, data); err != nil || string(data) != "data: ready\n\n" {
		t.Fatalf("unflushed stream: %q %v", data, err)
	}
	cancel()
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("downstream cancellation did not reach upstream")
	}
}

func BenchmarkHandlerAllowedForwarding(b *testing.B) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer upstream.Close()
	for _, tc := range []struct {
		name   string
		pooled bool
	}{{"unpooled", false}, {"pooled", true}} {
		b.Run(tc.name, func(b *testing.B) {
			c := testConfig()
			c.UpstreamURL = upstream.URL
			h, err := NewHandler(c, configuredStore(c), authFunc(fakeAuthenticator), logr.Discard(), nil)
			if err != nil {
				b.Fatal(err)
			}
			if !tc.pooled {
				h.proxy.BufferPool = nil
			}
			request := httptest.NewRequest("GET", "http://proxy/query", nil)
			request.Header.Set("Authorization", "Bearer valid")
			request.Header.Set(c.TenantHeader, "a")
			b.ReportAllocs()
			for b.Loop() {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, request)
				if w.Code != http.StatusNoContent {
					b.Fatalf("status=%d", w.Code)
				}
			}
		})
	}
}

func TestHandlerConcurrentResponseIsolation(t *testing.T) {
	payloads := map[string][]byte{"a": bytes.Repeat([]byte("tenant-a"), 10001), "b": bytes.Repeat([]byte("tenant-b"), 8001)}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(payloads[r.Header.Get("X-Scope-OrgID")]) }))
	defer upstream.Close()
	c := testConfig()
	c.UpstreamURL = upstream.URL
	h, err := NewHandler(c, configuredStore(c), authFunc(fakeAuthenticator), logr.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(h)
	defer proxy.Close()
	var wg sync.WaitGroup
	for range 10 {
		for scope, want := range payloads {
			wg.Go(func() {
				r, _ := http.NewRequestWithContext(t.Context(), "GET", proxy.URL+"/query", nil)
				r.Header.Set("Authorization", "Bearer valid")
				r.Header.Set(c.TenantHeader, scope)
				response, err := proxy.Client().Do(r)
				if err != nil {
					t.Error(err)
					return
				}
				defer response.Body.Close()
				got, err := io.ReadAll(response.Body)
				if err != nil || response.StatusCode != 200 || !bytes.Equal(got, want) {
					t.Errorf("scope %s returned another response or error: %v", scope, err)
				}
			})
		}
	}
	wg.Wait()
}

func TestHandlerUpgradesConnectionAndBoundsTokenLifetime(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Scope-OrgID") != "a" {
			t.Error("upgrade lost authorized scope")
		}
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_, _ = fmt.Fprint(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		_ = rw.Flush()
		for {
			value, err := rw.ReadByte()
			if err != nil {
				return
			}
			_ = rw.WriteByte(value)
			_ = rw.Flush()
		}
	}))
	defer upstream.Close()
	c := testConfig()
	c.UpstreamURL = upstream.URL
	h, err := NewHandler(c, configuredStore(c), authFunc(func(context.Context, string) (Authentication, error) {
		return Authentication{Identity: Identity{Username: "alice"}, ExpiresAt: time.Now().Add(500 * time.Millisecond)}, nil
	}), logr.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(h)
	defer proxy.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "GET", proxy.URL+"/query", nil)
	r.Header.Set("Authorization", "Bearer valid")
	r.Header.Set(c.TenantHeader, "a")
	r.Header.Set("Connection", "Upgrade")
	r.Header.Set("Upgrade", "websocket")
	response, err := proxy.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 101 {
		t.Fatalf("upgrade status=%d", response.StatusCode)
	}
	connection, ok := response.Body.(io.ReadWriteCloser)
	if !ok {
		t.Fatal("upgraded connection is not writable")
	}
	if _, err := connection.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 1)
	if _, err := io.ReadFull(connection, got); err != nil || string(got) != "x" {
		t.Fatalf("upgrade failed to forward: %q %v", got, err)
	}
	done := make(chan error, 1)
	go func() { _, err := connection.Read(got); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expired stream remained open")
		}
	case <-ctx.Done():
		t.Fatal("token expiry did not close upgraded connection")
	}
}
