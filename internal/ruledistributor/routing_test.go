// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package ruledistributor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func targetedRule(namespace, name, targets string) *unstructured.Unstructured {
	r := rule(namespace, name, "targeted")
	r.SetAnnotations(map[string]string{OrgAnnotation: targets})
	return r
}

func TestTargetedRulesSelectMultipleRegisteredOrganizations(t *testing.T) {
	r := targetedRule(SharedNamespace, "selected", "team-a, platform,team-c,team-a")
	before, _ := json.Marshal(r)
	plan, invalid := buildTest(t, []*unstructured.Unstructured{ns("a", "team-a"), ns("b", "team-b"), ns("c", "team-c"), ns(SharedNamespace, "")}, []*unstructured.Unstructured{r})
	if len(invalid) != 0 || len(plan) != 4 || len(plan["team-b"]) != 0 {
		t.Fatalf("unexpected targeting: %v %v", plan, invalid)
	}
	space := ManagedNamespace("selected")
	for _, org := range []string{"team-a", "team-c", "platform"} {
		if len(plan[org]) != 1 || len(plan[org][space]) != 1 {
			t.Fatalf("missing or duplicate group for %s", org)
		}
		var group map[string]any
		_ = json.Unmarshal(plan[org][space][0], &group)
		item := group["rules"].([]any)[0].(map[string]any)
		labels := item["labels"].(map[string]any)
		if item["expr"] != "up == 0" || labels["mimir_org"] != org || labels["rule_scope"] != "targeted" {
			t.Fatalf("unexpected conversion: %v", item)
		}
	}
	after, _ := json.Marshal(r)
	if string(before) != string(after) {
		t.Fatal("informer resource mutated")
	}
}

func TestNamespaceSelectorFiltersSourcesNotDestinationRegistry(t *testing.T) {
	for _, tc := range []struct {
		name         string
		selector     string
		sourceLabels map[string]string
		sourceOrg    string
		wantRule     bool
	}{
		{name: "all namespaces by default", wantRule: true},
		{name: "unselected source", selector: "routing=enabled"},
		{name: "selected arbitrary namespace", selector: "routing in (enabled,platform),!exclude", sourceLabels: map[string]string{"routing": "platform"}, wantRule: true},
		{name: "negative selector", selector: "routing=enabled,!exclude", sourceLabels: map[string]string{"routing": "enabled", "exclude": "yes"}},
		{name: "no tenant-specific authorization in generic controller", sourceOrg: "team-a", wantRule: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := ns("arbitrary-source", tc.sourceOrg)
			labels := source.GetLabels()
			for k, v := range tc.sourceLabels {
				labels[k] = v
			}
			source.SetLabels(labels)
			namespaces := []*unstructured.Unstructured{ns("a", "team-a"), ns("b", "team-b"), source}
			plan, invalid := Build(namespaces, []*unstructured.Unstructured{targetedRule("arbitrary-source", "selected", "platform,team-b")}, testPolicy(t, tc.selector))
			if len(invalid) != 0 || (len(plan["platform"]) == 1) != tc.wantRule || (len(plan["team-b"]) == 1) != tc.wantRule {
				t.Fatalf("unexpected selector behavior: %v %v", plan, invalid)
			}
		})
	}
	// A rule from a namespace absent from the synchronized namespace cache is ignored.
	plan, invalid := buildTest(t, []*unstructured.Unstructured{ns("a", "team-a")}, []*unstructured.Unstructured{targetedRule("missing", "rule", "platform")})
	if len(invalid) != 0 || len(plan["platform"]) != 0 {
		t.Fatal("unobserved namespace was considered")
	}
}

func TestExplicitMetadataOverridesBroadcastAndStaticDiscoveryWorks(t *testing.T) {
	policy, err := NewRoutingPolicy(RoutingOptions{StandaloneOrganizations: []string{"first", "second"}})
	if err != nil {
		t.Fatal(err)
	}
	r := targetedRule("source", "selected", "first,second")
	plan, invalid := Build([]*unstructured.Unstructured{ns("source", "")}, []*unstructured.Unstructured{r}, policy)
	if len(invalid) != 0 || len(plan) != 2 || len(plan["first"]) != 1 || len(plan["second"]) != 1 {
		t.Fatalf("static discovery failed: %v %v", plan, invalid)
	}
	// Admission-managed explicit targets take precedence over a shared scope.
	r = rule("a", "pinned", "shared")
	r.SetAnnotations(map[string]string{OrgAnnotation: "team-a"})
	plan, invalid = buildTest(t, []*unstructured.Unstructured{ns("a", "team-a"), ns("b", "team-b")}, []*unstructured.Unstructured{r})
	if len(invalid) != 0 || len(plan["team-a"]) != 1 || len(plan["team-b"]) != 0 || len(plan["platform"]) != 0 {
		t.Fatalf("explicit metadata did not constrain the broadcast: %v %v", plan, invalid)
	}
}

func TestMalformedTargetsRetainLastAppliedConfiguration(t *testing.T) {
	for _, targets := range []string{"", "team-a,", ",team-a", "*", "team-a|team-b", "unknown", "team-a,unknown", "team-a\nteam-b"} {
		t.Run(targets, func(t *testing.T) {
			plan, invalid := buildTest(t, []*unstructured.Unstructured{ns("a", "team-a"), ns("b", "team-b"), ns(SharedNamespace, "")}, []*unstructured.Unstructured{targetedRule(SharedNamespace, "selected", targets)})
			if len(plan) != 3 || len(invalid) != 3 {
				t.Fatalf("invalid targets could discard prior copies: %v %v", plan, invalid)
			}
		})
	}
}

func TestRoutingOptionsRejectInvalidSelectorsAndOrganizationIDs(t *testing.T) {
	for _, selector := range []string{"*", "routing in (", "routing=a,,b"} {
		if _, err := NewRoutingPolicy(RoutingOptions{NamespaceSelector: selector}); err == nil {
			t.Fatalf("invalid selector accepted: %q", selector)
		}
	}
	for _, org := range []string{"*", "a|b", ""} {
		if _, err := NewRoutingPolicy(RoutingOptions{StandaloneOrganizations: []string{org}}); err == nil {
			t.Fatalf("invalid organization accepted: %q", org)
		}
	}
	if _, err := NewRoutingPolicy(RoutingOptions{}); err != nil {
		t.Fatal("empty options must discover namespaces using the org annotation")
	}
}

func TestNamespaceTargetsSupportInheritanceAndPerRuleOverrides(t *testing.T) {
	namespaces := []*unstructured.Unstructured{ns("applications", "team-b,team-a,team-a"), ns("other", "team-c")}
	inherited := rule("applications", "inherited", "")
	override := targetedRule("applications", "override", "team-c")
	plan, invalid := buildTest(t, namespaces, []*unstructured.Unstructured{inherited, override})
	if len(invalid) != 0 || len(plan["team-a"]) != 1 || len(plan["team-b"]) != 1 || len(plan["team-c"]) != 1 || len(plan["platform"]) != 0 {
		t.Fatalf("namespace defaults or rule override were incorrect: %v %v", plan, invalid)
	}
	if _, ok := plan["team-a"][ManagedNamespace("inherited")]; !ok {
		t.Fatal("inherited rule did not use stable workload ownership")
	}
	if _, ok := plan["team-c"][ManagedNamespace("override")]; !ok {
		t.Fatal("explicit rule override did not use stable targeted ownership")
	}
}

func TestMalformedNamespaceTargetsRetainLastAppliedConfiguration(t *testing.T) {
	for _, value := range []string{"", "*", "team-a,", "a|b"} {
		t.Run(value, func(t *testing.T) {
			bad := ns("bad", "")
			bad.SetAnnotations(map[string]string{OrgAnnotation: value})
			plan, invalid := buildTest(t, []*unstructured.Unstructured{ns("good", "team-a"), bad}, []*unstructured.Unstructured{rule("good", "valid", "")})
			if len(plan) != 2 || len(invalid) != 2 {
				t.Fatalf("malformed namespace routing did not retain current destinations: %v %v", plan, invalid)
			}
		})
	}
}

func TestRetargetingAndNamespaceDeselectionPreserveUserGroups(t *testing.T) {
	custom := json.RawMessage(`{"name":"custom","rules":[{"record":"user_series","expr":"vector(1)"}]}`)
	m := &fakeRuler{data: map[string]map[string][]json.RawMessage{"team-a": {"applications": {custom}}, "platform": {"legacy-operators": {custom}, "applications": {custom}}}}
	server := httptest.NewServer(http.HandlerFunc(m.serve))
	defer server.Close()
	client, err := NewClient(server.URL, DefaultRulerAPIPath)
	if err != nil {
		t.Fatal(err)
	}
	source := ns(SharedNamespace, "")
	source.SetLabels(map[string]string{"routing": "enabled"})
	namespaces := []*unstructured.Unstructured{ns("a", "team-a"), ns("b", "team-b"), source}
	r := targetedRule(SharedNamespace, "selected", "team-a,platform")
	policy := testPolicy(t, "routing=enabled")
	apply := func() {
		t.Helper()
		plan, invalid := Build(namespaces, []*unstructured.Unstructured{r}, policy)
		for org, groups := range plan {
			if invalid[org] == nil {
				if err := client.Reconcile(context.Background(), org, groups); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	apply()
	r.SetAnnotations(map[string]string{OrgAnnotation: "team-b"})
	apply()
	space := ManagedNamespace("selected")
	m.mu.Lock()
	if len(m.data["team-a"][space]) != 0 || len(m.data["platform"][space]) != 0 || len(m.data["team-b"][space]) != 1 {
		m.mu.Unlock()
		t.Fatal("old recipients not withdrawn")
	}
	writes, deletes := m.writes, m.deletes
	m.mu.Unlock()
	r.SetAnnotations(map[string]string{OrgAnnotation: "unknown"})
	apply()
	m.mu.Lock()
	if m.writes != writes || m.deletes != deletes || len(m.data["team-b"][space]) != 1 {
		m.mu.Unlock()
		t.Fatal("invalid input discarded last-applied copy")
	}
	m.mu.Unlock()
	r.SetAnnotations(map[string]string{OrgAnnotation: "team-b"})
	source.SetLabels(map[string]string{})
	apply()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.data["team-b"][space]) != 0 {
		t.Fatal("deselected source was retained")
	}
	if len(m.data["team-a"]["applications"]) != 1 || len(m.data["platform"]["applications"]) != 1 || len(m.data["platform"]["legacy-operators"]) != 1 {
		t.Fatal("unmanaged groups were modified")
	}
}
