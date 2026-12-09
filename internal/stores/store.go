package stores

import (
	"sync"

	corev1 "k8s.io/api/core/v1"

	"github.com/peak-scale/observability-tenancy/internal/config"
	"github.com/peak-scale/observability-tenancy/internal/meta"
)

type NamespaceMapping struct {
	Organisation string
	Labels       map[string]string
	Error        error
}

type NamespaceStore struct {
	sync.RWMutex

	namespaces map[string]*NamespaceMapping
}

func NewNamespaceStore() *NamespaceStore {
	return &NamespaceStore{
		namespaces: make(map[string]*NamespaceMapping),
	}
}

func (s *NamespaceStore) GetOrg(namespace string) *NamespaceMapping {
	s.RLock()
	defer s.RUnlock()

	// Mappings are immutable after publication, so callers can retain this pointer.
	return s.namespaces[namespace]
}

func (s *NamespaceStore) Update(namespace *corev1.Namespace, cfg *config.TenantConfig) {
	mapping := &NamespaceMapping{Labels: meta.GetAdditionalAnnotations(namespace)}

	org, err := meta.OrganizationName(namespace)
	switch {
	case err != nil:
		mapping.Error = err
	case org != "":
		mapping.Organisation = org
	case cfg != nil && cfg.SetNamespaceAsDefault:
		mapping.Organisation = namespace.Name
	}

	s.Lock()
	defer s.Unlock()

	if mapping.Organisation == "" && mapping.Error == nil {
		delete(s.namespaces, namespace.Name)

		return
	}

	s.namespaces[namespace.Name] = mapping
}

func (s *NamespaceStore) Delete(namespace *corev1.Namespace) {
	s.Lock()
	defer s.Unlock()

	delete(s.namespaces, namespace.Name)
}
