// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package authorization

import (
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"testing"
)

func TestSelectedCacheOptions(t *testing.T) {
	options, err := CacheOptions("access=shared", "profile=selected", "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	if !options.ReaderFailOnMissingInformer {
		t.Fatal("unexpected implicit informer behavior")
	}
	rb := options.ByObject[&rbacv1.RoleBinding{}]
	// Map keys are object identities; inspect by concrete type.
	for object, config := range options.ByObject {
		switch object.(type) {
		case *rbacv1.RoleBinding:
			rb = config
		case *rbacv1.Role:
			if _, ok := config.Namespaces["tenant-a"]; !ok {
				t.Fatal("Role watch is not namespace scoped")
			}
		case *corev1.Namespace:
			if config.Label.String() != "profile=selected" {
				t.Fatal("namespace selector lost")
			}
		}
	}
	if rb.Label.String() != "access=shared" {
		t.Fatal("binding selector lost")
	}
	if _, ok := rb.Namespaces["tenant-a"]; !ok {
		t.Fatal("binding namespace scope lost")
	}
	for _, selectors := range [][2]string{{"", ""}, {"x=(", ""}, {"access=shared", "x=("}} {
		if _, err := CacheOptions(selectors[0], selectors[1], ""); err == nil {
			t.Fatal("invalid selectors accepted")
		}
	}
}
