// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package otlpproxy

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/labels"

	"github.com/peak-scale/observability-tenancy/internal/config"
	"github.com/peak-scale/observability-tenancy/internal/meta"
)

type Endpoint struct {
	HTTP string
	GRPC string
}

const (
	signalTraces        = "traces"
	signalMetrics       = "metrics"
	signalLogs          = "logs"
	transportHTTP       = "http"
	transportGRPC       = "grpc"
	schemeHTTPS         = "https"
	contentTypeProtobuf = "application/x-protobuf"
	contentTypeJSON     = "application/json"
	contentTypeGRPC     = "application/grpc"
)

type Config struct {
	ListenAddress          string
	MetricsAddress         string
	HealthAddress          string
	TLSCertFile            string
	TLSKeyFile             string
	UpstreamCAFile         string
	NamespaceSelector      string
	Audience               string
	ServiceAccountSelector string
	MaxBodyBytes           int64
	MaxConcurrentRequests  int
	RequestTimeout         time.Duration
	ShutdownTimeout        time.Duration
	Traces                 Endpoint
	Metrics                Endpoint
	Logs                   Endpoint
}

func (c *Config) RegisterFlags(fs *flag.FlagSet) {
	fs.StringVar(&c.ListenAddress, "listen-address", ":4318", "OTLP/HTTP and native OTLP/gRPC listener (HTTP/2 supported).")
	fs.StringVar(&c.MetricsAddress, "metrics-bind-address", ":8081", "Metrics listener; 0 disables it.")
	fs.StringVar(&c.HealthAddress, "health-probe-bind-address", ":10080", "Health and readiness listener.")
	fs.StringVar(&c.TLSCertFile, "tls-cert-file", "", "Optional inbound TLS certificate; configure with tls-key-file.")
	fs.StringVar(&c.TLSKeyFile, "tls-key-file", "", "Optional inbound TLS private key.")
	fs.StringVar(&c.UpstreamCAFile, "upstream-ca-file", "", "Additional PEM CA bundle for upstream TLS verification.")
	fs.StringVar(&c.NamespaceSelector, "namespace-selector", meta.LabelEnabled+"=true", "Namespaces whose labelled ServiceAccounts may send OTLP.")
	fs.StringVar(&c.Audience, "service-account-audience", config.DefaultServiceAccountAudience, "Required TokenReview audience.")
	fs.StringVar(&c.ServiceAccountSelector, "service-account-selector", config.DefaultServiceAccountSelector, "Nonempty opt-in ServiceAccount label selector.")
	fs.Int64Var(&c.MaxBodyBytes, "max-body-bytes", 8<<20, "Maximum wire request body, including gRPC framing and compressed bytes.")
	fs.IntVar(&c.MaxConcurrentRequests, "max-concurrent-requests", 8, "Maximum active requests, including authentication and bounded body buffering.")
	fs.DurationVar(&c.RequestTimeout, "request-timeout", 30*time.Second, "Deadline for authentication, body read and upstream response.")
	fs.DurationVar(&c.ShutdownTimeout, "shutdown-timeout", 30*time.Second, "Maximum graceful shutdown duration.")

	for name, endpoint := range map[string]*Endpoint{signalTraces: &c.Traces, signalMetrics: &c.Metrics, signalLogs: &c.Logs} {
		fs.StringVar(&endpoint.HTTP, name+"-http-url", "", "OTLP/HTTP backend root; its path prefixes /v1/"+name+". Empty disables this signal/transport.")
		fs.StringVar(&endpoint.GRPC, name+"-grpc-url", "", "Native OTLP/gRPC backend URL (http for h2c, https for TLS). Empty disables this signal/transport.")
	}
}

func (c Config) ServiceAccountAuth() config.ServiceAccountAuthConfig {
	return config.ServiceAccountAuthConfig{Enabled: true, Audience: c.Audience, ServiceAccountSelector: c.ServiceAccountSelector}
}

func (c Config) Validate() error {
	if c.ListenAddress == "" || c.HealthAddress == "" || c.MaxBodyBytes <= 0 || c.MaxBodyBytes > 1<<30 || c.MaxConcurrentRequests < 1 || c.MaxConcurrentRequests > 1024 || c.RequestTimeout <= 0 || c.ShutdownTimeout <= 0 {
		return errors.New("listeners, positive bounded request limits and positive timeouts are required")
	}

	if (c.TLSCertFile == "") != (c.TLSKeyFile == "") {
		return errors.New("tls-cert-file and tls-key-file must be configured together")
	}

	if _, err := labels.Parse(c.NamespaceSelector); err != nil {
		return fmt.Errorf("invalid namespace selector: %w", err)
	}

	if err := c.ServiceAccountAuth().Validate(); err != nil {
		return err
	}

	enabled := false

	for _, endpoint := range []Endpoint{c.Traces, c.Metrics, c.Logs} {
		for _, pair := range []struct {
			value string
			grpc  bool
		}{{endpoint.HTTP, false}, {endpoint.GRPC, true}} {
			if pair.value == "" {
				continue
			}

			enabled = true

			u, err := url.Parse(pair.value)
			if err != nil || u.Host == "" || (u.Scheme != transportHTTP && u.Scheme != schemeHTTPS) || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || (pair.grpc && strings.Trim(u.Path, "/") != "") {
				return fmt.Errorf("invalid upstream URL %q: require an http(s) root without credentials/query/fragment; gRPC cannot have a path prefix", pair.value)
			}
		}
	}

	if !enabled {
		return errors.New("configure at least one OTLP signal/transport upstream")
	}

	return nil
}
