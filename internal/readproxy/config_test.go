// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package readproxy

import (
	"flag"
	"slices"
	"strings"
	"testing"
)

func TestConfigValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Config)
	}{
		{"missing upstream", func(c *Config) { c.UpstreamURL = "" }},
		{"upstream credentials", func(c *Config) { c.UpstreamURL = "https://user:password@example.com" }},
		{"reserved header", func(c *Config) { c.TenantHeader = "Authorization" }},
		{"invalid header", func(c *Config) { c.TenantHeader = "Bad Header" }},
		{"empty binding selector", func(c *Config) { c.RoleBindingSelector = "" }},
		{"bad binding selector", func(c *Config) { c.RoleBindingSelector = "bad=(" }},
		{"bad namespace selector", func(c *Config) { c.NamespaceSelector = "bad=(" }},
		{"insecure issuer", func(c *Config) { c.IssuerURL = "http://issuer.example" }},
		{"missing audience", func(c *Config) { c.Audience = "" }},
		{"bad route", func(c *Config) { c.AllowedPaths = []string{"["} }},
		{"bad public route", func(c *Config) { c.PublicPaths = []string{"["} }},
		{"bad method", func(c *Config) { c.AllowedMethods = "get" }},
		{"bad separator", func(c *Config) { c.TenantSeparator = "," }},
		{"bad bounds", func(c *Config) { c.MaxTenants = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testConfig()
			tc.mutate(&c)
			if c.Validate() == nil {
				t.Fatal("expected validation error")
			}
		})
	}
	if err := testConfig().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestPublicPathFlagDefaultsAndRepeatedValues(t *testing.T) {
	var c Config
	flags := flag.NewFlagSet("read-proxy", flag.ContinueOnError)
	c.RegisterFlags(flags)
	if len(c.PublicPaths) != 0 {
		t.Fatalf("public endpoints must default to empty: %v", c.PublicPaths)
	}
	want := []string{"/ready", "/version(?:/v[0-9]+)?"}
	if err := flags.Parse([]string{"--public-path=" + want[0], "--public-path=" + want[1]}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.PublicPaths, want) {
		t.Fatalf("public paths=%v, want %v", c.PublicPaths, want)
	}
	c = testConfig()
	c.AllowedPaths = nil
	c.PublicPaths = want
	if err := c.Validate(); err != nil {
		t.Fatalf("public endpoints need no protected paths: %v", err)
	}
	c.PublicPaths = []string{"["}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "public-path") {
		t.Fatalf("invalid public regex was not identified: %v", err)
	}
}
