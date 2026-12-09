// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package authorization

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func CacheOptions(bindingSelector, namespaceSelector, namespace string) (cache.Options, error) {
	bindings, err := labels.Parse(bindingSelector)
	if err != nil || bindings.Empty() {
		return cache.Options{}, fmt.Errorf("a valid nonempty rolebinding selector is required")
	}

	namespaces, err := labels.Parse(namespaceSelector)
	if err != nil {
		return cache.Options{}, fmt.Errorf("parse namespace selector: %w", err)
	}

	bindingCache, roleCache := cache.ByObject{Label: bindings}, cache.ByObject{}
	if namespace != "" {
		bindingCache.Namespaces = map[string]cache.Config{namespace: {}}
		roleCache.Namespaces = map[string]cache.Config{namespace: {}}
	}

	return cache.Options{ReaderFailOnMissingInformer: true, ByObject: map[client.Object]cache.ByObject{&rbacv1.RoleBinding{}: bindingCache, &rbacv1.Role{}: roleCache, &rbacv1.ClusterRole{}: {}, &corev1.Namespace{}: {Label: namespaces}}}, nil
}
