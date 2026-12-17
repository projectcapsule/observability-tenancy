package tenant

import (
	"context"
	"testing"

	capsulev1beta2 "github.com/projectcapsule/capsule/api/v1beta2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/peak-scale/observability-tenancy/internal/config"
	"github.com/peak-scale/observability-tenancy/internal/meta"
	"github.com/peak-scale/observability-tenancy/internal/stores"
)

func TestTenantMappingLifecycle(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := capsulev1beta2.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	tenant := &capsulev1beta2.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "no-namespaces", Labels: map[string]string{"billing": "enabled"}, Annotations: map[string]string{meta.AnnotationOrg: "org-a"}}}
	client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(tenant).Build()
	store := stores.NewNamespaceStore()
	r := &StoreController{Client: client, Store: store, Config: &config.TenantConfig{}, Selector: config.LabelSelector{MatchLabels: map[string]string{"billing": "enabled"}}}
	if err := r.Init(ctx, client); err != nil {
		t.Fatal(err)
	}
	if got := store.GetTenantOrg(tenant.Name); got == nil || got.Organisation != "org-a" {
		t.Fatalf("initial mapping=%+v", got)
	}
	tenant.Annotations[meta.AnnotationOrg] = "org-b"
	if err := client.Update(ctx, tenant); err != nil {
		t.Fatal(err)
	}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: tenant.Name}}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got := store.GetTenantOrg(tenant.Name); got == nil || got.Organisation != "org-b" {
		t.Fatalf("updated mapping=%+v", got)
	}
	delete(tenant.Labels, "billing")
	if err := client.Update(ctx, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got := store.GetTenantOrg(tenant.Name); got != nil {
		t.Fatalf("out-of-selector mapping=%+v", got)
	}
	r.Config.SetCapsuleTenantAsDefault = true
	tenant.Labels = map[string]string{"billing": "enabled"}
	tenant.Annotations = nil
	if err := client.Update(ctx, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got := store.GetTenantOrg(tenant.Name); got == nil || got.Organisation != tenant.Name {
		t.Fatalf("explicit Tenant-name mapping=%+v", got)
	}
	if err := client.Delete(ctx, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got := store.GetTenantOrg(tenant.Name); got != nil {
		t.Fatalf("deleted mapping=%+v", got)
	}
}
