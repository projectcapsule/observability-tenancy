package config

import (
	"errors"
	"flag"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/peak-scale/observability-tenancy/internal/meta"
)

const (
	DefaultServiceAccountAudience = "observability-write"
	DefaultServiceAccountSelector = meta.LabelWrite + "=true"
)

// ServiceAccountAuthConfig controls inbound write authentication independently
// of the proxy's credentials for its upstream.
type ServiceAccountAuthConfig struct {
	Enabled                bool   `yaml:"enabled"`
	Audience               string `default:"observability-write"                                yaml:"audience"`
	ServiceAccountSelector string `default:"observability.addons.projectcapsule.dev/write=true" yaml:"serviceAccountSelector"`
}

// ServiceAccountAuthFlags only overrides YAML fields explicitly passed on the CLI.
type ServiceAccountAuthFlags struct{ values ServiceAccountAuthConfig }

func (f *ServiceAccountAuthFlags) Register(fs *flag.FlagSet) {
	fs.BoolVar(&f.values.Enabled, "service-account-auth", false, "Require a verified, selected Kubernetes ServiceAccount writing to its namespace's org.")
	fs.StringVar(&f.values.Audience, "service-account-audience", DefaultServiceAccountAudience, "Required audience for inbound ServiceAccount tokens.")
	fs.StringVar(&f.values.ServiceAccountSelector, "service-account-selector", DefaultServiceAccountSelector, "Nonempty label selector for ServiceAccounts allowed to write to their namespace's org.")
}

func (f *ServiceAccountAuthFlags) Apply(fs *flag.FlagSet, cfg *Config) {
	fs.Visit(func(value *flag.Flag) {
		switch value.Name {
		case "service-account-auth":
			cfg.ServiceAccountAuth.Enabled = f.values.Enabled
		case "service-account-audience":
			cfg.ServiceAccountAuth.Audience = f.values.Audience
		case "service-account-selector":
			cfg.ServiceAccountAuth.ServiceAccountSelector = f.values.ServiceAccountSelector
		}
	})
}

func (c ServiceAccountAuthConfig) Validate() error {
	if !c.Enabled {
		return nil
	}

	if c.Audience == "" || strings.ContainsAny(c.Audience, " \t\r\n") {
		return errors.New("service account audience must be nonempty and contain no whitespace")
	}

	selector, err := labels.Parse(c.ServiceAccountSelector)
	if err != nil || selector.Empty() {
		return errors.New("service account selector must be a valid nonempty label selector")
	}

	return nil
}

func (c *Config) ValidateServiceAccountAuth() error {
	if err := c.ServiceAccountAuth.Validate(); err != nil {
		return err
	}

	if !c.ServiceAccountAuth.Enabled {
		return nil
	}

	if c.Tenant == nil || !c.Tenant.SetHeader || !strings.EqualFold(c.Tenant.Header, "X-Scope-OrgID") {
		return errors.New("service account authentication requires tenant.setHeader and the X-Scope-OrgID tenant header")
	}

	if _, err := metav1.LabelSelectorAsSelector(c.Selector.Selector()); err != nil {
		return errors.New("namespace selector is invalid")
	}

	return nil
}
