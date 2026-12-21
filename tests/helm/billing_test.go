//go:build helm

// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package helm_test

import (
	"bytes"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/yaml"
)

func TestBillingPrefixDoesNotPublishPrivateIntermediates(t *testing.T) {
	raw, err := exec.Command("helm", "template", "billing", "../../charts/capsule-billing", "-f", "../../docs/examples/billing/values.yaml").CombinedOutput()
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, raw)
	}
	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(raw), 4096)
	var relabels []any
	var records []string
	for {
		var object unstructured.Unstructured
		if err := decoder.Decode(&object); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		switch object.GetKind() {
		case "Prometheus":
			writers, _, _ := unstructured.NestedSlice(object.Object, "spec", "remoteWrite")
			relabels = writers[0].(map[string]any)["writeRelabelConfigs"].([]any)
		case "PrometheusRule":
			groups, _, _ := unstructured.NestedSlice(object.Object, "spec", "groups")
			for _, group := range groups {
				for _, rule := range group.(map[string]any)["rules"].([]any) {
					records = append(records, rule.(map[string]any)["record"].(string))
				}
			}
		}
	}
	if len(relabels) == 0 || len(records) == 0 {
		t.Fatal("missing evaluator relabels or billing records")
	}
	for _, record := range records {
		if !strings.HasPrefix(record, "capsule:billing:") {
			t.Errorf("incorrect billing prefix: %s", record)
		}
	}
	for _, tc := range []struct {
		name, tenant string
		want         bool
	}{
		{"capsule:billing:total_cost:sum", "solar", true},
		{"capsule:billing:namespace_cost:sum", "solar", true},
		{"capsule:billing:used", "solar", true},
		{"capsule:billing:internal:usage_raw", "solar", false},
		{"capsule:billing:internal:quota_allocated", "solar", false},
		{"capsule:billing:internal:global_quota_allocated", "", false},
		{"capsule:billing:total_cost:sum", "", false},
		{"capsule_global_resource_quota_usage", "solar", false},
	} {
		keep := true
		labels := map[string]string{"__name__": tc.name, "tenant": tc.tenant}
		for _, entry := range relabels {
			rule := entry.(map[string]any)
			action := rule["action"].(string)
			if action != "keep" && action != "drop" {
				continue
			}
			var values []string
			for _, label := range rule["sourceLabels"].([]any) {
				values = append(values, labels[label.(string)])
			}
			matched := regexp.MustCompile("^(?:" + rule["regex"].(string) + ")$").MatchString(strings.Join(values, ";"))
			if action == "keep" && !matched || action == "drop" && matched {
				keep = false
				break
			}
		}
		if keep != tc.want {
			t.Errorf("remote write %s tenant=%q: got %t, want %t", tc.name, tc.tenant, keep, tc.want)
		}
	}
}
