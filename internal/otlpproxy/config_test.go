// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package otlpproxy

import "testing"

func TestGatewayConfigurationCannotEnableAnAmbiguousUpstreamOrDisableAuthentication(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Config)
	}{
		{"no upstream", func(c *Config) { c.Traces.HTTP = "" }},
		{"credentials in upstream", func(c *Config) { c.Traces.HTTP = "https://user:secret@tempo.example" }},
		{"upstream query", func(c *Config) { c.Traces.HTTP = "http://tempo.example?tenant=other" }},
		{"non HTTP upstream", func(c *Config) { c.Traces.HTTP = "ftp://tempo.example" }},
		{"gRPC path prefix", func(c *Config) { c.Traces.GRPC = "http://tempo.example/not-a-grpc-root" }},
		{"missing TLS key", func(c *Config) { c.TLSCertFile = "cert.pem" }},
		{"empty opt-in selector", func(c *Config) { c.ServiceAccountSelector = "" }},
		{"missing audience", func(c *Config) { c.Audience = "" }},
		{"malformed namespace selector", func(c *Config) { c.NamespaceSelector = "bad in (" }},
		{"unbounded size", func(c *Config) { c.MaxBodyBytes = 0 }},
		{"unbounded concurrency", func(c *Config) { c.MaxConcurrentRequests = 0 }},
		{"unbounded deadline", func(c *Config) { c.RequestTimeout = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testConfig()
			c.Traces.HTTP = "http://tempo.example"
			tc.change(&c)
			if err := c.Validate(); err == nil {
				t.Fatal("unsafe configuration accepted")
			}
		})
	}
}
