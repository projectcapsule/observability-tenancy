package cortex

import (
	"reflect"
	"testing"

	"github.com/go-logr/logr"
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
