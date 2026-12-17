package handler

import (
	"fmt"
	"strings"

	fh "github.com/valyala/fasthttp"

	"github.com/peak-scale/observability-tenancy/internal/config"
	"github.com/peak-scale/observability-tenancy/internal/stores"
)

// Marshaler is implemented by both generated protobuf request types.
type Marshaler interface {
	Size() int
	MarshalToSizedBuffer([]byte) (int, error)
}

// TenantRequest retains the protobuf until delivery capacity is available.
type TenantRequest struct {
	Tenant  string
	Payload Marshaler
	Items   int
}

type ResolvedTenant struct {
	ID     string
	Labels map[string]string
}

// TenantResolver caches immutable namespace mappings for one incoming batch.
// It belongs to the grouping goroutine and must not be shared between requests.
type tenantKey struct {
	capsule bool
	name    string
}

type TenantResolver struct {
	config *config.TenantConfig
	store  *stores.NamespaceStore
	prefix string
	cache  map[tenantKey]ResolvedTenant
}

func NewTenantResolver(h *Handler, req *fh.Request) *TenantResolver {
	prefix := h.Config.Tenant.Prefix
	if h.Config.Tenant.PrefixPreferSource {
		if source := string(req.Header.Peek(h.Config.Tenant.Header)); source != "" {
			prefix = source + "-"
		}
	}

	return &TenantResolver{
		config: h.Config.Tenant,
		store:  h.Store,
		prefix: prefix,
		cache:  make(map[tenantKey]ResolvedTenant),
	}
}

func (r *TenantResolver) Resolve(namespace string) (ResolvedTenant, error) {
	key := tenantKey{name: namespace}
	if tenant, ok := r.cache[key]; ok {
		return tenant, nil
	}

	tenant := ResolvedTenant{ID: r.config.Default}
	if mapping := r.store.GetOrg(namespace); mapping != nil {
		if mapping.Error != nil {
			return ResolvedTenant{}, mapping.Error
		}

		tenant.ID = mapping.Organisation
		tenant.Labels = mapping.Labels
	} else if tenant.ID == "" {
		return ResolvedTenant{}, fmt.Errorf("no tenant assigned for %s: labels {'%s'} not found and no defaulting defined", namespace, strings.Join(r.config.Labels, "','"))
	}

	tenant.ID = r.prefix + tenant.ID
	r.cache[key] = tenant

	return tenant, nil
}

// ResolveCapsule never uses the namespace/default-org fallback: an unknown or
// invalid Tenant must not silently send billing records to another organisation.
func (r *TenantResolver) ResolveCapsule(name string) (ResolvedTenant, error) {
	key := tenantKey{capsule: true, name: name}
	if tenant, ok := r.cache[key]; ok {
		return tenant, nil
	}

	mapping := r.store.GetTenantOrg(name)
	if mapping == nil {
		return ResolvedTenant{}, fmt.Errorf("no organisation assigned for Capsule Tenant %q", name)
	}

	if mapping.Error != nil {
		return ResolvedTenant{}, mapping.Error
	}

	tenant := ResolvedTenant{ID: r.prefix + mapping.Organisation, Labels: mapping.Labels}
	r.cache[key] = tenant

	return tenant, nil
}
