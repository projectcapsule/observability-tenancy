//go:build helm

// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package helm_test

import (
	"bytes"
	"io"
	"os/exec"
	"reflect"
	"slices"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/yaml"
)

func render(t *testing.T, namespace string, flags ...string) map[string]*unstructured.Unstructured {
	t.Helper()
	args := append([]string{"template", "rules", "../../charts/cortex-rule-distributor", "--namespace", namespace}, flags...)
	raw, err := exec.Command("helm", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, raw)
	}
	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(raw), 4096)
	resources := map[string]*unstructured.Unstructured{}
	for {
		var object unstructured.Unstructured
		if err := decoder.Decode(&object); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if object.GetKind() != "" {
			resources[object.GetKind()] = &object
		}
	}
	return resources
}

func TestBackendConfigurationAndSharedLease(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		flags      []string
	}{
		{"cortex", "/api/v1/rules", nil},
		{"mimir", "/prometheus/config/v1/rules", []string{"--values", "../../charts/cortex-rule-distributor/ci/mimir-values.yaml"}},
		{"custom", "/edge/rules", []string{"--set", "ruler.apiPath=/edge/rules"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags := append(slices.Clone(tc.flags), "--set", "leaderElection.leaseName=mimir-rule-distributor", "--set-json", `watch.standaloneOrgs=["team-a","platform"]`)
			resources := render(t, "rules-system", flags...)
			deployment := resources["Deployment"]
			containers, _, _ := unstructured.NestedSlice(deployment.Object, "spec", "template", "spec", "containers")
			container := containers[0].(map[string]any)
			args, _, _ := unstructured.NestedStringSlice(container, "args")
			for _, want := range []string{"--ruler-api-path=" + tc.path, "--lease-name=mimir-rule-distributor", "--lease-namespace=rules-system", "--standalone-orgs=team-a,platform"} {
				if !slices.Contains(args, want) {
					t.Errorf("missing %q in %v", want, args)
				}
			}
			if resources["Lease"].GetName() != "mimir-rule-distributor" {
				t.Fatal("migration changed the shared leader Lease")
			}
			roleRules, _, _ := unstructured.NestedSlice(resources["Role"].Object, "rules")
			want := []any{map[string]any{"apiGroups": []any{"coordination.k8s.io"}, "resources": []any{"leases"}, "resourceNames": []any{"mimir-rule-distributor"}, "verbs": []any{"get", "update"}}}
			if !reflect.DeepEqual(roleRules, want) {
				t.Fatalf("lease permissions widened or mismatch: %v", roleRules)
			}
			readRules, _, _ := unstructured.NestedSlice(resources["ClusterRole"].Object, "rules")
			if len(readRules) != 2 {
				t.Fatalf("unexpected discovery permissions: %v", readRules)
			}
			for _, raw := range readRules {
				rule := raw.(map[string]any)
				verbs, _, _ := unstructured.NestedStringSlice(rule, "verbs")
				if !reflect.DeepEqual(verbs, []string{"get", "list", "watch"}) {
					t.Fatalf("discovery permissions are not read-only: %v", rule)
				}
			}
			if _, exists := resources["ServiceMonitor"]; exists {
				t.Fatal("default chart unexpectedly requires ServiceMonitor CRD")
			}
		})
	}
}

func TestServiceMonitorAndExternalRBAC(t *testing.T) {
	resources := render(t, "rules-system", "--set", "rbac.create=false,serviceAccount.create=false,serviceAccount.name=existing-writer,monitoring.serviceMonitor.enabled=true")
	for _, kind := range []string{"Role", "RoleBinding", "ClusterRole", "ClusterRoleBinding", "ServiceAccount"} {
		if resources[kind] != nil {
			t.Fatalf("created %s despite external RBAC/service-account settings", kind)
		}
	}
	serviceSelector, _, _ := unstructured.NestedStringMap(resources["Service"].Object, "spec", "selector")
	podLabels, _, _ := unstructured.NestedStringMap(resources["Deployment"].Object, "spec", "template", "metadata", "labels")
	monitorSelector, _, _ := unstructured.NestedStringMap(resources["ServiceMonitor"].Object, "spec", "selector", "matchLabels")
	if !reflect.DeepEqual(serviceSelector, podLabels) || !reflect.DeepEqual(monitorSelector, podLabels) {
		t.Fatal("health service or ServiceMonitor does not select the release's pods")
	}
	account, _, _ := unstructured.NestedString(resources["Deployment"].Object, "spec", "template", "spec", "serviceAccountName")
	if account != "existing-writer" {
		t.Fatal("external service account was not selected")
	}
	other := render(t, "another-namespace")
	base := render(t, "rules-system")
	if other["ClusterRole"].GetName() == base["ClusterRole"].GetName() {
		t.Fatal("same release name in different namespaces collides in cluster RBAC")
	}
}

func TestInvalidValuesFailBeforeDeployment(t *testing.T) {
	for _, value := range []string{"workers=0", "workers=33", "replicaCount=0", "ruler.url=", "ruler.apiPath="} {
		t.Run(value, func(t *testing.T) {
			raw, err := exec.Command("helm", "template", "rules", "../../charts/cortex-rule-distributor", "--set", value).CombinedOutput()
			if err == nil {
				t.Fatalf("accepted invalid values %q: %s", value, raw)
			}
		})
	}
}
