package tenant

import (
	"context"
	"fmt"

	capsulev1beta2 "github.com/projectcapsule/capsule/api/v1beta2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/peak-scale/observability-tenancy/internal/config"
	"github.com/peak-scale/observability-tenancy/internal/stores"
)

// StoreController keeps Tenant metadata out of the remote-write request path.
// It is registered only when Capsule metric routing is explicitly enabled.
type StoreController struct {
	client.Client

	Selector config.LabelSelector
	Store    *stores.NamespaceStore
	Config   *config.TenantConfig
}

func (r *StoreController) Init(ctx context.Context, c client.Client) error {
	tenants := &capsulev1beta2.TenantList{}

	var options []client.ListOption

	if r.Selector.Selector() != nil {
		selector, err := metav1.LabelSelectorAsSelector(r.Selector.Selector())
		if err != nil {
			return fmt.Errorf("invalid Tenant selector: %w", err)
		}

		options = append(options, client.MatchingLabelsSelector{Selector: selector})
	}

	if err := c.List(ctx, tenants, options...); err != nil {
		return fmt.Errorf("load Capsule Tenant mappings: %w", err)
	}

	for i := range tenants.Items {
		r.Store.UpdateTenant(&tenants.Items[i], r.Config)
	}

	return nil
}

func (r *StoreController) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&capsulev1beta2.Tenant{}).
		WithEventFilter(predicate.Or(predicate.AnnotationChangedPredicate{}, predicate.LabelChangedPredicate{})).
		Complete(r)
}

func (r *StoreController) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	tenant := &capsulev1beta2.Tenant{}
	if err := r.Get(ctx, req.NamespacedName, tenant); err != nil {
		if client.IgnoreNotFound(err) == nil {
			r.Store.DeleteTenant(req.Name)
		}

		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if r.Selector.Selector() != nil {
		selector, err := metav1.LabelSelectorAsSelector(r.Selector.Selector())
		if err != nil {
			return ctrl.Result{}, err
		}

		if !selector.Matches(labels.Set(tenant.Labels)) {
			r.Store.DeleteTenant(tenant.Name)

			return ctrl.Result{}, nil
		}
	}

	r.Store.UpdateTenant(tenant, r.Config)

	return ctrl.Result{}, nil
}
