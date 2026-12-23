//go:build helm

// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package helm_test

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRevisionHistoryLimit(t *testing.T) {
	charts, err := filepath.Glob("../../charts/*/templates/deployment.yaml")
	if err != nil || len(charts) == 0 {
		t.Fatalf("no charts found: %v", err)
	}
	for _, file := range charts {
		chart := filepath.Dir(filepath.Dir(file))
		values, err := filepath.Glob(filepath.Join(chart, "ci", "*.yaml"))
		if err != nil || len(values) == 0 {
			t.Fatalf("no CI values for %s: %v", chart, err)
		}
		for _, tc := range []struct {
			name, value, want string
			invalid           bool
		}{
			{name: "unset"},
			{name: "null", value: "null"},
			{name: "zero", value: "0", want: "\n  revisionHistoryLimit: 0\n"},
			{name: "positive", value: "3", want: "\n  revisionHistoryLimit: 3\n"},
			{name: "negative", value: "-1", invalid: true},
			{name: "string", value: `"3"`, invalid: true},
		} {
			t.Run(filepath.Base(chart)+"/"+tc.name, func(t *testing.T) {
				args := []string{"template", "test", chart, "--values", values[0], "--show-only", "templates/deployment.yaml"}
				if filepath.Base(chart) == "grafana-org-sync" {
					args = append(args, "--set", "deployment.enabled=true")
				}
				if tc.value != "" {
					args = append(args, "--set-json", "revisionHistoryLimit="+tc.value)
				}
				raw, err := exec.Command("helm", args...).CombinedOutput()
				if tc.invalid {
					if err == nil || !strings.Contains(string(raw), "revisionHistoryLimit") {
						t.Fatalf("expected schema rejection, got %v\n%s", err, raw)
					}
					return
				}
				if err != nil {
					t.Fatalf("helm template: %v\n%s", err, raw)
				}
				if tc.want == "" && strings.Contains(string(raw), "revisionHistoryLimit") {
					t.Fatalf("unset limit was rendered:\n%s", raw)
				}
				if !strings.Contains(string(raw), tc.want) {
					t.Fatalf("missing %q in:\n%s", tc.want, raw)
				}
			})
		}
	}
}
