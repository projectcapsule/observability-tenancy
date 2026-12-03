// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package authorization

import (
	rbacv1 "k8s.io/api/rbac/v1"
	"testing"
)

func TestSubjectAndRoleProjection(t *testing.T) {
	rb := &rbacv1.RoleBinding{Namespace: "a", RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "reader"}, Subjects: []rbacv1.Subject{{Kind: "User", APIGroup: rbacv1.GroupName, Name: "alice"}, {Kind: "User", APIGroup: rbacv1.GroupName, Name: "alice"}, {Kind: "ServiceAccount", Name: "app"}, {Kind: "Group", APIGroup: "wrong", Name: "untrusted"}}}
	key, ok := ReferencedRole(rb)
	if !ok || key.Namespace != "a" {
		t.Fatal(key, ok)
	}
	if got := Subjects(rb, true); len(got) != 2 || got[1].Name != "system:serviceaccount:a:app" {
		t.Fatal(got)
	}
	if got := Subjects(rb, false); len(got) != 1 || got[0].Name != "alice" {
		t.Fatal(got)
	}
	rb.RoleRef.Kind = "ClusterRole"
	if key, ok = ReferencedRole(rb); !ok || key.Namespace != "" {
		t.Fatal(key, ok)
	}
	rb.RoleRef.APIGroup = "wrong"
	if _, ok = ReferencedRole(rb); ok {
		t.Fatal("invalid role reference accepted")
	}
}
