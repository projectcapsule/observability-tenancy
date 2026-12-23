package config

import (
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/creasty/defaults"
	"github.com/pkg/errors"
	fhu "github.com/valyala/fasthttp/fasthttputil"
	"go.yaml.in/yaml/v2"
)

const (
	DefaultMaxDecodedBodySize = 32 * 1024 * 1024
	DefaultMaxInFlightBytes   = 64 * 1024 * 1024
)

type Config struct {
	Bind               string        `default:"0.0.0.0:8080"       env:"BIND"      yaml:"bind"`
	Backend            *Backend      `yaml:"backend"`
	EnableIPv6         bool          `default:"false"              yaml:"ipv6"`
	HTTPErrorCode      int           `yaml:"httpErrorCode"`
	Selector           LabelSelector `yaml:"selector,omitempty"`
	Timeout            time.Duration `yaml:"timeout"`
	TimeoutShutdown    time.Duration `yaml:"timeoutShutdown"`
	Concurrency        int           `yaml:"concurrency"`
	Metadata           bool          `default:"true"               yaml:"metadata"`
	MaxConnDuration    time.Duration `yaml:"maxConnectionDuration"`
	MaxConnsPerHost    int           `yaml:"maxConnectionsPerHost"`
	MaxDecodedBodySize int           `yaml:"maxDecodedBodySize"`
	MaxInFlightBytes   int64         `yaml:"maxInFlightBytes"`
	Tenant             *TenantConfig `yaml:"tenant"`
	MetricRoutes       []MetricRoute `yaml:"metricRoutes"`
	PipeIn             *fhu.InmemoryListener
	PipeOut            *fhu.InmemoryListener

	ServiceAccountAuth ServiceAccountAuthConfig `yaml:"serviceAccountAuth"`
}

type Backend struct {
	URL  string `yaml:"url"`
	Auth struct {
		Username string `yaml:"username"`
		Password string `yaml:"password"`
	} `yaml:"auth"`
}

type TenantConfig struct {
	SetCapsuleTenantAsDefault bool     `yaml:"setCapsuleTenantAsDefault"`
	Labels                    []string `yaml:"labels"`
	SetNamespaceAsDefault     bool     `default:"false"                  yaml:"setNamespaceAsDefault"`
	Prefix                    string   `yaml:"prefix"`
	PrefixPreferSource        bool     `default:"false"                  yaml:"prefixPreferSource"`
	LabelRemove               bool     `default:"false"                  yaml:"labelRemove"`
	Header                    string   `default:"X-Scope-OrgID"          yaml:"header"`
	SetHeader                 bool     `default:"true"                   yaml:"setHeader"`
	TenantLabel               string   `yaml:"tenantLabel"`

	Default   string `yaml:"default"`
	AcceptAll bool   `default:"true" yaml:"acceptAll"`
}

// MetricRoute selects an org directly or resolves Capsule Tenant metadata.
type MetricRoute struct {
	Metrics       []string `yaml:"metrics"`
	Match         string   `yaml:"match"`
	Organization  string   `yaml:"organization"`
	CapsuleTenant string   `yaml:"capsuleTenant"`
	RemoveLabels  []string `yaml:"removeLabels"`
}

// NeedsTenantLookup keeps Capsule watches/RBAC opt-in for dynamic Tenant targets.
func (c *Config) NeedsTenantLookup() bool {
	return slices.ContainsFunc(c.MetricRoutes, func(rule MetricRoute) bool { return rule.CapsuleTenant != "" })
}

func Load(file string) (*Config, error) {
	cfg := &Config{}

	if file != "" {
		y, err := os.ReadFile(file)
		if err != nil {
			return nil, errors.Wrap(err, "Unable to read config")
		}

		if err := yaml.UnmarshalStrict(y, cfg); err != nil {
			return nil, errors.Wrap(err, "Unable to parse config")
		}
	}

	if err := env.Parse(cfg); err != nil {
		return nil, errors.Wrap(err, "Unable to parse env vars")
	}

	if cfg.Tenant == nil {
		cfg.Tenant = &TenantConfig{}
	}

	if err := defaults.Set(cfg); err != nil {
		return nil, errors.Wrap(err, "Unable to apply defaults")
	}

	if cfg.Backend == nil {
		return nil, errors.New("backend configuration is required")
	}

	if cfg.Backend.URL == "" {
		return nil, errors.New("backend URL is required")
	}

	if cfg.Concurrency == 0 {
		cfg.Concurrency = 512
	}

	// Default to the Label if list is empty
	if len(cfg.Tenant.Labels) == 0 {
		cfg.Tenant.Labels = append(cfg.Tenant.Labels, "__tenant__")
	}

	if cfg.MaxConnsPerHost == 0 {
		cfg.MaxConnsPerHost = 64
	}

	// With this Error Code, Alloy attempts to resend the request
	if cfg.HTTPErrorCode == 0 {
		cfg.HTTPErrorCode = 429
	}

	cfg.SetResourceDefaults()

	if cfg.MaxDecodedBodySize < 0 || cfg.MaxInFlightBytes < 0 || cfg.MaxConnsPerHost < 0 || cfg.Concurrency < 0 {
		return nil, fmt.Errorf("body size, in-flight byte, connection and concurrency limits must be positive")
	}

	if cfg.Timeout < 0 {
		return nil, fmt.Errorf("timeout must be positive")
	}

	return cfg, nil
}

// SetResourceDefaults also applies to handlers constructed without loading YAML.
func (c *Config) SetResourceDefaults() {
	if c.MaxConnsPerHost == 0 {
		c.MaxConnsPerHost = 64
	}

	if c.MaxDecodedBodySize == 0 {
		c.MaxDecodedBodySize = DefaultMaxDecodedBodySize
	}

	if c.MaxInFlightBytes == 0 {
		c.MaxInFlightBytes = DefaultMaxInFlightBytes
	}

	if c.Timeout == 0 {
		c.Timeout = 10 * time.Second
	}
}
