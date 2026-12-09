// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package readproxy

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type signingKey struct {
	private *rsa.PrivateKey
	id      string
}

func newSigningKey(t testing.TB, id string) signingKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return signingKey{private: key, id: id}
}
func (k signingKey) token(t testing.TB, claims map[string]any) string {
	t.Helper()
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": k.id, "typ": "JWT"})
	body, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(body)
	hash := sha256.Sum256([]byte(encoded))
	signature, err := rsa.SignPKCS1v15(rand.Reader, k.private, crypto.SHA256, hash[:])
	if err != nil {
		t.Fatal(err)
	}
	return encoded + "." + base64.RawURLEncoding.EncodeToString(signature)
}
func (k signingKey) jwk() map[string]string {
	return map[string]string{"kty": "RSA", "kid": k.id, "use": "sig", "alg": "RS256", "n": base64.RawURLEncoding.EncodeToString(k.private.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.private.E)).Bytes())}
}
func claimsFor(issuer string) map[string]any {
	return map[string]any{"iss": issuer, "aud": "read-proxy", "sub": "alice", "groups": []string{"team-a"}, "exp": time.Now().Add(time.Hour).Unix()}
}

func TestOIDCValidationAndJWKSReuse(t *testing.T) {
	key := newSigningKey(t, "initial")
	var issuer string
	var keyRequests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/.well-known/openid-configuration" {
			_ = json.NewEncoder(w).Encode(map[string]any{"issuer": issuer, "jwks_uri": issuer + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"}})
			return
		}
		keyRequests.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{key.jwk()}})
	}))
	defer provider.Close()
	issuer = provider.URL
	c := testConfig()
	c.IssuerURL = issuer
	c.AllowInsecureIssuer = true
	authenticator, err := NewOIDCAuthenticator(context.Background(), c, provider.Client())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		change    func(map[string]any)
		wantError bool
	}{
		{"valid", func(map[string]any) {}, false},
		{"wrong issuer", func(c map[string]any) { c["iss"] = "https://other.example" }, true},
		{"wrong audience", func(c map[string]any) { c["aud"] = "other" }, true},
		{"expired", func(c map[string]any) { c["exp"] = time.Now().Add(-time.Minute).Unix() }, true},
		{"missing expiry", func(c map[string]any) { delete(c, "exp") }, true},
		{"future nbf", func(c map[string]any) { c["nbf"] = time.Now().Add(time.Hour).Unix() }, true},
		{"no username", func(c map[string]any) { delete(c, "sub") }, true},
		{"bad username", func(c map[string]any) { c["sub"] = 42 }, true},
		{"bad groups", func(c map[string]any) { c["groups"] = "team-a" }, true},
		{"missing groups", func(c map[string]any) { delete(c, "groups") }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := claimsFor(issuer)
			tc.change(claims)
			authentication, err := authenticator.Authenticate(context.Background(), key.token(t, claims))
			if (err != nil) != tc.wantError {
				t.Fatalf("authentication=%+v, error=%v", authentication, err)
			}
			if err == nil && authentication.Identity.Username != "oidc:alice" {
				t.Fatalf("unexpected username: %s", authentication.Identity.Username)
			}
		})
	}
	if count := keyRequests.Load(); count != 1 {
		t.Fatalf("JWKS fetched %d times; warm checks must reuse keys", count)
	}
	other := newSigningKey(t, "initial")
	if _, err := authenticator.Authenticate(context.Background(), other.token(t, claimsFor(issuer))); err == nil {
		t.Fatal("accepted wrong signature")
	}
}

func TestOIDCKeyRotationAndConcurrentVerification(t *testing.T) {
	old := newSigningKey(t, "old")
	next := newSigningKey(t, "new")
	current := old
	var mu sync.RWMutex
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		mu.RLock()
		jwk := current.jwk()
		mu.RUnlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{jwk}})
	}))
	defer provider.Close()
	c := testConfig()
	c.JWKSURL = provider.URL
	c.AllowInsecureIssuer = true
	authenticator, err := NewOIDCAuthenticator(context.Background(), c, provider.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = authenticator.Authenticate(context.Background(), old.token(t, claimsFor(c.IssuerURL))); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	current = next
	mu.Unlock()
	token := next.token(t, claimsFor(c.IssuerURL))
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if _, err := authenticator.Authenticate(context.Background(), token); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if requests.Load() > 3 {
		t.Fatalf("concurrent rotation caused excessive JWKS fetches: %d", requests.Load())
	}
}

func TestOIDCDiscoveryErrors(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "unavailable", 503) }))
	defer provider.Close()
	c := testConfig()
	c.IssuerURL = provider.URL
	c.AllowInsecureIssuer = true
	if _, err := NewOIDCAuthenticator(context.Background(), c, provider.Client()); err == nil {
		t.Fatal("expected discovery failure")
	}
	c.JWKSURL = provider.URL
	auth, err := NewOIDCAuthenticator(context.Background(), c, provider.Client())
	if err != nil {
		t.Fatal(err)
	}
	key := newSigningKey(t, "key")
	if _, err = auth.Authenticate(context.Background(), key.token(t, claimsFor(c.IssuerURL))); err == nil {
		t.Fatal("expected key retrieval failure")
	}
}

func BenchmarkOIDCWarmVerification(b *testing.B) {
	key := newSigningKey(b, "key")
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{key.jwk()}})
	}))
	defer provider.Close()
	c := testConfig()
	c.JWKSURL = provider.URL
	c.AllowInsecureIssuer = true
	auth, err := NewOIDCAuthenticator(context.Background(), c, provider.Client())
	if err != nil {
		b.Fatal(err)
	}
	token := key.token(b, claimsFor(c.IssuerURL))
	if _, err = auth.Authenticate(context.Background(), token); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err = auth.Authenticate(context.Background(), token); err != nil {
			b.Fatal(fmt.Errorf("verification: %w", err))
		}
	}
}

func TestOIDCBoundsInvalidSignatureRefreshes(t *testing.T) {
	good := newSigningKey(t, "key")
	bad := newSigningKey(t, "key")
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{good.jwk()}})
	}))
	defer provider.Close()
	c := testConfig()
	c.JWKSURL, c.AllowInsecureIssuer = provider.URL, true
	auth, err := NewOIDCAuthenticator(context.Background(), c, provider.Client())
	if err != nil {
		t.Fatal(err)
	}
	valid := good.token(t, claimsFor(c.IssuerURL))
	invalid := bad.token(t, claimsFor(c.IssuerURL))
	if _, err := auth.Authenticate(context.Background(), valid); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		if _, err := auth.Authenticate(context.Background(), invalid); err == nil {
			t.Fatal("invalid signature accepted")
		}
	}
	if n := requests.Load(); n > 4 {
		t.Fatalf("unbounded refresh requests: %d", n)
	}
	if _, err := auth.Authenticate(context.Background(), valid); err != nil {
		t.Fatalf("rate limit broke warm verification: %v", err)
	}
}
