// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package readproxy

import (
	"context"
	"errors"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
)

type authorizedTenantKey struct{}

type Handler struct {
	config        Config
	store         *Store
	authenticator Authenticator
	proxy         *httputil.ReverseProxy
	ruleClient    *http.Client
	methods       map[string]bool
	paths         []*regexp.Regexp
	publicPaths   []*regexp.Regexp
	requests      *prometheus.CounterVec
}

func NewHandler(c Config, store *Store, auth Authenticator, log logr.Logger, registerer prometheus.Registerer) (*Handler, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}

	methods, paths, err := compileRoutes(c)
	if err != nil {
		return nil, err
	}

	publicPaths, err := compilePaths("public-path", c.PublicPaths)
	if err != nil {
		return nil, err
	}

	upstream, err := url.Parse(c.UpstreamURL)
	if err != nil {
		return nil, err
	}

	defaultTransport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, errors.New("default HTTP transport must support cloning")
	}

	transport := defaultTransport.Clone()
	transport.MaxIdleConns = 128
	transport.MaxIdleConnsPerHost = 64
	transport.MaxConnsPerHost = 128
	transport.ResponseHeaderTimeout = 30 * time.Second
	h := &Handler{config: c, store: store, authenticator: auth, methods: methods, paths: paths, publicPaths: publicPaths}
	h.ruleClient = &http.Client{Transport: transport, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	h.requests = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "read_proxy_requests_total", Help: "Read proxy decisions by bounded outcome."}, []string{"outcome"})
	if registerer != nil {
		if err = registerer.Register(h.requests); err != nil {
			return nil, err
		}
	}

	h.proxy = &httputil.ReverseProxy{Transport: transport, BufferPool: &copyBufferPool{}, FlushInterval: -1, Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(upstream)
		r.SetXForwarded()

		if c.EnableAlertingManagement && strings.HasSuffix(r.Out.URL.Path, "/alertmanager/api/v2/status") {
			r.Out.Header.Set("Accept-Encoding", "identity")
		}

		tenant, _ := r.In.Context().Value(authorizedTenantKey{}).(string)
		if !c.ForwardAuthorization || tenant == "" {
			r.Out.Header.Del("Authorization")
		}

		for _, header := range []string{"Cookie", "Proxy-Authorization", "X-ID-Token", "X-Forwarded-User", "X-Forwarded-Groups", "X-Grafana-User"} {
			r.Out.Header.Del(header)
		}

		// Rewrite runs after hop-by-hop stripping, including malicious Connection tokens.
		// Public requests never carry caller-supplied scope or credentials upstream.
		if tenant == "" {
			r.Out.Header.Del(c.TenantHeader)
		} else {
			r.Out.Header.Set(c.TenantHeader, tenant)
		}
	}, ErrorHandler: func(w http.ResponseWriter, _ *http.Request, proxyErr error) {
		if _, ok := errors.AsType[*http.MaxBytesError](proxyErr); ok {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)

			return
		}

		log.Error(proxyErr, "upstream request failed")
		http.Error(w, "upstream request failed", http.StatusBadGateway)
	}}
	if c.EnableAlertingManagement {
		h.proxy.ModifyResponse = sanitizeAlertmanagerStatus
	}

	return h, nil
}

//nolint:cyclop,gocyclo // Preserve the ordered authentication, scope, route and cancellation checks in one pipeline.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	route := alertingRoute{}
	if h.config.EnableAlertingManagement {
		route = classifyAlerting(r)
	}

	if (route.known && !route.allowed) || (!route.allowed && !h.methods[r.Method]) {
		h.reject(w, "method", http.StatusMethodNotAllowed, "method not permitted")

		return
	}

	escaped := strings.ToLower(r.URL.EscapedPath())
	if path.Clean(r.URL.Path) != r.URL.Path || strings.ContainsAny(r.URL.Path, "\\") || strings.ContainsFunc(r.URL.Path, func(r rune) bool { return r < 0x20 || r == 0x7f }) || (!route.encodedRuleRead && strings.Contains(escaped, "%2f")) || strings.Contains(escaped, "%5c") {
		h.reject(w, "path", http.StatusBadRequest, "ambiguous request path")

		return
	}

	if matchesPath(h.publicPaths, r.URL.Path) {
		h.forward(w, r, "", time.Time{}, "public")

		return
	}

	if !route.allowed && !matchesPath(h.paths, r.URL.Path) {
		h.reject(w, "path", http.StatusNotFound, "path not permitted")

		return
	}

	if !h.store.Ready() {
		h.reject(w, "unavailable", http.StatusServiceUnavailable, "authorization cache is not ready")

		return
	}

	headers := r.Header.Values("Authorization")
	if len(headers) != 1 {
		h.unauthorized(w)

		return
	}

	fields := strings.Fields(headers[0])
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		h.unauthorized(w)

		return
	}

	authentication, err := h.authenticator.Authenticate(r.Context(), fields[1])
	if err != nil {
		h.unauthorized(w)

		return
	}

	values := r.Header.Values(h.config.TenantHeader)
	if len(values) != 1 {
		h.reject(w, "scope", http.StatusBadRequest, "exactly one tenant header is required")

		return
	}

	tenants := strings.Split(values[0], h.config.TenantSeparator)
	if route.singleTenant && len(tenants) != 1 {
		h.reject(w, "scope", http.StatusBadRequest, "alerting requires exactly one tenant")

		return
	}

	if len(tenants) > h.config.MaxTenants {
		h.reject(w, "scope", http.StatusBadRequest, "too many tenants")

		return
	}

	for _, tenant := range tenants {
		if !ValidTenantID(tenant, h.config.TenantSeparator) {
			h.reject(w, "scope", http.StatusBadRequest, "invalid tenant ID")

			return
		}
	}

	slices.Sort(tenants)

	tenants = slices.Compact(tenants)
	if !h.store.Allows(authentication.Identity, tenants) {
		h.reject(w, "forbidden", http.StatusForbidden, "requested tenant scope is not authorized")

		return
	}

	if route.manage && !h.store.CanManage(authentication.Identity, tenants) {
		h.reject(w, "forbidden", http.StatusForbidden, "Grafana Editor or Admin permission is required")

		return
	}

	if route.protected {
		h.reject(w, "forbidden", http.StatusForbidden, "this rule namespace is managed from Git")

		return
	}

	if route.allowed {
		if err := validateManagementBody(r, route); err != nil {
			h.reject(w, "body", http.StatusBadRequest, err.Error())

			return
		}
	}

	if route.manage && route.ruleNamespace != "" {
		deadline := time.Now().Add(h.config.RequestTimeout)
		if !authentication.ExpiresAt.IsZero() && authentication.ExpiresAt.Before(deadline) {
			deadline = authentication.ExpiresAt
		}

		ctx, cancel := context.WithDeadline(r.Context(), deadline)
		defer cancel()

		r = r.Clone(ctx)

		managed, err := h.ruleNamespaceManaged(r, tenants[0], route.ruleNamespace)
		if err != nil {
			h.reject(w, "unavailable", http.StatusBadGateway, "cannot verify rule namespace ownership")

			return
		}

		if managed {
			h.reject(w, "forbidden", http.StatusForbidden, "this rule namespace is managed from Kubernetes")

			return
		}
	}

	if route.rewrite != "" {
		r = r.Clone(r.Context())
		copyURL := *r.URL
		r.URL = &copyURL
		r.URL.Path = route.rewrite
		r.URL.RawPath = ""
	}

	h.forward(w, r, strings.Join(tenants, h.config.TenantSeparator), authentication.ExpiresAt, "allowed")
}

func (h *Handler) forward(w http.ResponseWriter, r *http.Request, tenant string, expiresAt time.Time, outcome string) {
	if r.ContentLength > h.config.MaxBodyBytes {
		h.reject(w, "body", http.StatusRequestEntityTooLarge, "request body too large")

		return
	}

	deadline := time.Now().Add(h.config.RequestTimeout)
	if !expiresAt.IsZero() && expiresAt.Before(deadline) {
		deadline = expiresAt
	}

	ctx, cancel := context.WithDeadline(r.Context(), deadline)
	defer cancel()

	ctx = context.WithValue(ctx, authorizedTenantKey{}, tenant)
	request := r.Clone(ctx)
	request.Body = http.MaxBytesReader(w, request.Body, h.config.MaxBodyBytes)
	h.requests.WithLabelValues(outcome).Inc()
	h.proxy.ServeHTTP(w, request)
}

func (h *Handler) reject(w http.ResponseWriter, outcome string, status int, message string) {
	h.requests.WithLabelValues(outcome).Inc()
	http.Error(w, message, status)
}

func (h *Handler) unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="read-proxy"`)
	h.reject(w, "unauthorized", http.StatusUnauthorized, "valid bearer token required")
}

func matchesPath(patterns []*regexp.Regexp, value string) bool {
	for _, pattern := range patterns {
		if pattern.MatchString(value) {
			return true
		}
	}

	return false
}
