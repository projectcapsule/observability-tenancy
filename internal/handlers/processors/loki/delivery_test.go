package loki

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/client_golang/prometheus"
	fh "github.com/valyala/fasthttp"

	"github.com/peak-scale/observability-tenancy/internal/config"
)

// Loki's zero-copy protobuf decoder aliases the Snappy buffer for log lines and
// metadata. Concurrent batches and queued tenants must retain those bytes until
// delivery finishes, even as other batches return their buffers to the pool.
func TestConcurrentDeliveryPreservesLokiBufferOwnership(t *testing.T) {
	var received sync.Map
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		pr, err := unmarshal(body)
		if err != nil {
			t.Error(err)
			return
		}
		for _, stream := range pr.Streams {
			for _, entry := range stream.Entries {
				parts := strings.Split(entry.Line, ":")
				if len(parts) != 2 {
					t.Errorf("corrupt line %q", entry.Line)
					continue
				}
				id, err := strconv.Atoi(parts[1])
				if err != nil {
					t.Error(err)
					continue
				}
				if r.Header.Get("X-Scope-OrgID") != fmt.Sprintf("ns-%d", id%5) {
					t.Errorf("misrouted line %q", entry.Line)
				}
				if len(entry.StructuredMetadata) != 1 || entry.StructuredMetadata[0].Value != parts[0] || len(entry.Parsed) != 1 || entry.Parsed[0].Value != parts[1] {
					t.Errorf("corrupt metadata for %q: %+v", entry.Line, entry)
				}
				if _, loaded := received.LoadOrStore(entry.Line, true); loaded {
					t.Errorf("duplicate line %q", entry.Line)
				}
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()
	base, _ := batchFixture(0, 5)
	base.Config.Backend = &config.Backend{URL: backend.URL}
	base.Config.MaxConnsPerHost = 2
	base.Config.Timeout = 10 * time.Second
	base.Config.HTTPErrorCode = 429
	base.Config.Tenant.SetHeader = true
	base.Config.Tenant.Header = "X-Scope-OrgID"
	m := base.Metrics
	m.MetricTimeseriesBatchesReceived = prometheus.NewCounter(prometheus.CounterOpts{Name: "batches"})
	m.MetricTimeseriesBatchesReceivedBytes = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "bytes"})
	m.MetricTimeseriesRequests = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "requests"}, []string{"tenant"})
	m.MetricTimeseriesRequestErrors = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "errors"}, []string{"tenant"})
	m.MetricTimeseriesRequestDurationSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "duration"}, []string{"code", "tenant"})
	h := NewLokiProcessor(base.Log, base.Config, base.Store, m)
	defer h.Cli.CloseIdleConnections()
	var wg sync.WaitGroup
	for batch := 0; batch < 16; batch++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, pr := batchFixture(50, 5)
			for i := range pr.Streams {
				pr.Streams[i].Entries[0].Line = fmt.Sprintf("%02d:%03d", batch, i)
				pr.Streams[i].Entries[0].StructuredMetadata = push.LabelsAdapter{{Name: "request", Value: fmt.Sprintf("%02d", batch)}}
				pr.Streams[i].Entries[0].Parsed = push.LabelsAdapter{{Name: "stream", Value: fmt.Sprintf("%03d", i)}}
			}
			body, err := marshal(pr)
			if err != nil {
				t.Error(err)
				return
			}
			ctx := &fh.RequestCtx{}
			ctx.Request.Header.SetMethod(fh.MethodPost)
			ctx.Request.SetRequestURI("http://proxy/push")
			ctx.Request.SetBody(body)
			h.Srv.Handler(ctx)
			if ctx.Response.StatusCode() != 200 {
				t.Errorf("batch %d: status=%d body=%q", batch, ctx.Response.StatusCode(), ctx.Response.Body())
			}
		}()
	}
	wg.Wait()
	total := 0
	received.Range(func(_, _ any) bool { total++; return true })
	if total != 800 {
		t.Fatalf("delivered %d entries, want 800", total)
	}
}
