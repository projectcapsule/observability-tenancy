// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package authorization

import rbacv1 "k8s.io/api/rbac/v1"

const roleKind = "Role"

type (
	RoleKey struct{ Kind, Namespace, Name string }
	Subject struct{ Kind, Name string }
)

func ReferencedRole(rb *rbacv1.RoleBinding) (RoleKey, bool) {
	key := RoleKey{Kind: rb.RoleRef.Kind, Name: rb.RoleRef.Name}
	if rb.RoleRef.APIGroup != rbacv1.GroupName || (key.Kind != roleKind && key.Kind != "ClusterRole") {
		return RoleKey{}, false
	}

	if key.Kind == roleKind {
		key.Namespace = rb.Namespace
	}

	return key, true
}

func Subjects(rb *rbacv1.RoleBinding, serviceAccounts bool) []Subject {
	seen := map[Subject]bool{}

	result := make([]Subject, 0, len(rb.Subjects))
	for _, s := range rb.Subjects {
		var subject Subject

		switch s.Kind {
		case rbacv1.UserKind, rbacv1.GroupKind:
			if s.APIGroup != rbacv1.GroupName || s.Name == "" {
				continue
			}

			subject = Subject{Kind: s.Kind, Name: s.Name}
		case rbacv1.ServiceAccountKind:
			if !serviceAccounts || s.APIGroup != "" || s.Name == "" {
				continue
			}

			ns := s.Namespace
			if ns == "" {
				ns = rb.Namespace
			}

			subject = Subject{Kind: rbacv1.UserKind, Name: "system:serviceaccount:" + ns + ":" + s.Name}
		default:
			continue
		}

		if !seen[subject] {
			seen[subject] = true
			result = append(result, subject)
		}
	}

	return result
}

func Matches(values []string, want string) bool {
	for _, value := range values {
		if value == want || value == "*" {
			return true
		}
	}

	return false
}
