package config

import (
	"flag"
	"reflect"
	"testing"
)

func TestServiceAccountFlagsOnlyOverrideExplicitArguments(t *testing.T) {
	for _, args := range [][]string{nil, {"--service-account-auth=false"}, {"--service-account-audience=custom", "--service-account-selector=custom.example/writer=true"}} {
		cfg := &Config{ServiceAccountAuth: ServiceAccountAuthConfig{Enabled: true, Audience: "from-yaml", ServiceAccountSelector: DefaultServiceAccountSelector}}
		want := cfg.ServiceAccountAuth
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		var overrides ServiceAccountAuthFlags
		overrides.Register(fs)
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		switch len(args) {
		case 1:
			want.Enabled = false
		case 2:
			want.Audience, want.ServiceAccountSelector = "custom", "custom.example/writer=true"
		}
		overrides.Apply(fs, cfg)
		if !reflect.DeepEqual(cfg.ServiceAccountAuth, want) {
			t.Fatalf("config=%+v want=%+v", cfg.ServiceAccountAuth, want)
		}
	}
}

func TestServiceAccountAuthConfigurationFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Config)
		valid  bool
	}{
		{name: "valid", valid: true},
		{name: "disabled", change: func(c *Config) {
			c.ServiceAccountAuth.Enabled = false
			c.ServiceAccountAuth.ServiceAccountSelector = ""
			c.Tenant = nil
		}, valid: true},
		{name: "missing_service_account_selector", change: func(c *Config) { c.ServiceAccountAuth.ServiceAccountSelector = "" }},
		{name: "invalid_service_account_selector", change: func(c *Config) { c.ServiceAccountAuth.ServiceAccountSelector = "bad=(" }},
		{name: "invalid_namespace_selector", change: func(c *Config) {
			c.Selector.MatchExpressions = []LabelSelectorRequirement{{Key: "monitoring", Operator: "Invalid"}}
		}},
		{name: "missing_audience", change: func(c *Config) { c.ServiceAccountAuth.Audience = "" }},
		{name: "whitespace_audience", change: func(c *Config) { c.ServiceAccountAuth.Audience = "invalid audience" }},
		{name: "tenant_header_disabled", change: func(c *Config) { c.Tenant.SetHeader = false }},
		{name: "tenant_header_missing", change: func(c *Config) { c.Tenant.Header = "" }},
		{name: "credential_header", change: func(c *Config) { c.Tenant.Header = "Authorization" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &Config{ServiceAccountAuth: ServiceAccountAuthConfig{Enabled: true, Audience: DefaultServiceAccountAudience, ServiceAccountSelector: DefaultServiceAccountSelector}, Tenant: &TenantConfig{SetHeader: true, Header: "X-Scope-OrgID"}}
			if tc.change != nil {
				tc.change(cfg)
			}
			if err := cfg.ValidateServiceAccountAuth(); (err == nil) != tc.valid {
				t.Fatalf("validation error=%v, want valid=%v", err, tc.valid)
			}
		})
	}
}
