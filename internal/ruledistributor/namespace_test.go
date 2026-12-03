// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package ruledistributor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestFlatNamespacesPreserveFullObjectNames(t *testing.T) {
	for _, name := range []string{
		"kube-prometheus-stack-kubernetes-apps",
		strings.Repeat("rule.", 50) + "end",
	} {
		if got := ManagedNamespace(name); got != name || !IsManagedNamespace(got) || strings.Contains(got, "/") {
			t.Fatalf("object name changed or was rejected: %q", got)
		}
	}
	prefix := strings.Repeat("long-rule-", 15)
	if ManagedNamespace(prefix+"first") == ManagedNamespace(prefix+"second") {
		t.Fatal("long sources were truncated into the same namespace")
	}
}

func TestDestinationNamespacesAreLimitedToSourcesAndLegacyCopies(t *testing.T) {
	for _, name := range []string{
		"workload.rules", "apps/workload.rules",
		"git-workload-apps-rules-0123456789abcdef",
		"git-shared-platform-common-fedcba9876543210",
	} {
		if !IsManagedNamespace(name) {
			t.Errorf("managed source or migration copy rejected: %q", name)
		}
	}
	for _, name := range []string{
		"infrastructure-operators/apps/rules",
		"/rules", "apps/", "apps/rules/extra", "apps/../rules",
		"apps/rules%2Fextra", "apps/rules\\extra", "apps/rules\n",
		"app_s/rules", "apps/Uppercase", "apps/.",
	} {
		if IsManagedNamespace(name) {
			t.Errorf("unmanaged or unsafe namespace adopted: %q", name)
		}
	}
}

func TestRoutingScopeChangesKeepTheSourceNamespaceAndRuleNames(t *testing.T) {
	for _, scope := range []string{"workload", "shared", "targeted"} {
		t.Run(scope, func(t *testing.T) {
			r := rule("apps", "health", scope)
			if scope == "targeted" {
				r.SetAnnotations(map[string]string{OrgAnnotation: "team-a"})
			}
			plan, invalid := buildTest(t, []*unstructured.Unstructured{ns("apps", "team-a")}, []*unstructured.Unstructured{r})
			if len(invalid) != 0 || len(plan["team-a"]) != 1 || len(plan["team-a"]["health"]) != 1 {
				t.Fatalf("scope changed the source namespace: %v %v", plan, invalid)
			}
			var group struct {
				Name  string `json:"name"`
				Rules []struct {
					Alert  string            `json:"alert"`
					Expr   string            `json:"expr"`
					Labels map[string]string `json:"labels"`
				} `json:"rules"`
			}
			if err := json.Unmarshal(plan["team-a"]["health"][0], &group); err != nil {
				t.Fatal(err)
			}
			if group.Name != "application" || group.Rules[0].Alert != "TargetDown" || group.Rules[0].Expr != "up == 0" || group.Rules[0].Labels["rule_scope"] != scope || len(group.Rules[0].Labels) != 3 {
				t.Fatalf("rule identity or routing label changed: %+v", group)
			}
		})
	}
}

func TestReconcileMigratesHashedCopiesOnlyAfterSuccessfulLoads(t *testing.T) {
	group := json.RawMessage(`{"name":"application","rules":[{"alert":"TargetDown","expr":"up == 0"}]}`)
	legacyWorkload := "git-workload-apps-rules-0123456789abcdef"
	legacyShared := "git-shared-platform-common-fedcba9876543210"
	oldGroups := map[string][]json.RawMessage{legacyWorkload: {group}, legacyShared: {group}, "applications": {group}, "git-ad-hoc": {group}}
	m := &fakeRuler{reject: true, data: map[string]map[string][]json.RawMessage{
		"team-a": oldGroups,
		"team-b": {legacyWorkload: {group}},
	}}
	var eventsMu sync.Mutex
	var operations []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost || r.Method == http.MethodDelete {
			eventsMu.Lock()
			operations = append(operations, r.Method)
			eventsMu.Unlock()
		}
		m.serve(w, r)
	}))
	defer server.Close()
	client, err := NewClient(server.URL, DefaultRulerAPIPath)
	if err != nil {
		t.Fatal(err)
	}
	desired := map[string][]json.RawMessage{
		"rules":  {json.RawMessage(`{"name":"application","rules":[{"alert":"TargetDown","expr":"up == 0","labels":{"mimir_org":"team-a","rule_scope":"workload"}}]}`)},
		"common": {json.RawMessage(`{"name":"application","rules":[{"alert":"TargetDown","expr":"up == 0","labels":{"mimir_org":"team-a","rule_scope":"shared"}}]}`)},
	}
	if err := client.Reconcile(context.Background(), "team-a", desired); err == nil {
		t.Fatal("replacement load failure was ignored")
	}
	m.mu.Lock()
	if m.deletes != 0 || len(m.data["team-a"][legacyWorkload]) != 1 || len(m.data["team-a"][legacyShared]) != 1 {
		m.mu.Unlock()
		t.Fatal("legacy rules removed before replacement load succeeded")
	}
	m.reject = false
	m.mu.Unlock()
	eventsMu.Lock()
	operations = nil
	eventsMu.Unlock()
	if err := client.Reconcile(context.Background(), "team-a", desired); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	if m.deletes != 2 || len(m.data["team-a"][legacyWorkload]) != 0 || len(m.data["team-a"][legacyShared]) != 0 || len(m.data["team-a"]["rules"]) != 1 || len(m.data["team-a"]["common"]) != 1 {
		m.mu.Unlock()
		t.Fatal("migration left duplicate or missing groups")
	}
	if len(m.data["team-a"]["applications"]) != 1 || len(m.data["team-a"]["git-ad-hoc"]) != 1 || len(m.data["team-b"][legacyWorkload]) != 1 {
		m.mu.Unlock()
		t.Fatal("migration changed unmanaged sources or another tenant")
	}
	writes, deletes := m.writes, m.deletes
	m.mu.Unlock()
	eventsMu.Lock()
	if strings.Join(operations, ",") != "POST,POST,DELETE,DELETE" {
		t.Fatalf("legacy groups removed before all replacements loaded: %v", operations)
	}
	eventsMu.Unlock()
	if err := client.Reconcile(context.Background(), "team-a", desired); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.writes != writes || m.deletes != deletes {
		t.Fatal("completed migration caused repeated writes or deletions")
	}
}

func TestSourceNamedNamespacesDoNotAdoptUserGroups(t *testing.T) {
	owned := json.RawMessage(`{"name":"managed","rules":[{"alert":"TargetDown","expr":"up == 0","labels":{"mimir_org":"team-a","rule_scope":"workload"}}]}`)
	userGroup := json.RawMessage(`{"name":"custom","rules":[{"record":"custom_series","expr":"vector(1)"}]}`)
	otherOrg := json.RawMessage(`{"name":"other-org","rules":[{"record":"other_series","expr":"vector(1)","labels":{"mimir_org":"team-b","rule_scope":"shared"}}]}`)
	m := &fakeRuler{data: map[string]map[string][]json.RawMessage{"team-a": {"apps/rules": {userGroup, otherOrg}}}}
	server := httptest.NewServer(http.HandlerFunc(m.serve))
	defer server.Close()
	client, err := NewClient(server.URL, DefaultRulerAPIPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Reconcile(context.Background(), "team-a", map[string][]json.RawMessage{"apps/rules": {owned}}); err != nil {
		t.Fatal(err)
	}
	if err := client.Reconcile(context.Background(), "team-a", nil); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	if m.writes != 1 || m.deletes != 1 || len(m.data["team-a"]["apps/rules"]) != 2 {
		m.mu.Unlock()
		t.Fatal("cleanup adopted unmarked or wrong-org user groups")
	}
	writes, deletes := m.writes, m.deletes
	m.mu.Unlock()
	// Even a second non-conflicting source must not be written before a name
	// collision with an unmarked group is discovered.
	collision := json.RawMessage(`{"name":"custom","rules":[{"alert":"Replacement","expr":"vector(0)","labels":{"mimir_org":"team-a","rule_scope":"workload"}}]}`)
	if err := client.Reconcile(context.Background(), "team-a", map[string][]json.RawMessage{"apps/rules": {collision}, "other/rules": {owned}}); err == nil {
		t.Fatal("unmarked group name collision was adopted")
	}
	if err := client.Reconcile(context.Background(), "team-a", map[string][]json.RawMessage{"apps/rules": {userGroup}}); err == nil {
		t.Fatal("unmarked desired group was accepted")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.writes != writes || m.deletes != deletes {
		t.Fatal("ownership rejection modified backend configuration")
	}
}

func TestFlatSourceNameCollisionsAreRejectedOnlyInAffectedOrgs(t *testing.T) {
	namespaces := []*unstructured.Unstructured{ns("apps", "team-a"), ns("other", "team-a"), ns("separate", "team-b"), ns("shared", "")}
	plan, invalid := buildTest(t, namespaces, []*unstructured.Unstructured{rule("apps", "health", ""), rule("other", "health", ""), rule("separate", "health", "")})
	if invalid["team-a"] == nil || !strings.Contains(invalid["team-a"].Error(), "apps/health") || !strings.Contains(invalid["team-a"].Error(), "other/health") {
		t.Fatalf("same-org collision was not explained: %v", invalid)
	}
	if invalid["team-b"] != nil || len(plan["team-b"]["health"]) != 1 {
		t.Fatal("same object name in a different org was rejected")
	}
	_, invalid = buildTest(t, namespaces, []*unstructured.Unstructured{rule("shared", "health", "shared"), rule("apps", "health", "")})
	if invalid["team-a"] == nil || invalid["team-b"] != nil || invalid["platform"] != nil {
		t.Fatalf("shared/workload collision escaped its destination: %v", invalid)
	}
	_, invalid = buildTest(t, namespaces, []*unstructured.Unstructured{rule("apps", "health", ""), rule("other", "health", "disabled")})
	if len(invalid) != 0 {
		t.Fatalf("disabled source caused a collision: %v", invalid)
	}
}

func TestReconcileMigratesQualifiedSourcesAndPreservesForeignGroups(t *testing.T) {
	owned := json.RawMessage(`{"name":"application","rules":[{"alert":"TargetDown","expr":"up == 0","labels":{"mimir_org":"team-a","rule_scope":"workload"}}]}`)
	unowned := json.RawMessage(`{"name":"custom","rules":[{"record":"custom_series","expr":"vector(1)"}]}`)
	m := &fakeRuler{reject: true, data: map[string]map[string][]json.RawMessage{"team-a": {"apps/health": {owned}, "apps/manual": {unowned}, "applications": {unowned}}}}
	server := httptest.NewServer(http.HandlerFunc(m.serve))
	defer server.Close()
	client, err := NewClient(server.URL, DefaultRulerAPIPath)
	if err != nil {
		t.Fatal(err)
	}
	desired := map[string][]json.RawMessage{"health": {owned}}
	if err := client.Reconcile(context.Background(), "team-a", desired); err == nil {
		t.Fatal("replacement load failure was ignored")
	}
	m.mu.Lock()
	if m.deletes != 0 || len(m.data["team-a"]["apps/health"]) != 1 {
		m.mu.Unlock()
		t.Fatal("qualified source removed before its flat replacement loaded")
	}
	m.reject = false
	m.mu.Unlock()
	if err := client.Reconcile(context.Background(), "team-a", desired); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.writes != 2 || m.deletes != 1 || len(m.data["team-a"]["health"]) != 1 || len(m.data["team-a"]["apps/health"]) != 0 || len(m.data["team-a"]["apps/manual"]) != 1 || len(m.data["team-a"]["applications"]) != 1 {
		t.Fatal("flat migration changed foreign groups or left an owned duplicate")
	}
}

func TestFlatNamespacesCannotClaimAnExistingUserNamespace(t *testing.T) {
	owned := json.RawMessage(`{"name":"application","rules":[{"alert":"TargetDown","expr":"up == 0","labels":{"mimir_org":"team-a","rule_scope":"workload"}}]}`)
	unowned := json.RawMessage(`{"name":"different-name","rules":[{"record":"custom_series","expr":"vector(1)"}]}`)
	m := &fakeRuler{data: map[string]map[string][]json.RawMessage{"team-a": {"health": {unowned}, "apps/health": {owned}}}}
	server := httptest.NewServer(http.HandlerFunc(m.serve))
	defer server.Close()
	client, err := NewClient(server.URL, DefaultRulerAPIPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Reconcile(context.Background(), "team-a", map[string][]json.RawMessage{"health": {owned}, "other": {owned}}); err == nil {
		t.Fatal("an existing user namespace was claimed despite its different group name")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.writes != 0 || m.deletes != 0 || len(m.data["team-a"]["health"]) != 1 || len(m.data["team-a"]["apps/health"]) != 1 {
		t.Fatal("namespace collision changed a group or removed its previous source")
	}
}
