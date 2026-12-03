// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package authorization

import (
	"net/http/httptest"
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	toolscache "k8s.io/client-go/tools/cache"

	gateway "github.com/peak-scale/observability-tenancy/internal/readproxy"
)

func TestControllerProjectionAndTombstoneRevocation(t *testing.T) {
	cfg := gateway.Config{AuthorizationGroup: "example.io", AuthorizationResource: "organizations", AuthorizationVerb: "query", TenantSeparator: "|"}
	store := gateway.NewStore(cfg)
	controller := &Controller{store: store}
	identity := gateway.Identity{Username: "alice"}
	controller.upsert(&corev1.Namespace{Name: "selected"})
	controller.upsert(&rbacv1.Role{Namespace: "selected", Name: "reader", Rules: []rbacv1.PolicyRule{{APIGroups: []string{"example.io"}, Resources: []string{"organizations"}, Verbs: []string{"query"}, ResourceNames: []string{"a"}}}})
	binding := &rbacv1.RoleBinding{Namespace: "selected", Name: "grant", RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "reader"}, Subjects: []rbacv1.Subject{{Kind: "User", APIGroup: rbacv1.GroupName, Name: "alice"}}}
	controller.upsert(binding)
	if !store.Allows(identity, []string{"a"}) {
		t.Fatal("selected binding did not grant access")
	}
	controller.remove("RoleBinding", toolscache.DeletedFinalStateUnknown{Key: "selected/grant", Obj: binding})
	if store.Allows(identity, []string{"a"}) {
		t.Fatal("deleted binding retained access")
	}
	controller.upsert(binding)
	controller.remove("Namespace", &corev1.Namespace{Name: "selected"})
	if store.Allows(identity, []string{"a"}) {
		t.Fatal("namespace selection loss retained access")
	}
	if ReadyCheck(store)(httptest.NewRequest("GET", "/readyz", nil)) == nil {
		t.Fatal("uninitialized store reported ready")
	}
}

func TestTerminatingRoleRevokesGrant(t *testing.T) {
	cfg := gateway.Config{AuthorizationGroup: "example.io", AuthorizationResource: "organizations", AuthorizationVerb: "query", TenantSeparator: "|"}
	store := gateway.NewStore(cfg)
	controller := &Controller{store: store}
	controller.upsert(&corev1.Namespace{Name: "ns"})
	role := &rbacv1.Role{Namespace: "ns", Name: "reader", Rules: []rbacv1.PolicyRule{{APIGroups: []string{"example.io"}, Resources: []string{"organizations"}, Verbs: []string{"query"}, ResourceNames: []string{"a"}}}}
	controller.upsert(role)
	controller.upsert(&rbacv1.RoleBinding{Namespace: "ns", Name: "grant", RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "reader"}, Subjects: []rbacv1.Subject{{Kind: "User", APIGroup: rbacv1.GroupName, Name: "alice"}}})
	identity := gateway.Identity{Username: "alice"}
	if !store.Allows(identity, []string{"a"}) {
		t.Fatal("initial grant missing")
	}
	now := metav1.Now()
	role.DeletionTimestamp = &now
	controller.upsert(role)
	if store.Allows(identity, []string{"a"}) {
		t.Fatal("terminating role retained grant")
	}
}
