// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package grafanaorgsync

import (
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/types"

	policy "github.com/peak-scale/observability-tenancy/internal/authorization"
)

type Role uint8

const (
	Viewer Role = iota + 1
	Editor
	Admin
)

func (r Role) String() string {
	switch r {
	case Viewer:
		return "Viewer"
	case Editor:
		return "Editor"
	case Admin:
		return "Admin"
	default:
		return ""
	}
}

type binding struct {
	Role     policy.RoleKey
	Subjects []policy.Subject
}
type Grant struct {
	Subject      policy.Subject
	Organization string
	Role         Role
}
type Store struct {
	mu          sync.RWMutex
	config      Config
	ready       atomic.Bool
	namespaces  map[string]bool
	roles       map[policy.RoleKey]map[string]Role
	bindings    map[types.NamespacedName]binding
	byNamespace map[string]map[types.NamespacedName]struct{}
	changes     chan struct{}
}

func NewStore(c Config) *Store {
	return &Store{config: c, namespaces: map[string]bool{}, roles: map[policy.RoleKey]map[string]Role{}, bindings: map[types.NamespacedName]binding{}, byNamespace: map[string]map[types.NamespacedName]struct{}{}, changes: make(chan struct{}, 1)}
}
func (s *Store) Ready() bool              { return s.ready.Load() }
func (s *Store) SetReady(value bool)      { s.ready.Store(value); s.changed() }
func (s *Store) Changes() <-chan struct{} { return s.changes }
func (s *Store) SetNamespace(name string, selected bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.namespaces[name] == selected {
		return
	}

	if selected {
		s.namespaces[name] = true
	} else {
		delete(s.namespaces, name)
	}

	s.changed()
}

func (s *Store) SetBinding(rb *rbacv1.RoleBinding) {
	key := types.NamespacedName{Namespace: rb.Namespace, Name: rb.Name}

	role, ok := policy.ReferencedRole(rb)
	if !ok {
		s.DeleteBinding(key)

		return
	}

	b := binding{Role: role, Subjects: policy.Subjects(rb, false)}

	s.mu.Lock()
	defer s.mu.Unlock()

	old, exists := s.bindings[key]
	if exists && old.Role == b.Role && slices.Equal(old.Subjects, b.Subjects) {
		return
	}

	s.bindings[key] = b
	if s.byNamespace[key.Namespace] == nil {
		s.byNamespace[key.Namespace] = map[types.NamespacedName]struct{}{}
	}

	s.byNamespace[key.Namespace][key] = struct{}{}
	s.changed()
}

func (s *Store) DeleteBinding(key types.NamespacedName) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.bindings[key]; !ok {
		return
	}

	delete(s.bindings, key)
	delete(s.byNamespace[key.Namespace], key)

	if len(s.byNamespace[key.Namespace]) == 0 {
		delete(s.byNamespace, key.Namespace)
	}

	s.changed()
}

func (s *Store) SetRole(kind, namespace, name string, rules []rbacv1.PolicyRule) {
	compiled := map[string]Role{}

	for _, rule := range rules {
		if !policy.Matches(rule.APIGroups, s.config.AuthorizationGroup) || !policy.Matches(rule.Resources, s.config.AuthorizationResource) {
			continue
		}

		var role Role

		switch {
		case policy.Matches(rule.Verbs, "grafana-admin"):
			role = Admin
		case policy.Matches(rule.Verbs, "grafana-editor"):
			role = Editor
		case policy.Matches(rule.Verbs, "grafana-viewer") || policy.Matches(rule.Verbs, "query"):
			role = Viewer
		}

		if role == 0 {
			continue
		}

		for _, org := range rule.ResourceNames {
			if validName(org) {
				compiled[org] = max(compiled[org], role)
			}
		}
	}

	key := policy.RoleKey{Kind: kind, Namespace: namespace, Name: name}

	s.mu.Lock()
	defer s.mu.Unlock()

	if maps.Equal(s.roles[key], compiled) {
		return
	}

	if len(compiled) == 0 {
		delete(s.roles, key)
	} else {
		s.roles[key] = compiled
	}

	s.changed()
}
func (s *Store) DeleteRole(kind, namespace, name string) { s.SetRole(kind, namespace, name, nil) }
func (s *Store) Snapshot() []Grant {
	s.mu.RLock()
	defer s.mu.RUnlock()

	type key struct {
		Subject      policy.Subject
		Organization string
	}

	effective := map[key]Role{}

	for ns := range s.namespaces {
		for name := range s.byNamespace[ns] {
			b := s.bindings[name]
			for _, subject := range b.Subjects {
				for org, role := range s.roles[b.Role] {
					k := key{subject, org}
					effective[k] = max(effective[k], role)
				}
			}
		}
	}

	result := make([]Grant, 0, len(effective))
	for k, role := range effective {
		result = append(result, Grant{k.Subject, k.Organization, role})
	}

	return result
}

func (s *Store) changed() {
	select {
	case s.changes <- struct{}{}:
	default:
	}
}
