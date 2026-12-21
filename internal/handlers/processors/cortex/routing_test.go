package cortex

import (
	"fmt"
	"testing"

	capsulev1beta2 "github.com/projectcapsule/capsule/api/v1beta2"
	"github.com/prometheus/prometheus/prompb"
	fh "github.com/valyala/fasthttp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/peak-scale/observability-tenancy/internal/config"
	"github.com/peak-scale/observability-tenancy/internal/meta"
)

func TestMetricRoutesUseAnyLabelAndDeduplicate(t *testing.T) {
	h, input := batchFixture(3, 2)
	h.Config.Tenant.TenantLabel = "org"
	for i, org := range []string{"team-a", "team-b"} {
		input.Timeseries[i].Labels[0].Value = "capsule:billing:cost:sum"
		input.Timeseries[i].Labels = append(input.Timeseries[i].Labels, prompb.Label{Name: "cost_center", Value: org})
	}
	routes, err := compileMetricRoutes([]config.MetricRoute{
		{Match: `"cost_center" in labels`, Organization: `labels["cost_center"]`},
		{Match: `"cost_center" in labels`, Organization: `"infrastructure"`},
		{Match: `metric.startsWith("capsule:billing:")`, Organization: `"infrastructure"`},
	})
	if err != nil {
		t.Fatal(err)
	}
	requests, err := createTenantRequestsWithRoutes(h, &fh.Request{}, input, routes)
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]int)
	for _, request := range requests {
		got[request.Tenant] = request.Items
		for _, series := range request.Payload.(*prompb.WriteRequest).Timeseries {
			org, _ := getLabel(series.Labels, "org")
			if org != request.Tenant {
				t.Fatalf("destination label leaked: %s -> %s", org, request.Tenant)
			}
		}
	}
	for org, want := range map[string]int{"team-a": 1, "team-b": 1, "infrastructure": 2, "ns-0": 1} {
		if got[org] != want {
			t.Fatalf("%s: got %d records, want %d; batches=%v", org, got[org], want, got)
		}
	}
	if len(got) != 4 {
		t.Fatalf("unexpected destinations: %v", got)
	}
	if _, rewritten := getLabel(input.Timeseries[0].Labels, "org"); rewritten {
		t.Fatal("fan-out mutated the original labels")
	}
}

func TestCapsuleTargetAcceptsAnyLabelAndKeepsEnrichmentLocal(t *testing.T) {
	h, input := batchFixture(1, 1)
	h.Store.UpdateTenant(&capsulev1beta2.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "solar", Annotations: map[string]string{
		meta.AnnotationOrg: "org-a", meta.AnnotationLabelName + "plan": "gold",
	}}}, h.Config.Tenant)
	input.Timeseries[0].Labels = append(input.Timeseries[0].Labels, prompb.Label{Name: "owner_team", Value: "solar"})
	routes, err := compileMetricRoutes([]config.MetricRoute{
		{Match: `"owner_team" in labels`, CapsuleTenant: `labels["owner_team"]`},
		{Match: `"owner_team" in labels`, Organization: `"infrastructure"`},
		{Match: `true`, Organization: `"org-a"`},
	})
	if err != nil {
		t.Fatal(err)
	}
	requests, err := createTenantRequestsWithRoutes(h, &fh.Request{}, input, routes)
	if err != nil || len(requests) != 2 {
		t.Fatalf("destinations=%v error=%v", requests, err)
	}
	for _, request := range requests {
		plan, _ := getLabel(request.Payload.(*prompb.WriteRequest).Timeseries[0].Labels, "plan")
		if request.Tenant == "org-a" && plan != "gold" || request.Tenant == "infrastructure" && plan != "" {
			t.Fatalf("enrichment for %s: plan=%s", request.Tenant, plan)
		}
	}
}

func TestBillingRecordsReachTenantAndInfrastructureWithOriginalLabels(t *testing.T) {
	h, input := batchFixture(4, 2)
	h.Config.Tenant.TenantLabel = ""
	for _, tenant := range []string{"solar", "empty"} {
		h.Store.UpdateTenant(&capsulev1beta2.Tenant{ObjectMeta: metav1.ObjectMeta{
			Name: tenant, Annotations: map[string]string{meta.AnnotationOrg: "org-" + tenant},
		}}, h.Config.Tenant)
	}
	for i, name := range []string{"capsule:billing:total_cost:sum", "capsule:billing:namespace_cost:sum", "capsule:billing:total_cost:sum", "capsule:billing:price"} {
		tenant := "solar"
		if i >= 2 {
			tenant = "empty"
		}
		input.Timeseries[i].Labels = []prompb.Label{
			{Name: "__name__", Value: name}, {Name: "tenant", Value: tenant},
			{Name: "pricing_rule", Value: "production"}, {Name: "currency", Value: "EUR"},
		}
		if i == 1 {
			input.Timeseries[i].Labels = append(input.Timeseries[i].Labels, prompb.Label{Name: "namespace", Value: "solar-prod"})
		}
	}
	routes, err := compileMetricRoutes([]config.MetricRoute{
		{Metrics: []string{"capsule:billing:*"}, Match: `"tenant" in labels && labels["tenant"] != ""`, CapsuleTenant: `labels["tenant"]`},
		{Metrics: []string{"capsule:billing:*"}, Match: `true`, Organization: `"infrastructure"`},
	})
	if err != nil {
		t.Fatal(err)
	}
	requests, err := createTenantRequestsWithRoutes(h, &fh.Request{}, input, routes)
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]int)
	for _, request := range requests {
		got[request.Tenant] = request.Items
		for _, series := range request.Payload.(*prompb.WriteRequest).Timeseries {
			tenant, _ := getLabel(series.Labels, "tenant")
			if request.Tenant != "infrastructure" && request.Tenant != "org-"+tenant {
				t.Fatalf("Tenant %q reached %q", tenant, request.Tenant)
			}
			if rule, _ := getLabel(series.Labels, "pricing_rule"); rule != "production" {
				t.Fatalf("pricing rule label changed: %q", rule)
			}
		}
	}
	if len(got) != 3 || got["org-solar"] != 2 || got["org-empty"] != 2 || got["infrastructure"] != 4 {
		t.Fatalf("unexpected billing distribution: %v", got)
	}
}

func TestMetricFiltersApplyBeforeCELAndPreserveFallback(t *testing.T) {
	for _, tc := range []struct {
		name, metric, match string
		patterns            []string
		want                int
	}{
		{name: "omitted", metric: "other", match: "true", want: 1},
		{name: "empty", metric: "other", patterns: []string{}, match: "true", want: 1},
		{name: "exact_or_glob", metric: "capsule:billing:used", patterns: []string{"up", "capsule:billing:*"}, match: "true", want: 1},
		{name: "anchored", metric: "not_up", patterns: []string{"up"}, match: "true"},
		{name: "literal_metacharacters", metric: "node.cpu|usage", patterns: []string{"node.cpu|usage"}, match: "true", want: 1},
		{name: "and_predicate", metric: "up", patterns: []string{"up"}, match: "false"},
		{name: "skip_unmatched_cel", metric: "other", patterns: []string{"up"}, match: `labels["missing"] == "x"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rules, err := compileMetricRoutes([]config.MetricRoute{{Metrics: tc.patterns, Match: tc.match, Organization: `"infra"`}})
			if err != nil {
				t.Fatal(err)
			}
			got, err := rules.evaluate([]prompb.Label{{Name: "__name__", Value: tc.metric}}, nil)
			if err != nil || len(got) != tc.want {
				t.Fatalf("destinations=%v error=%v, want %d", got, err, tc.want)
			}
		})
	}
}

func TestMetricRouteConfigurationAndEvaluationFailClosed(t *testing.T) {
	for _, rule := range []config.MetricRoute{
		{Metrics: []string{""}, Match: `true`, Organization: `"infra"`},
		{Metrics: make([]string, 65), Match: `true`, Organization: `"infra"`},
		{Match: `metric +`, Organization: `"infra"`},
		{Match: `metric`, Organization: `"infra"`},
		{Match: `undefined == true`, Organization: `"infra"`},
		{Match: `true`, Organization: `42`},
		{Match: `true`, CapsuleTenant: `false`},
		{Match: `true`},
		{Match: `true`, Organization: `"infra"`, CapsuleTenant: `"team-a"`},
		{Match: `true`, Organization: `"infra"`, RemoveLabels: []string{"__name__"}},
	} {
		if _, err := compileMetricRoutes([]config.MetricRoute{rule}); err == nil {
			t.Fatalf("accepted invalid rule: %+v", rule)
		}
	}
	h, input := batchFixture(1, 1)
	for _, expression := range []string{`labels["missing"]`, `"a|b"`, `""`} {
		routes, err := compileMetricRoutes([]config.MetricRoute{{Match: `true`, Organization: expression}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := createTenantRequestsWithRoutes(h, &fh.Request{}, input, routes); err == nil {
			t.Fatalf("invalid destination used fallback: %s", expression)
		}
	}
	routes, err := compileMetricRoutes([]config.MetricRoute{{Match: `labels.exists(k, labels[k] == "never")`, Organization: `"infra"`}})
	if err != nil {
		t.Fatal(err)
	}
	labels := make([]prompb.Label, 2000)
	for i := range labels {
		labels[i] = prompb.Label{Name: fmt.Sprintf("label_%d", i), Value: "value"}
	}
	if _, err := routes.evaluate(labels, nil); err == nil {
		t.Fatal("cost limit did not reject an expensive predicate")
	}
}

func BenchmarkMetricRoutesGroupAndMarshal(b *testing.B) {
	for _, tc := range []struct {
		name  string
		rules []config.MetricRoute
	}{
		{name: "disabled"},
		{name: "prefix_no_match", rules: []config.MetricRoute{{Match: `metric.startsWith("capsule:billing:")`, Organization: `"infrastructure"`}}},
		{name: "label_to_org", rules: []config.MetricRoute{{Match: `"namespace" in labels`, Organization: `labels["namespace"]`}}},
		{name: "two_rules_fanout", rules: []config.MetricRoute{
			{Match: `"namespace" in labels`, Organization: `labels["namespace"]`},
			{Match: `"namespace" in labels`, Organization: `"infrastructure"`},
		}},
	} {
		b.Run("1000series_100tenants/"+tc.name, func(b *testing.B) {
			h, input := batchFixture(1000, 100)
			routes, err := compileMetricRoutes(tc.rules)
			if err != nil {
				b.Fatal(err)
			}
			var request fh.Request
			var buf []byte
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				batches, err := createTenantRequestsWithRoutes(h, &request, input, routes)
				if err != nil {
					b.Fatal(err)
				}
				for _, batch := range batches {
					size := batch.Payload.Size()
					if cap(buf) < size {
						buf = make([]byte, size)
					}
					if _, err := batch.Payload.MarshalToSizedBuffer(buf[:size]); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
