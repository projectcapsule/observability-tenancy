// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package ruledistributor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
	"sigs.k8s.io/yaml"
)

const SharedNamespace = "rules-source"

func testPolicy(t *testing.T, selector string) RoutingPolicy {
	t.Helper()
	p, err := NewRoutingPolicy(RoutingOptions{NamespaceSelector: selector, StandaloneOrganizations: []string{"platform"}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func buildTest(t *testing.T, namespaces, rules []*unstructured.Unstructured) (Plan, map[string]error) {
	t.Helper()
	return Build(namespaces, rules, testPolicy(t, ""))
}

func ns(name, tenant string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": name, "labels": map[string]any{}}}}
	if tenant != "" {
		u.SetAnnotations(map[string]string{OrgAnnotation: tenant})
	}
	return u
}
func rule(namespace, name, scope string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "monitoring.coreos.com/v1", "kind": "PrometheusRule", "spec": map[string]any{"groups": []any{map[string]any{"name": "application", "rules": []any{map[string]any{"alert": "TargetDown", "expr": "up == 0", "labels": map[string]any{"mimir_org": "forged", "severity": "warning"}}}}}}}}
	u.SetNamespace(namespace)
	u.SetName(name)
	u.SetLabels(map[string]string{ScopeLabel: scope, "unused.example.test/org": "forged"})
	return u
}

func TestRoutingUsesConfiguredNamespaceDefaultsAndExplicitTargets(t *testing.T) {
	namespaces := []*unstructured.Unstructured{ns("a-apps", "team-a"), ns("b-apps", "team-b"), ns(SharedNamespace, "")}
	a := rule("a-apps", "local", "")
	before, _ := json.Marshal(a)
	override := targetedRule("a-apps", "explicit", "team-b")
	plan, invalid := buildTest(t, namespaces, []*unstructured.Unstructured{a, override, rule(SharedNamespace, "shared", "shared"), rule("b-apps", "opt-out", "disabled"), rule("unobserved", "ignored", "")})
	if len(invalid) != 0 || len(plan) != 3 || len(plan["team-a"]) != 2 || len(plan["team-b"]) != 2 || len(plan["platform"]) != 1 {
		t.Fatalf("unexpected generic routing: %v %v", plan, invalid)
	}
	for org, namespaces := range plan {
		for _, groups := range namespaces {
			var value map[string]any
			_ = json.Unmarshal(groups[0], &value)
			labels := value["rules"].([]any)[0].(map[string]any)["labels"].(map[string]any)
			if labels["mimir_org"] != org {
				t.Fatal("unconfigured label selected or forged an organization")
			}
		}
	}
	after, _ := json.Marshal(a)
	if string(before) != string(after) {
		t.Fatal("informer object mutated")
	}
}

func TestInvalidTenantInputDoesNotBlockOtherTenants(t *testing.T) {
	bad := rule("a", "bad", "")
	bad.Object["spec"] = map[string]any{"groups": []any{map[string]any{"name": "bad", "rules": []any{}}}}
	plan, invalid := buildTest(t, []*unstructured.Unstructured{ns("a", "one"), ns("b", "two")}, []*unstructured.Unstructured{bad, rule("b", "good", "")})
	if invalid["one"] == nil || invalid["two"] != nil || len(plan["two"]) != 1 {
		t.Fatalf("invalid input escaped its tenant: %v", invalid)
	}
	for _, value := range []string{"a|b", "a,b", "a:b", "../a", "", "*"} {
		if ValidTenant(value) {
			t.Fatalf("accepted injected tenant %q", value)
		}
	}
}

type fakeRuler struct {
	mu              sync.Mutex
	data            map[string]map[string][]json.RawMessage
	writes, deletes int
	reject          bool
	apiPath         string
	yamlResponse    bool
}

func (m *fakeRuler) serve(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tenant := r.Header.Get("X-Scope-OrgID")
	if !ValidTenant(tenant) {
		http.Error(w, "tenant missing", 400)
		return
	}
	if m.data[tenant] == nil {
		m.data[tenant] = map[string][]json.RawMessage{}
	}
	apiPath := m.apiPath
	if apiPath == "" {
		apiPath = DefaultRulerAPIPath
	}
	if r.URL.EscapedPath() != apiPath && !strings.HasPrefix(r.URL.EscapedPath(), apiPath+"/") {
		http.NotFound(w, r)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.EscapedPath(), apiPath), "/")
	for i := range parts {
		var err error
		parts[i], err = url.PathUnescape(parts[i])
		if err != nil {
			http.Error(w, "invalid path", http.StatusBadRequest)
			return
		}
	}
	switch r.Method {
	case http.MethodGet:
		raw, _ := json.Marshal(m.data[tenant])
		if m.yamlResponse {
			raw, _ = yaml.JSONToYAML(raw)
			w.Header().Set("Content-Type", "application/yaml")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		_, _ = w.Write(raw)
	case http.MethodPost:
		m.writes++
		if m.reject {
			http.Error(w, "rejected", 503)
			return
		}
		var value map[string]any
		raw, _ := io.ReadAll(r.Body)
		converted, err := yaml.YAMLToJSON(raw)
		if err != nil {
			http.Error(w, "yaml", 400)
			return
		}
		_ = json.Unmarshal(converted, &value)
		for _, entry := range value["rules"].([]any) {
			entry.(map[string]any)["for"] = "0s"
		}
		body, _ := json.Marshal(value)
		name, _ := groupName(body)
		var kept []json.RawMessage
		for _, old := range m.data[tenant][parts[1]] {
			other, _ := groupName(old)
			if other != name {
				kept = append(kept, old)
			}
		}
		m.data[tenant][parts[1]] = append(kept, body)
		w.WriteHeader(202)
	case http.MethodDelete:
		m.deletes++
		var kept []json.RawMessage
		for _, old := range m.data[tenant][parts[1]] {
			name, _ := groupName(old)
			if name != parts[2] {
				kept = append(kept, old)
			}
		}
		m.data[tenant][parts[1]] = kept
		w.WriteHeader(202)
	default:
		w.WriteHeader(405)
	}
}

func TestReconcilePreservesUserRulesAndHandlesDefaultsDriftAndFailure(t *testing.T) {
	for _, apiPath := range []string{DefaultRulerAPIPath, "/prometheus/config/v1/rules", "/custom/rules"} {
		t.Run(apiPath, func(t *testing.T) {
			testReconcilePreservesUserRulesAndHandlesDefaultsDriftAndFailure(t, apiPath)
		})
	}
}

func testReconcilePreservesUserRulesAndHandlesDefaultsDriftAndFailure(t *testing.T, apiPath string) {
	group := json.RawMessage(`{"name":"application","rules":[{"alert":"TargetDown","expr":"up == 0","labels":{"mimir_org":"team-a","rule_scope":"workload"}}]}`)
	space := ManagedNamespace("rules")
	unmanaged := json.RawMessage(`{"name":"application","rules":[{"alert":"CustomDown","expr":"up == 0"}]}`)
	m := &fakeRuler{apiPath: apiPath, yamlResponse: true, data: map[string]map[string][]json.RawMessage{"team-a": {"custom": {unmanaged}, space: {json.RawMessage(`{"name":"obsolete","rules":[{"expr":"vector(1)","record":"old","labels":{"mimir_org":"team-a","rule_scope":"workload"}}]}`)}}}}
	server := httptest.NewServer(http.HandlerFunc(m.serve))
	defer server.Close()
	client, _ := NewClient(server.URL, apiPath)
	desired := map[string][]json.RawMessage{space: {group}}
	if err := client.Reconcile(context.Background(), "team-a", desired); err != nil {
		t.Fatal(err)
	}
	if m.writes != 1 || m.deletes != 1 || len(m.data["team-a"]["custom"]) != 1 {
		t.Fatal("custom rules changed or stale managed group retained")
	}
	if err := client.Reconcile(context.Background(), "team-a", desired); err != nil {
		t.Fatal(err)
	}
	if m.writes != 1 {
		t.Fatal("server defaults caused perpetual writes")
	}
	m.data["team-a"][space] = []json.RawMessage{json.RawMessage(`{"name":"application","rules":[{"alert":"Changed","expr":"vector(0)","labels":{"mimir_org":"team-a","rule_scope":"workload"}}]}`)}
	if err := client.Reconcile(context.Background(), "team-a", desired); err != nil {
		t.Fatal(err)
	}
	if m.writes != 2 {
		t.Fatal("managed drift not corrected")
	}
	m.data["team-a"][space] = append(m.data["team-a"][space], json.RawMessage(`{"name":"obsolete-again","rules":[{"expr":"vector(1)","record":"old","labels":{"mimir_org":"team-a","rule_scope":"workload"}}]}`))
	m.reject = true
	changed := map[string][]json.RawMessage{space: {json.RawMessage(`{"name":"application","rules":[{"expr":"vector(2)","record":"new","labels":{"mimir_org":"team-a","rule_scope":"workload"}}]}`)}}
	if err := client.Reconcile(context.Background(), "team-a", changed); err == nil {
		t.Fatal("write failure ignored")
	}
	if m.deletes != 1 {
		t.Fatal("deletion occurred after a failed load")
	}
	if err := client.Reconcile(context.Background(), "team-a", map[string][]json.RawMessage{"custom": {group}}); err == nil {
		t.Fatal("accepted user namespace ownership")
	}
}

func TestOneSharedInformerSetForManyTenants(t *testing.T) {
	var objects []runtime.Object
	for i := range 30 {
		objects = append(objects, ns(fmt.Sprintf("ns-%d", i), fmt.Sprintf("tenant-%d", i)))
	}
	objects = append(objects, rule(SharedNamespace, "common", "shared"))
	objects = append(objects, ns(SharedNamespace, ""))
	objects = append(objects, targetedRule(SharedNamespace, "platform", "platform"))
	kube := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{{Version: "v1", Resource: "namespaces"}: "NamespaceList", {Group: "monitoring.coreos.com", Version: "v1", Resource: "prometheusrules"}: "PrometheusRuleList"}, objects...)
	m := &fakeRuler{data: map[string]map[string][]json.RawMessage{}}
	server := httptest.NewServer(http.HandlerFunc(m.serve))
	defer server.Close()
	client, _ := NewClient(server.URL, DefaultRulerAPIPath)
	controller := NewController(kube, client, 4, testPolicy(t, ""))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); controller.Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		m.mu.Lock()
		count := m.writes
		m.mu.Unlock()
		if count == 32 {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("not all tenants synchronized: %d", count)
		}
		time.Sleep(10 * time.Millisecond)
	}
	watchCount := 0
	for _, action := range kube.Actions() {
		if action.GetVerb() == "watch" {
			watchCount++
		}
	}
	if watchCount != 2 {
		t.Fatalf("%d Kubernetes watches for 30 tenants; expected 2", watchCount)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("worker shutdown blocked")
	}
}
