// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package grafanaorgsync

import (
	"errors"
	"flag"
	"net"
	"net/url"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"

	policywatch "github.com/peak-scale/observability-tenancy/internal/controllers/authorization"
	"github.com/peak-scale/observability-tenancy/internal/meta"
)

const schemeHTTPS = "https"

type Config struct {
	RefreshInterval                                          time.Duration
	GrafanaURL, CredentialsFile, ProviderConfigFile          string
	RoleBindingSelector, NamespaceSelector, WatchNamespace   string
	AuthorizationGroup, AuthorizationResource                string
	UsernameClaim, GroupsClaim, UsernamePrefix, GroupsPrefix string
	SyncInterval, CacheTTL, RequestTimeout                   time.Duration
	MaxCachedOrganizations                                   int
	AllowInsecure                                            bool
}

func (c *Config) RegisterFlags(fs *flag.FlagSet) {
	fs.StringVar(&c.GrafanaURL, "grafana-url", "http://127.0.0.1:3000", "Grafana URL; HTTP is allowed on loopback by default.")
	fs.StringVar(&c.CredentialsFile, "grafana-credentials-file", "", "JSON file with Grafana server administrator username and password; reread for rotation.")
	fs.StringVar(&c.ProviderConfigFile, "provider-config-file", "", "Authoritative JSON/YAML SSO API body containing settings, including provider secrets; reread on each synchronization.")
	fs.StringVar(&c.RoleBindingSelector, "rolebinding-selector", meta.LabelAccess+"=shared", "Nonempty authorization RoleBinding label selector.")
	fs.StringVar(&c.NamespaceSelector, "namespace-selector", "", "Select namespaces whose bindings grant access.")
	fs.StringVar(&c.WatchNamespace, "watch-namespace", "", "Optional fixed namespace restriction in addition to namespace-selector.")
	fs.StringVar(&c.AuthorizationGroup, "authorization-api-group", "observability.projectcapsule.dev", "Grant API group.")
	fs.StringVar(&c.AuthorizationResource, "authorization-resource", "organizations", "Grant resource; resourceNames identify existing Grafana organizations by name.")
	fs.StringVar(&c.UsernameClaim, "oidc-username-claim", "sub", "Top-level username claim, matching the read proxy.")
	fs.StringVar(&c.GroupsClaim, "oidc-groups-claim", "groups", "Top-level groups claim, matching the read proxy.")
	fs.StringVar(&c.UsernamePrefix, "oidc-username-prefix", "oidc:", "Prefix used in User subjects.")
	fs.StringVar(&c.GroupsPrefix, "oidc-groups-prefix", "oidc:", "Prefix used in Group subjects.")
	fs.DurationVar(&c.RefreshInterval, "provider-refresh-interval", 5*time.Minute, "Reassert the complete provider configuration periodically, including secrets hidden by Grafana API responses.")
	fs.DurationVar(&c.SyncInterval, "sync-interval", 30*time.Second, "Maximum delay for configuration reload, drift detection and retries.")
	fs.DurationVar(&c.CacheTTL, "organization-cache-ttl", time.Minute, "Maximum name-to-ID cache age; deleted or renamed organizations are re-resolved after expiry.")
	fs.DurationVar(&c.RequestTimeout, "request-timeout", 10*time.Second, "Timeout per Grafana API request.")
	fs.IntVar(&c.MaxCachedOrganizations, "max-cached-organizations", 10000, "Maximum cached organization name-to-ID entries.")
	fs.BoolVar(&c.AllowInsecure, "grafana-allow-insecure", false, "Allow HTTP to a non-loopback Grafana endpoint.")
}

func (c Config) Validate() error {
	u, err := url.Parse(c.GrafanaURL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != schemeHTTPS) {
		return errors.New("grafana-url must be HTTP(S), without credentials, query or fragment")
	}

	ip := net.ParseIP(u.Hostname())

	loopback := u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
	if u.Scheme != schemeHTTPS && !loopback && !c.AllowInsecure {
		return errors.New("non-loopback Grafana URLs require HTTPS or grafana-allow-insecure")
	}

	if c.CredentialsFile == "" || c.ProviderConfigFile == "" {
		return errors.New("grafana-credentials-file and provider-config-file are required")
	}

	if c.AuthorizationGroup == "" || c.AuthorizationResource == "" || c.UsernameClaim == "" || c.GroupsClaim == "" {
		return errors.New("authorization resource/group and OIDC claim names are required")
	}

	if c.RefreshInterval <= 0 || c.SyncInterval <= 0 || c.CacheTTL <= 0 || c.RequestTimeout <= 0 || c.MaxCachedOrganizations < 1 {
		return errors.New("intervals, timeouts and cache bounds must be positive")
	}

	if c.WatchNamespace != "" && len(validation.IsDNS1123Label(c.WatchNamespace)) > 0 {
		return errors.New("invalid watch-namespace")
	}

	if _, err = policywatch.CacheOptions(c.RoleBindingSelector, c.NamespaceSelector, c.WatchNamespace); err != nil {
		return err
	}

	return nil
}

func validName(name string) bool {
	return name != "" && name != "*" && strings.TrimSpace(name) == name && !strings.ContainsFunc(name, func(r rune) bool { return r < 32 || r == 127 })
}
