// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package readproxy

import (
	"flag"
	"fmt"
	"sync"
	"testing"

	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/types"
)

func testConfig() Config {
	var c Config
	c.RegisterFlags(flag.NewFlagSet("test", flag.ContinueOnError))
	c.UpstreamURL = "http://example.invalid"
	c.IssuerURL = "https://issuer.example"
	c.Audience = "read-proxy"
	c.AllowedPaths = []string{"/query"}
	return c
}
func grantRole(c Config, orgs ...string) []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{{APIGroups: []string{c.AuthorizationGroup}, Resources: []string{c.AuthorizationResource}, Verbs: []string{c.AuthorizationVerb}, ResourceNames: orgs}}
}
func grantBinding(namespace, name, kind, role string, subjects ...rbacv1.Subject) *rbacv1.RoleBinding {
	return &rbacv1.RoleBinding{Namespace: namespace, Name: name, RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: kind, Name: role}, Subjects: subjects}
}
func userSubject(name string) rbacv1.Subject {
	return rbacv1.Subject{Kind: rbacv1.UserKind, APIGroup: rbacv1.GroupName, Name: name}
}
func groupSubject(name string) rbacv1.Subject {
	return rbacv1.Subject{Kind: rbacv1.GroupKind, APIGroup: rbacv1.GroupName, Name: name}
}
func requireAllows(t testing.TB, s *Store, identity Identity, orgs []string, want bool) {
	t.Helper()
	if got := s.Allows(identity, orgs); got != want {
		t.Fatalf("Allows(%v,%v)=%v, want %v", identity, orgs, got, want)
	}
}

func TestStoreGrantCompositionAndRevocation(t *testing.T) {
	c := testConfig()
	s := NewStore(c)
	alice := Identity{Username: "alice", Groups: []string{"team-a"}}
	rb := grantBinding("ns-a", "direct", "Role", "reader", userSubject("alice"))
	s.SetBinding(rb)
	s.SetRole("Role", "ns-a", "reader", grantRole(c, "a"))
	requireAllows(t, s, alice, []string{"a"}, false)
	s.SetNamespace("ns-a", true)
	requireAllows(t, s, alice, []string{"a"}, true)
	groupBinding := grantBinding("ns-a", "group", "ClusterRole", "shared", groupSubject("team-a"))
	s.SetBinding(groupBinding)
	s.SetRole("ClusterRole", "", "shared", grantRole(c, "a", "b"))
	requireAllows(t, s, alice, []string{"a", "b"}, true)
	requireAllows(t, s, alice, []string{"a", "c"}, false)
	s.DeleteBinding(types.NamespacedName{Namespace: "ns-a", Name: "direct"})
	requireAllows(t, s, alice, []string{"a"}, true)
	s.SetRole("ClusterRole", "", "shared", grantRole(c, "b"))
	requireAllows(t, s, alice, []string{"a"}, false)
	s.SetNamespace("ns-a", false)
	requireAllows(t, s, alice, []string{"b"}, false)
	s.SetNamespace("ns-a", true)
	requireAllows(t, s, alice, []string{"b"}, true)
	s.DeleteRole("ClusterRole", "", "shared")
	requireAllows(t, s, alice, []string{"b"}, false)
	s.SetRole("ClusterRole", "", "shared", grantRole(c, "b"))
	requireAllows(t, s, alice, []string{"b"}, true)
	groupBinding.Subjects = []rbacv1.Subject{groupSubject("team-b")}
	s.SetBinding(groupBinding)
	requireAllows(t, s, alice, []string{"b"}, false)
	requireAllows(t, s, Identity{Groups: []string{"team-b"}}, []string{"b"}, true)
}

func TestStoreIsolationAndInputImmutability(t *testing.T) {
	c := testConfig()
	s := NewStore(c)
	for _, ns := range []string{"a", "b"} {
		s.SetNamespace(ns, true)
		s.SetRole("Role", ns, "reader", grantRole(c, ns))
		s.SetBinding(grantBinding(ns, "binding", "Role", "reader", userSubject(ns)))
	}
	requireAllows(t, s, Identity{Username: "a"}, []string{"b"}, false)
	requireAllows(t, s, Identity{Username: "b"}, []string{"a"}, false)
	role := grantRole(c, "original")
	rb := grantBinding("a", "copy", "Role", "copy", userSubject("original"))
	s.SetRole("Role", "a", "copy", role)
	s.SetBinding(rb)
	role[0].ResourceNames[0] = "mutated"
	rb.Subjects[0].Name = "mutated"
	requireAllows(t, s, Identity{Username: "original"}, []string{"original"}, true)
	requireAllows(t, s, Identity{Username: "mutated"}, []string{"mutated"}, false)
}

func TestStoreRejectsUnboundedAndUnrelatedRules(t *testing.T) {
	c := testConfig()
	for _, tc := range []struct {
		name    string
		rules   []rbacv1.PolicyRule
		allowed bool
	}{
		{"finite", grantRole(c, "a"), true},
		{"unbounded", grantRole(c), false},
		{"literal wildcard", grantRole(c, "*"), false},
		{"separator", grantRole(c, "a|b"), false},
		{"wrong group", []rbacv1.PolicyRule{{APIGroups: []string{"other"}, Resources: []string{c.AuthorizationResource}, Verbs: []string{"query"}, ResourceNames: []string{"a"}}}, false},
		{"wrong resource", []rbacv1.PolicyRule{{APIGroups: []string{c.AuthorizationGroup}, Resources: []string{"secrets"}, Verbs: []string{"query"}, ResourceNames: []string{"a"}}}, false},
		{"wrong verb", []rbacv1.PolicyRule{{APIGroups: []string{c.AuthorizationGroup}, Resources: []string{c.AuthorizationResource}, Verbs: []string{"get"}, ResourceNames: []string{"a"}}}, false},
		{"RBAC wildcard with finite name", []rbacv1.PolicyRule{{APIGroups: []string{"*"}, Resources: []string{"*"}, Verbs: []string{"*"}, ResourceNames: []string{"a"}}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewStore(c)
			s.SetNamespace("ns", true)
			s.SetRole("Role", "ns", "reader", tc.rules)
			s.SetBinding(grantBinding("ns", "binding", "Role", "reader", userSubject("alice")))
			requireAllows(t, s, Identity{Username: "alice"}, []string{"a"}, tc.allowed)
		})
	}
}

func TestStoreRoleRefChangesAndServiceAccountScope(t *testing.T) {
	c := testConfig()
	s := NewStore(c)
	s.SetNamespace("ns", true)
	s.SetRole("Role", "ns", "a", grantRole(c, "a"))
	s.SetRole("ClusterRole", "", "b", grantRole(c, "b"))
	rb := grantBinding("ns", "binding", "Role", "a", rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: "reader", Namespace: "tenant-a"})
	s.SetBinding(rb)
	identity := Identity{Username: "system:serviceaccount:tenant-a:reader"}
	requireAllows(t, s, identity, []string{"a"}, true)
	requireAllows(t, s, Identity{Username: "system:serviceaccount:tenant-b:reader"}, []string{"a"}, false)
	rb.RoleRef.Kind = "ClusterRole"
	rb.RoleRef.Name = "b"
	s.SetBinding(rb)
	requireAllows(t, s, identity, []string{"a"}, false)
	requireAllows(t, s, identity, []string{"b"}, true)
	rb.RoleRef.APIGroup = "untrusted"
	s.SetBinding(rb)
	requireAllows(t, s, identity, []string{"b"}, false)
}

func TestStoreConcurrentReadsAndChanges(t *testing.T) {
	c := testConfig()
	s := NewStore(c)
	s.SetNamespace("ns", true)
	s.SetBinding(grantBinding("ns", "binding", "Role", "reader", userSubject("alice")))
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 1000 {
				s.Allows(Identity{Username: "alice"}, []string{"a"})
			}
		})
	}
	for range 1000 {
		s.SetRole("Role", "ns", "reader", grantRole(c, "a"))
		s.DeleteRole("Role", "ns", "reader")
	}
	wg.Wait()
	requireAllows(t, s, Identity{Username: "alice"}, []string{"a"}, false)
}

func BenchmarkStoreAllows(b *testing.B) {
	for _, count := range []int{1, 1000, 10000} {
		b.Run(fmt.Sprintf("bindings=%d", count), func(b *testing.B) {
			c := testConfig()
			s := NewStore(c)
			s.SetNamespace("ns", true)
			s.SetRole("Role", "ns", "reader", grantRole(c, "a", "b"))
			for i := range count {
				s.SetBinding(grantBinding("ns", fmt.Sprint(i), "Role", "reader", userSubject(fmt.Sprint(i))))
			}
			for _, tc := range []struct {
				name string
				orgs []string
			}{{"allow", []string{"a", "b"}}, {"deny", []string{"a", "c"}}} {
				b.Run(tc.name, func(b *testing.B) {
					identity := Identity{Username: "0", Groups: []string{"unrelated"}}
					b.ReportAllocs()
					b.ResetTimer()
					for b.Loop() {
						s.Allows(identity, tc.orgs)
					}
				})
			}
			b.Run("concurrent", func(b *testing.B) {
				b.ReportAllocs()
				b.RunParallel(func(pb *testing.PB) {
					for pb.Next() {
						s.Allows(Identity{Username: "0"}, []string{"a"})
					}
				})
			})
		})
	}
}

func BenchmarkStorePolicyUpdates(b *testing.B) {
	for _, count := range []int{1, 100, 1000} {
		b.Run(fmt.Sprintf("affected_bindings=%d", count), func(b *testing.B) {
			c := testConfig()
			store := NewStore(c)
			store.SetNamespace("ns", true)
			for i := range count {
				store.SetBinding(grantBinding("ns", fmt.Sprint(i), "Role", "reader", userSubject(fmt.Sprint(i))))
			}
			rules := grantRole(c, "a", "b", "c", "d")
			b.ReportAllocs()
			for b.Loop() {
				store.SetRole("Role", "ns", "reader", rules)
				store.DeleteRole("Role", "ns", "reader")
			}
		})
	}
}
