// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package readproxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/time/rate"
)

// Authentication is the verified principal and the latest permitted token lifetime.
type Authentication struct {
	Identity  Identity
	ExpiresAt time.Time
}
type Authenticator interface {
	Authenticate(ctx context.Context, token string) (Authentication, error)
}

type OIDCAuthenticator struct {
	verifier *oidc.IDTokenVerifier
	config   Config
}

// NewOIDCAuthenticator shares the provider's cached JWKS across requests. The
// supplied lifecycle context must outlive individual requests.
func NewOIDCAuthenticator(ctx context.Context, c Config, httpClient *http.Client) (*OIDCAuthenticator, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}

	clientCopy := *httpClient

	transport := httpClient.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}

	clientCopy.Transport = &oidcTransport{base: transport, limiter: rate.NewLimiter(2, 4), allowHTTP: c.AllowInsecureIssuer}
	ctx = oidc.ClientContext(ctx, &clientCopy)
	verifierConfig := &oidc.Config{ClientID: c.Audience, SupportedSigningAlgs: []string{oidc.RS256, oidc.ES256, oidc.RS384, oidc.ES384, oidc.RS512, oidc.ES512, oidc.PS256, oidc.PS384, oidc.PS512, oidc.EdDSA}}

	var verifier *oidc.IDTokenVerifier
	if c.JWKSURL != "" {
		verifier = oidc.NewVerifier(c.IssuerURL, oidc.NewRemoteKeySet(ctx, c.JWKSURL), verifierConfig)
	} else {
		provider, err := oidc.NewProvider(ctx, c.IssuerURL)
		if err != nil {
			return nil, fmt.Errorf("discover OIDC provider: %w", err)
		}

		verifier = provider.VerifierContext(ctx, verifierConfig)
	}

	return &OIDCAuthenticator{verifier: verifier, config: c}, nil
}

func (a *OIDCAuthenticator) Authenticate(ctx context.Context, raw string) (Authentication, error) {
	token, err := a.verifier.Verify(ctx, raw)
	if err != nil {
		return Authentication{}, fmt.Errorf("verify token: %w", err)
	}

	var claims map[string]json.RawMessage
	if err = token.Claims(&claims); err != nil {
		return Authentication{}, fmt.Errorf("decode claims: %w", err)
	}

	var username string
	if err = json.Unmarshal(claims[a.config.UsernameClaim], &username); err != nil || username == "" {
		return Authentication{}, errors.New("username claim must be a nonempty string")
	}

	identity := Identity{Username: a.config.UsernamePrefix + username}
	if rawGroups, ok := claims[a.config.GroupsClaim]; ok {
		var groups []string
		if err = json.Unmarshal(rawGroups, &groups); err != nil {
			return Authentication{}, errors.New("groups claim must be an array of strings")
		}

		for _, group := range groups {
			if group != "" {
				identity.Groups = append(identity.Groups, a.config.GroupsPrefix+group)
			}
		}
	}

	return Authentication{Identity: identity, ExpiresAt: token.Expiry}, nil
}

// oidcTransport bounds key-refresh traffic caused by invalid signatures or unknown
// key IDs. Warm verification remains inside go-oidc's shared immutable key cache.
type oidcTransport struct {
	base      http.RoundTripper
	limiter   *rate.Limiter
	allowHTTP bool
}

func (t *oidcTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if !validOIDCURL(request.URL.String(), t.allowHTTP) {
		return nil, errors.New("insecure OIDC discovery or key endpoint")
	}

	if !t.limiter.Allow() {
		return nil, errors.New("OIDC key refresh rate exceeded")
	}

	response, err := t.base.RoundTrip(request)
	if err != nil {
		return nil, err
	}

	response.Body = http.MaxBytesReader(nil, response.Body, 1<<20)

	return response, nil
}
