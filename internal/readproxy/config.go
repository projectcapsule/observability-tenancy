// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package readproxy

import (
	"errors"
	"flag"
	"fmt"
	"net/textproto"
	"net/url"
	"regexp"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/peak-scale/observability-tenancy/internal/meta"
)

const (
	schemeHTTP  = "http"
	schemeHTTPS = "https"
)

// Config defines an authenticated, backend-independent tenant gateway.
type Config struct {
	ListenAddress            string
	UpstreamURL              string
	TenantHeader             string
	TenantSeparator          string
	RoleBindingSelector      string
	NamespaceSelector        string
	WatchNamespace           string
	AuthorizationGroup       string
	AuthorizationResource    string
	AuthorizationVerb        string
	IssuerURL                string
	Audience                 string
	JWKSURL                  string
	UsernameClaim            string
	GroupsClaim              string
	UsernamePrefix           string
	GroupsPrefix             string
	AllowInsecureIssuer      bool
	AllowedMethods           string
	AllowedPaths             []string
	PublicPaths              []string
	MaxTenants               int
	MaxHeaderBytes           int
	MaxBodyBytes             int64
	RequestTimeout           time.Duration
	ForwardAuthorization     bool
	EnableAlertingManagement bool
}

// RegisterFlags binds the complete read proxy configuration to fs.
func (c *Config) RegisterFlags(fs *flag.FlagSet) {
	fs.StringVar(&c.ListenAddress, "listen-address", ":8080", "Address for proxy requests.")
	fs.StringVar(&c.UpstreamURL, "upstream-url", "", "Fixed HTTP(S) upstream, optionally including a path prefix.")
	fs.StringVar(&c.TenantHeader, "tenant-header", "X-Scope-OrgID", "Header containing the explicitly requested tenant IDs.")
	fs.StringVar(&c.TenantSeparator, "tenant-separator", "|", "Single-character tenant separator.")
	fs.StringVar(&c.RoleBindingSelector, "rolebinding-selector", meta.LabelAccess+"=shared", "Nonempty label selector for authorization RoleBindings.")
	fs.StringVar(&c.NamespaceSelector, "namespace-selector", "", "Label selector for namespaces whose bindings may grant access; empty selects all namespaces.")
	fs.StringVar(&c.WatchNamespace, "watch-namespace", "", "Restrict RoleBindings and Roles to this namespace, in addition to namespace-selector.")
	fs.StringVar(&c.AuthorizationGroup, "authorization-api-group", "observability.projectcapsule.dev", "API group used by grant policy rules.")
	fs.StringVar(&c.AuthorizationResource, "authorization-resource", "organizations", "Resource used by grant policy rules.")
	fs.StringVar(&c.AuthorizationVerb, "authorization-verb", "query", "Verb used by grant policy rules.")
	fs.StringVar(&c.IssuerURL, "oidc-issuer-url", "", "Expected OIDC issuer URL; HTTPS is required unless explicitly allowed.")
	fs.StringVar(&c.Audience, "oidc-audience", "", "Required token audience.")
	fs.StringVar(&c.JWKSURL, "oidc-jwks-url", "", "Optional explicit JWKS URL; otherwise use OIDC discovery.")
	fs.StringVar(&c.UsernameClaim, "oidc-username-claim", "sub", "Top-level string claim used for User subjects.")
	fs.StringVar(&c.GroupsClaim, "oidc-groups-claim", "groups", "Optional top-level array-of-strings claim used for Group subjects.")
	fs.StringVar(&c.UsernamePrefix, "oidc-username-prefix", "oidc:", "Prefix added to the verified username claim.")
	fs.StringVar(&c.GroupsPrefix, "oidc-groups-prefix", "oidc:", "Prefix added to verified group claims.")
	fs.BoolVar(&c.AllowInsecureIssuer, "oidc-allow-insecure-issuer", false, "Allow HTTP issuer/JWKS URLs for isolated test environments.")
	fs.StringVar(&c.AllowedMethods, "allowed-methods", "GET,POST", "Comma-separated permitted HTTP methods for protected and public paths.")
	fs.Func("allowed-path", "Repeatable full-path regular expression requiring authentication and authorized tenant scope.", func(value string) error {
		c.AllowedPaths = append(c.AllowedPaths, value)

		return nil
	})
	fs.Func("public-path", "Repeatable full-path regular expression forwarded without authentication or a tenant header; empty disables public endpoints.", func(value string) error {
		c.PublicPaths = append(c.PublicPaths, value)

		return nil
	})
	fs.IntVar(&c.MaxTenants, "max-tenants", 32, "Maximum tenant IDs in a request before deduplication.")
	fs.IntVar(&c.MaxHeaderBytes, "max-header-bytes", 16384, "Maximum request header bytes.")
	fs.Int64Var(&c.MaxBodyBytes, "max-body-bytes", 32<<20, "Maximum streamed request body bytes.")
	fs.DurationVar(&c.RequestTimeout, "request-timeout", 5*time.Minute, "Maximum request or stream duration, also bounded by token expiry.")
	fs.BoolVar(&c.ForwardAuthorization, "forward-authorization", false, "Forward the verified Authorization header to the trusted upstream; default removes it.")
	fs.BoolVar(&c.EnableAlertingManagement, "enable-alerting-management", false, "Enable single-tenant Mimir ruler and Alertmanager UI operations, requiring Grafana Editor/Admin grants for writes and notification configuration reads.")
}

// Validate rejects ambiguous or unsafe startup configuration.
func (c Config) Validate() error {
	if c.EnableAlertingManagement && c.AuthorizationVerb != "query" {
		return errors.New("alerting management requires the query authorization baseline")
	}

	u, err := url.Parse(c.UpstreamURL)
	if err != nil || u == nil || (u.Scheme != schemeHTTP && u.Scheme != schemeHTTPS) || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("upstream-url must be an HTTP(S) URL without credentials, query, or fragment")
	}

	if c.TenantHeader == "" || !validHeaderName(c.TenantHeader) {
		return errors.New("tenant-header must be a valid HTTP header name")
	}

	switch strings.ToLower(c.TenantHeader) {
	case "authorization", "proxy-authorization", "cookie", "connection", "host", "content-length", "transfer-encoding", "forwarded", "upgrade", "te", "trailer":
		return errors.New("tenant-header cannot be a transport or authentication header")
	}

	if len(c.TenantSeparator) != 1 || strings.ContainsAny(c.TenantSeparator, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789,: \t\r\n") || c.TenantSeparator[0] < 33 || c.TenantSeparator[0] > 126 {
		return errors.New("tenant-separator must be one printable, non-alphanumeric delimiter other than comma or colon")
	}

	if err := c.validateAuthorization(); err != nil {
		return err
	}

	if err := c.validateOIDC(); err != nil {
		return err
	}

	if c.MaxTenants < 1 || c.MaxHeaderBytes < 1024 || c.MaxBodyBytes < 1 || c.RequestTimeout <= 0 {
		return errors.New("tenant, header, body, and timeout limits must be positive")
	}

	if _, _, err = compileRoutes(c); err != nil {
		return err
	}

	if _, err = compilePaths("public-path", c.PublicPaths); err != nil {
		return err
	}

	return nil
}

func validHeaderName(name string) bool {
	if textproto.CanonicalMIMEHeaderKey(name) == "" {
		return false
	}

	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune("!#$%&'*+-.^_`|~", r):
		default:
			return false
		}
	}

	return true
}

func compileRoutes(c Config) (map[string]bool, []*regexp.Regexp, error) {
	methods := make(map[string]bool)

	for method := range strings.SplitSeq(c.AllowedMethods, ",") {
		method = strings.TrimSpace(method)
		if !validHeaderName(method) || method != strings.ToUpper(method) {
			return nil, nil, errors.New("allowed-methods must contain uppercase HTTP method names")
		}

		methods[method] = true
	}

	paths, err := compilePaths("allowed-path", c.AllowedPaths)

	return methods, paths, err
}

func compilePaths(flagName string, patterns []string) ([]*regexp.Regexp, error) {
	paths := make([]*regexp.Regexp, 0, len(patterns))
	for _, pattern := range patterns {
		compiled, err := regexp.Compile("^(?:" + pattern + ")$")
		if err != nil {
			return nil, fmt.Errorf("invalid %s: %w", flagName, err)
		}

		paths = append(paths, compiled)
	}

	return paths, nil
}

// ValidTenantID checks an opaque header value without accepting ambiguous separators.
func ValidTenantID(id, separator string) bool {
	if id == "" || id == "." || id == parentSegment || len(id) > 150 || strings.Contains(id, separator) || strings.ContainsAny(id, ",:") {
		return false
	}

	for _, r := range id {
		if r < 33 || r > 126 {
			return false
		}
	}

	return true
}

func (c Config) validateAuthorization() error {
	selector, err := labels.Parse(c.RoleBindingSelector)
	if err != nil || selector.Empty() {
		return errors.New("rolebinding-selector must be a valid nonempty label selector")
	}

	if _, err = labels.Parse(c.NamespaceSelector); err != nil {
		return fmt.Errorf("invalid namespace-selector: %w", err)
	}

	if c.WatchNamespace != "" && len(validation.IsDNS1123Label(c.WatchNamespace)) > 0 {
		return errors.New("watch-namespace must be a valid namespace name")
	}

	if c.AuthorizationGroup == "" || c.AuthorizationResource == "" || c.AuthorizationVerb == "" {
		return errors.New("authorization API group, resource, and verb are required")
	}

	return nil
}

func (c Config) validateOIDC() error {
	if c.Audience == "" || c.UsernameClaim == "" || c.GroupsClaim == "" {
		return errors.New("OIDC audience and claim names are required")
	}

	for _, value := range []string{c.IssuerURL, c.JWKSURL} {
		if value != "" && !validOIDCURL(value, c.AllowInsecureIssuer) {
			return errors.New("OIDC URLs must use HTTPS without credentials or fragments")
		}
	}

	if c.IssuerURL == "" {
		return errors.New("oidc-issuer-url is required")
	}

	return nil
}

func validOIDCURL(value string, allowHTTP bool) bool {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
		return false
	}

	return parsed.Scheme == schemeHTTPS || (allowHTTP && parsed.Scheme == schemeHTTP)
}
