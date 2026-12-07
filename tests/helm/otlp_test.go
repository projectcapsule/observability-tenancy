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

func renderOTLP(t *testing.T, flags ...string) map[string]*unstructured.Unstructured {
	t.Helper()
	args := append([]string{"template", "otlp-proxy", "../../charts/otlp-proxy", "--namespace", "monitoring", "--values", "../../charts/otlp-proxy/ci/test-values.yaml"}, flags...)
	raw, err := exec.Command("helm", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("helm: %v\n%s", err, raw)
	}
	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(raw), 4096)
	resources := map[string]*unstructured.Unstructured{}
	for {
		var object unstructured.Unstructured
		err := decoder.Decode(&object)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if object.GetKind() != "" {
			resources[object.GetKind()] = &object
		}
	}
	return resources
}

func TestOTLPChartKeepsAuthenticationAndExposesBothTransports(t *testing.T) {
	resources := renderOTLP(t, "--set-string", "image.tag=validation", "--set", "monitoring.serviceMonitor.enabled=true,tls.secretName=inbound,upstreams.caSecretName=backend-ca")
	pod, _, _ := unstructured.NestedMap(resources["Deployment"].Object, "spec", "template", "spec")
	containers := pod["containers"].([]any)
	container := containers[0].(map[string]any)
	args, _, _ := unstructured.NestedStringSlice(container, "args")
	for _, want := range []string{"--service-account-audience=observability-write", "--service-account-selector=observability.addons.projectcapsule.dev/write=true", "--namespace-selector=observability.addons.projectcapsule.dev/enabled=true", "--traces-http-url=http://tempo-distributor.monitoring.svc:4318", "--traces-grpc-url=http://tempo-distributor.monitoring.svc:4317", "--metrics-http-url=", "--logs-grpc-url=", "--tls-cert-file=/etc/otlp/tls/tls.crt", "--upstream-ca-file=/etc/otlp/upstream-ca/ca.crt"} {
		if !slices.Contains(args, want) {
			t.Errorf("missing %q", want)
		}
	}
	if container["image"] != "ghcr.io/peak-scale/observability-tenancy/otlp-proxy:validation" || pod["automountServiceAccountToken"] != true {
		t.Fatal("image override or API authentication changed")
	}
	for _, value := range container["volumeMounts"].([]any) {
		mount := value.(map[string]any)
		if mount["readOnly"] != true || mount["subPath"] != nil {
			t.Fatal("Secret mount prevents safe rotation")
		}
	}
	rules, _, _ := unstructured.NestedSlice(resources["ClusterRole"].Object, "rules")
	want := []any{map[string]any{"apiGroups": []any{"authentication.k8s.io"}, "resources": []any{"tokenreviews"}, "verbs": []any{"create"}}, map[string]any{"apiGroups": []any{""}, "resources": []any{"namespaces", "serviceaccounts"}, "verbs": []any{"get"}}}
	if !reflect.DeepEqual(rules, want) {
		t.Fatalf("API privileges changed: %v", rules)
	}
	ports, _, _ := unstructured.NestedSlice(resources["Service"].Object, "spec", "ports")
	if len(ports) != 3 {
		t.Fatal("HTTP/gRPC/metrics service ports missing")
	}
	for _, value := range ports[:2] {
		if value.(map[string]any)["targetPort"] != "otlp" {
			t.Fatal("transports do not reach the protocol-aware listener")
		}
	}
	if resources["ServiceMonitor"] == nil || resources["PodDisruptionBudget"] == nil {
		t.Fatal("monitoring/disruption budget omitted")
	}
}

func TestOTLPChartRejectsMissingUpstreamsAndInvalidLimits(t *testing.T) {
	for _, flags := range [][]string{nil, {"--values", "../../charts/otlp-proxy/ci/test-values.yaml", "--set", "proxy.maxConcurrentRequests=0"}, {"--values", "../../charts/otlp-proxy/ci/test-values.yaml", "--set", "proxy.audience="}} {
		args := append([]string{"template", "otlp", "../../charts/otlp-proxy"}, flags...)
		if output, err := exec.Command("helm", args...).CombinedOutput(); err == nil {
			t.Fatalf("invalid configuration rendered: %v\n%s", flags, output)
		}
	}
	resources := renderOTLP(t, "--set", "rbac.create=false,serviceAccount.create=false,serviceAccount.name=external,monitoring.enabled=false")
	for _, kind := range []string{"ClusterRole", "ClusterRoleBinding", "ServiceAccount", "ServiceMonitor"} {
		if resources[kind] != nil {
			t.Fatalf("unexpected %s", kind)
		}
	}
}
