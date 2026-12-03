// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package ruledistributor

import (
	"bytes"
	"io"
	"os"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/yaml"
)

func TestDocumentedRuleTargetsUseAnnotationsAndReachMultipleOrgs(t *testing.T) {
	data, err := os.ReadFile("../../docs/examples/prometheus-rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	namespaces := []*unstructured.Unstructured{ns("monitoring", "")}
	var rules []*unstructured.Unstructured
	for {
		var object unstructured.Unstructured
		if err := decoder.Decode(&object); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		for key, value := range object.GetLabels() {
			if len(validation.IsQualifiedName(key)) != 0 || len(validation.IsValidLabelValue(value)) != 0 {
				t.Fatalf("invalid Kubernetes label %s=%q", key, value)
			}
		}
		switch object.GetKind() {
		case "Namespace":
			namespaces = append(namespaces, &object)
		case "PrometheusRule":
			if object.GetName() == "selected-health" && (object.GetAnnotations()[OrgAnnotation] != "team-a,platform" || object.GetLabels()[OrgAnnotation] != "") {
				t.Fatal("documented multi-org target must be an annotation")
			}
			rules = append(rules, &object)
		}
	}
	plan, invalid := buildTest(t, namespaces, rules)
	if len(invalid) != 0 {
		t.Fatalf("documented routing rejected: %v", invalid)
	}
	for _, org := range []string{"team-a", "platform"} {
		if len(plan[org]["selected-health"]) != 1 {
			t.Fatalf("documented rule did not reach %s", org)
		}
	}
}
