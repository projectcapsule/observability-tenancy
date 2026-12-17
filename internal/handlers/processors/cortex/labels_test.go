package cortex

import (
	"reflect"
	"testing"

	"github.com/go-logr/logr"
	capsulev1beta2 "github.com/projectcapsule/capsule/api/v1beta2"
	"github.com/prometheus/prometheus/prompb"
	fh "github.com/valyala/fasthttp"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/peak-scale/observability-tenancy/internal/config"
	"github.com/peak-scale/observability-tenancy/internal/handlers/handler"
	"github.com/peak-scale/observability-tenancy/internal/meta"
	"github.com/peak-scale/observability-tenancy/internal/stores"
)

func TestLabelRewriteAndRequestMappingCache(t *testing.T) {
	cfg := &config.TenantConfig{Labels: []string{"namespace"}, LabelRemove: true, TenantLabel: "tenant", Prefix: "configured-", PrefixPreferSource: true, Header: "X-Scope-OrgID"}
	store := stores.NewNamespaceStore()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "solar", Annotations: map[string]string{

		meta.AnnotationLabelName + "cluster": "central",
	}, Labels: map[string]string{meta.LabelOrg: "org"},
	}}
	store.Update(ns, cfg)
	h := &handler.Handler{Log: logr.Discard(), Store: store, Config: config.Config{Tenant: cfg}}
	var req fh.Request
	req.Header.Set(cfg.Header, "source")
	resolver := handler.NewTenantResolver(h, &req)
	series := prompb.TimeSeries{Labels: []prompb.Label{{Name: "namespace", Value: "solar"}, {Name: "tenant", Value: "old"}, {Name: "cluster", Value: "old"}, {Name: "app", Value: "metrics"}}}
	tenant, err := processTimeseries(h, resolver, &series)
	if err != nil || tenant != "source-org" {
		t.Fatalf("tenant=%q error=%v", tenant, err)
	}
	want := []prompb.Label{{Name: "app", Value: "metrics"}, {Name: "cluster", Value: "central"}, {Name: "tenant", Value: "source-org"}}
	if !reflect.DeepEqual(series.Labels, want) {
		t.Fatalf("labels=%v, want %v", series.Labels, want)
	}
	ns.Labels[meta.LabelOrg] = "new-org"
	store.Update(ns, cfg)
	cached, err := resolver.Resolve("solar")
	if err != nil || cached.ID != "source-org" {
		t.Fatalf("batch mapping changed: %+v, %v", cached, err)
	}
	fresh, err := handler.NewTenantResolver(h, &req).Resolve("solar")
	if err != nil || fresh.ID != "source-new-org" {
		t.Fatalf("new batch has stale mapping: %+v, %v", fresh, err)
	}
}

func TestCapsuleTenantMetricRouting(t *testing.T) {
	cfg := &config.TenantConfig{Labels: []string{"namespace"}, CapsuleTenantLabel: "tenant", Default: "fallback", Prefix: "p-"}
	store := stores.NewNamespaceStore()
	for name, org := range map[string]string{"solar": "org-a", "lunar": "org-b", "invalid": "a,b"} {
		store.UpdateTenant(&capsulev1beta2.Tenant{ObjectMeta: metav1.ObjectMeta{Name: name, Annotations: map[string]string{meta.AnnotationOrg: org}}}, cfg)
	}
	store.Update(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "solar", Annotations: map[string]string{meta.AnnotationOrg: "namespace-org"}}}, cfg)
	h := &handler.Handler{Log: logr.Discard(), Store: store, Config: config.Config{Tenant: cfg}}
	for _, tc := range []struct {
		name, namespace, tenant, want string
		invalid                       bool
	}{
		{name: "tenant without namespaces", tenant: "solar", want: "p-org-a"},
		{name: "second tenant", tenant: "lunar", want: "p-org-b"},
		{name: "namespace is authoritative", namespace: "solar", tenant: "lunar", want: "p-namespace-org"},
		{name: "unknown does not use default", tenant: "missing", invalid: true},
		{name: "empty does not use default", tenant: "", invalid: true},
		{name: "invalid metadata does not use default", tenant: "invalid", invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			series := prompb.TimeSeries{Labels: []prompb.Label{{Name: "tenant", Value: tc.tenant}}}
			if tc.namespace != "" {
				series.Labels = append(series.Labels, prompb.Label{Name: "namespace", Value: tc.namespace})
			}
			got, err := processTimeseries(h, handler.NewTenantResolver(h, &fh.Request{}), &series)
			if tc.invalid {
				if err == nil {
					t.Fatal("invalid Tenant accepted")
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("route=%q err=%v want=%q", got, err, tc.want)
			}
		})
	}
	resolver := handler.NewTenantResolver(h, &fh.Request{})
	if _, err := resolver.Resolve("capsule/solar"); err != nil {
		t.Fatal(err)
	}
	if _, err := resolver.ResolveCapsule("solar"); err != nil {
		t.Fatal(err)
	}
	store.UpdateTenant(&capsulev1beta2.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "solar", Annotations: map[string]string{meta.AnnotationOrg: "moved"}}}, cfg)
	cached, _ := resolver.ResolveCapsule("solar")
	fresh, _ := handler.NewTenantResolver(h, &fh.Request{}).ResolveCapsule("solar")
	if cached.ID != "p-org-a" || fresh.ID != "p-moved" {
		t.Fatalf("cache freshness: cached=%+v fresh=%+v", cached, fresh)
	}
	store.DeleteTenant("solar")
	if _, err := handler.NewTenantResolver(h, &fh.Request{}).ResolveCapsule("solar"); err == nil {
		t.Fatal("deleted Tenant still routes")
	}
	cfg.CapsuleTenantLabel = ""
	series := prompb.TimeSeries{Labels: []prompb.Label{{Name: "tenant", Value: "unknown"}}}
	if got, err := processTimeseries(h, handler.NewTenantResolver(h, &fh.Request{}), &series); err != nil || got != "p-fallback" {
		t.Fatalf("disabled routing changed legacy fallback: %q %v", got, err)
	}
}
