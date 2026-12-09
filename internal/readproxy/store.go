// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package readproxy

import (
	"sync"
	"sync/atomic"

	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/types"

	policy "github.com/peak-scale/observability-tenancy/internal/authorization"
)

// Identity is derived exclusively from a verified token.
type Identity struct {
	Username string
	Groups   []string
}
type (
	roleKey    = policy.RoleKey
	subjectKey = policy.Subject
	binding    struct {
		Role     roleKey
		Subjects []subjectKey
	}
)

// Store maintains reference-counted grants. Inputs are projected before publication;
// no Kubernetes objects or mutable caller slices are retained.
type Store struct {
	mu          sync.RWMutex
	ready       atomic.Bool
	config      Config
	namespaces  map[string]struct{}
	roles       map[roleKey]map[string]struct{}
	bindings    map[types.NamespacedName]binding
	byRole      map[roleKey]map[types.NamespacedName]struct{}
	byNamespace map[string]map[types.NamespacedName]struct{}
	grants      map[subjectKey]map[string]int
	managers    []*Store
}

func NewStore(c Config) *Store {
	s := &Store{config: c, namespaces: map[string]struct{}{}, roles: map[roleKey]map[string]struct{}{}, bindings: map[types.NamespacedName]binding{}, byRole: map[roleKey]map[types.NamespacedName]struct{}{}, byNamespace: map[string]map[types.NamespacedName]struct{}{}, grants: map[subjectKey]map[string]int{}}
	if c.EnableAlertingManagement {
		// These projections share the same manager/informer callbacks. They add
		// no Kubernetes clients, watches, or per-tenant configuration.
		for _, verb := range []string{"grafana-editor", "grafana-admin"} {
			child := c
			child.EnableAlertingManagement = false
			child.AuthorizationVerb = verb
			s.managers = append(s.managers, NewStore(child))
		}
	}

	return s
}
func (s *Store) Ready() bool { return s.ready.Load() }
func (s *Store) SetReady(value bool) {
	for _, child := range s.managers {
		child.SetReady(value)
	}

	s.ready.Store(value)
}

func (s *Store) CanManage(identity Identity, orgs []string) bool {
	if len(orgs) != 1 {
		return false
	}

	for _, child := range s.managers {
		if child.Allows(identity, orgs) {
			return true
		}
	}

	return false
}

func (s *Store) SetNamespace(name string, selected bool) {
	for _, child := range s.managers {
		child.SetNamespace(name, selected)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	_, wasSelected := s.namespaces[name]
	if wasSelected == selected {
		return
	}

	for key := range s.byNamespace[name] {
		s.apply(key, s.bindings[key], -1)
	}

	if selected {
		s.namespaces[name] = struct{}{}
	} else {
		delete(s.namespaces, name)
	}

	for key := range s.byNamespace[name] {
		s.apply(key, s.bindings[key], 1)
	}
}

func (s *Store) SetBinding(rb *rbacv1.RoleBinding) {
	for _, child := range s.managers {
		child.SetBinding(rb)
	}

	key := types.NamespacedName{Namespace: rb.Namespace, Name: rb.Name}

	role, valid := policy.ReferencedRole(rb)
	if !valid {
		s.DeleteBinding(key)

		return
	}

	b := binding{Role: role, Subjects: policy.Subjects(rb, true)}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.deleteBinding(key)

	s.bindings[key] = b
	if s.byRole[b.Role] == nil {
		s.byRole[b.Role] = map[types.NamespacedName]struct{}{}
	}

	s.byRole[b.Role][key] = struct{}{}
	if s.byNamespace[key.Namespace] == nil {
		s.byNamespace[key.Namespace] = map[types.NamespacedName]struct{}{}
	}

	s.byNamespace[key.Namespace][key] = struct{}{}
	s.apply(key, b, 1)
}

func (s *Store) DeleteBinding(key types.NamespacedName) {
	for _, child := range s.managers {
		child.DeleteBinding(key)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.deleteBinding(key)
}

// SetRole accepts Role or ClusterRole policy. Only finite, explicitly named orgs
// contribute grants; rules without resourceNames deliberately grant nothing.
func (s *Store) SetRole(kind, namespace, name string, rules []rbacv1.PolicyRule) {
	for _, child := range s.managers {
		child.SetRole(kind, namespace, name, rules)
	}

	key := roleKey{Kind: kind, Namespace: namespace, Name: name}
	orgs := map[string]struct{}{}

	for _, rule := range rules {
		if !policy.Matches(rule.APIGroups, s.config.AuthorizationGroup) || !policy.Matches(rule.Resources, s.config.AuthorizationResource) || !policy.Matches(rule.Verbs, s.config.AuthorizationVerb) {
			continue
		}

		for _, org := range rule.ResourceNames {
			if ValidTenantID(org, s.config.TenantSeparator) && org != "*" {
				orgs[org] = struct{}{}
			}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for bindingKey := range s.byRole[key] {
		s.apply(bindingKey, s.bindings[bindingKey], -1)
	}

	if len(orgs) == 0 {
		delete(s.roles, key)
	} else {
		s.roles[key] = orgs
	}

	for bindingKey := range s.byRole[key] {
		s.apply(bindingKey, s.bindings[bindingKey], 1)
	}
}
func (s *Store) DeleteRole(kind, namespace, name string) { s.SetRole(kind, namespace, name, nil) }

// Allows performs no API calls, allocations, or scans over unrelated grants.
func (s *Store) Allows(identity Identity, orgs []string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, org := range orgs {
		allowed := s.grants[subjectKey{Kind: rbacv1.UserKind, Name: identity.Username}][org] > 0
		if !allowed {
			for _, group := range identity.Groups {
				if s.grants[subjectKey{Kind: rbacv1.GroupKind, Name: group}][org] > 0 {
					allowed = true

					break
				}
			}
		}

		if !allowed {
			return false
		}
	}

	return len(orgs) > 0
}

func (s *Store) deleteBinding(key types.NamespacedName) {
	b, ok := s.bindings[key]
	if !ok {
		return
	}

	s.apply(key, b, -1)
	delete(s.bindings, key)
	delete(s.byRole[b.Role], key)

	if len(s.byRole[b.Role]) == 0 {
		delete(s.byRole, b.Role)
	}

	delete(s.byNamespace[key.Namespace], key)

	if len(s.byNamespace[key.Namespace]) == 0 {
		delete(s.byNamespace, key.Namespace)
	}
}

// apply is called only while holding the write lock.
func (s *Store) apply(key types.NamespacedName, b binding, delta int) {
	if _, selected := s.namespaces[key.Namespace]; !selected {
		return
	}

	for _, subject := range b.Subjects {
		for org := range s.roles[b.Role] {
			counts := s.grants[subject]
			if counts == nil {
				if delta < 0 {
					continue
				}

				counts = map[string]int{}
				s.grants[subject] = counts
			}

			counts[org] += delta
			if counts[org] <= 0 {
				delete(counts, org)
			}

			if len(counts) == 0 {
				delete(s.grants, subject)
			}
		}
	}
}
