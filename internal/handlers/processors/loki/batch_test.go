package loki

import (
	"fmt"
	"github.com/go-logr/logr"
	"github.com/grafana/loki/pkg/push"
	"github.com/peak-scale/observability-tenancy/internal/config"
	"github.com/peak-scale/observability-tenancy/internal/handlers/handler"
	"github.com/peak-scale/observability-tenancy/internal/metrics"
	"github.com/peak-scale/observability-tenancy/internal/stores"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	fh "github.com/valyala/fasthttp"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"strconv"
	"testing"
	"time"
)

func batchFixture(n, tenants int) (*handler.Handler, *push.PushRequest) {
	cfg := &config.TenantConfig{Labels: []string{"namespace"}, SetNamespaceAsDefault: true}
	store := stores.NewNamespaceStore()
	for i := 0; i < tenants; i++ {
		store.Update(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("ns-%d", i)}}, cfg)
	}
	h := &handler.Handler{Config: config.Config{Tenant: cfg}, Store: store, Log: logr.Discard(), Metrics: &metrics.ProxyRecorder{MetricTimeseriesReceived: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "received"}, []string{"tenant"})}}
	in := &push.PushRequest{}
	for i := 0; i < n; i++ {
		in.Streams = append(in.Streams, push.Stream{Labels: fmt.Sprintf(`{id="%d",namespace="ns-%d"}`, i, i%tenants), Entries: []push.Entry{{Timestamp: time.Unix(1700000000, 0), Line: strconv.Itoa(i)}}})
	}
	return h, in
}
func TestBatchPreservesAllItems(t *testing.T) {
	for _, tenants := range []int{1, 100} {
		t.Run(fmt.Sprintf("%d_tenants", tenants), func(t *testing.T) {
			h, in := batchFixture(1000, tenants)
			requests, err := createTenantRequests(h, &fh.Request{}, in)
			if err != nil {
				t.Fatal(err)
			}
			if len(requests) != tenants {
				t.Fatalf("got %d tenants", len(requests))
			}
			seen := make(map[int]bool)
			for _, request := range requests {
				body := make([]byte, request.Payload.Size())
				if _, err := request.Payload.MarshalToSizedBuffer(body); err != nil {
					t.Fatal(err)
				}
				out := &push.PushRequest{}
				if err := out.Unmarshal(body); err != nil {
					t.Fatal(err)
				}
				for _, item := range out.Streams {
					index, err := strconv.Atoi(item.Entries[0].Line)
					if err != nil || item.Labels != in.Streams[index].Labels {
						t.Fatalf("corrupt stream: %+v", item)
					}
					if seen[index] || request.Tenant != fmt.Sprintf("ns-%d", index%tenants) {
						t.Fatalf("duplicate or misrouted item %d", index)
					}
					seen[index] = true
				}
				if got := testutil.ToFloat64(h.Metrics.MetricTimeseriesReceived.WithLabelValues(request.Tenant)); got != float64(1000/tenants) {
					t.Fatalf("tenant count=%v", got)
				}
			}
			if len(seen) != 1000 || testutil.ToFloat64(h.Metrics.MetricTimeseriesReceived.WithLabelValues("")) != 1000 {
				t.Fatalf("lost items: %d", len(seen))
			}
		})
	}
}
func BenchmarkGroupAndMarshal(b *testing.B) {
	for _, tenants := range []int{1, 100} {
		b.Run(fmt.Sprintf("1000items_%dtenants", tenants), func(b *testing.B) {
			h, in := batchFixture(1000, tenants)
			var request fh.Request
			var buf []byte
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				batches, err := createTenantRequests(h, &request, in)
				if err != nil {
					b.Fatal(err)
				}
				for _, batch := range batches {
					n := batch.Payload.Size()
					if cap(buf) < n {
						buf = make([]byte, n)
					}
					buf = buf[:n]
					if _, err := batch.Payload.MarshalToSizedBuffer(buf); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
