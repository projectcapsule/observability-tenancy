package config_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/peak-scale/observability-tenancy/internal/config"
)

func TestResourceLimits(t *testing.T) {
	for _, tc := range []struct {
		name, yaml string
		wantErr    bool
	}{
		{"defaults", "", false},
		{"overrides", "maxDecodedBodySize: 1024\nmaxInFlightBytes: 4096\nmaxConnectionsPerHost: 2\ntimeout: 3s\n", false},
		{"negative decoded size", "maxDecodedBodySize: -1\n", true},
		{"negative budget", "maxInFlightBytes: -1\n", true},
		{"negative connections", "maxConnectionsPerHost: -1\n", true},
		{"negative concurrency", "concurrency: -1\n", true},
		{"negative timeout", "timeout: -1s\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(fmt.Sprintf("backend:\n  url: http://backend\n%s", tc.yaml)), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Load(path)
			if tc.wantErr {
				if err == nil {
					t.Fatal("accepted invalid limits")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "defaults" {
				if cfg.MaxDecodedBodySize != config.DefaultMaxDecodedBodySize || cfg.MaxInFlightBytes != config.DefaultMaxInFlightBytes || cfg.Timeout != 10*time.Second {
					t.Fatalf("incorrect defaults: %+v", cfg)
				}
			} else if cfg.MaxDecodedBodySize != 1024 || cfg.MaxInFlightBytes != 4096 || cfg.MaxConnsPerHost != 2 || cfg.Timeout != 3*time.Second {
				t.Fatalf("incorrect overrides: %+v", cfg)
			}
		})
	}
}
