package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/golang/snappy"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	fh "github.com/valyala/fasthttp"

	"github.com/peak-scale/observability-tenancy/internal/config"
	"github.com/peak-scale/observability-tenancy/internal/metrics"
)

type testPayload []byte

func (p testPayload) Size() int                                    { return len(p) }
func (p testPayload) MarshalToSizedBuffer(dst []byte) (int, error) { return copy(dst, p), nil }

type countedPayload struct {
	count *atomic.Int32
	testPayload
}

type failedPayload struct{ testPayload }

func (p failedPayload) MarshalToSizedBuffer([]byte) (int, error) {
	return 0, errors.New("invalid protobuf")
}

func (p countedPayload) MarshalToSizedBuffer(dst []byte) (int, error) {
	p.count.Add(1)
	return p.testPayload.MarshalToSizedBuffer(dst)
}

func testMetrics() *metrics.ProxyRecorder {
	return &metrics.ProxyRecorder{
		MetricTimeseriesBatchesReceived:        prometheus.NewCounter(prometheus.CounterOpts{Name: "batches"}),
		MetricTimeseriesBatchesReceivedBytes:   prometheus.NewHistogram(prometheus.HistogramOpts{Name: "bytes"}),
		MetricTimeseriesRequests:               prometheus.NewCounterVec(prometheus.CounterOpts{Name: "requests"}, []string{"tenant"}),
		MetricTimeseriesRequestErrors:          prometheus.NewCounterVec(prometheus.CounterOpts{Name: "errors"}, []string{"tenant"}),
		MetricTimeseriesRequestDurationSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "duration"}, []string{"code", "tenant"}),
	}
}

func testHandler(t *testing.T, backend string, connections int) *Handler {
	t.Helper()
	h := NewHandler(logr.Discard(), config.Config{
		Backend: &config.Backend{URL: backend},
		Tenant:  &config.TenantConfig{SetHeader: true, Header: "X-Scope-OrgID"},
		Timeout: 5 * time.Second, HTTPErrorCode: 429, MaxConnsPerHost: connections,
	}, nil, testMetrics(), "test", nil, nil)
	t.Cleanup(h.Cli.CloseIdleConnections)
	return h
}

func TestDispatchOwnsResponseAndPreservesPayload(t *testing.T) {
	old := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(old)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		decoded, err := snappy.Decode(nil, body)
		if err != nil || string(decoded) != "payload" {
			t.Errorf("forwarded payload = %q, error = %v", decoded, err)
		}
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, r.Header.Get("X-Scope-OrgID"))
	}))
	defer backend.Close()
	h := testHandler(t, backend.URL, 1)
	var results []DispatchResult
	for i := 0; i < 20; i++ {
		tenant := fmt.Sprintf("tenant-%02d", i)
		results = append(results, h.dispatch(context.Background(), "", "", []TenantRequest{{Tenant: tenant, Payload: testPayload("payload")}})...)
	}
	for _, result := range results {
		if result.Error != nil || result.Code != 400 || string(result.Body) != result.Tenant || result.Duration <= 0 {
			t.Fatalf("invalid or overwritten result: %+v", result)
		}
	}
}

func TestDispatchBoundsSerializationAcrossBatches(t *testing.T) {
	var serialized, active, maximum atomic.Int32
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := active.Add(1)
		defer active.Add(-1)
		for previous := maximum.Load(); n > previous; previous = maximum.Load() {
			if maximum.CompareAndSwap(previous, n) {
				break
			}
		}
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		w.WriteHeader(http.StatusNoContent)
	}))
	defer backend.Close()
	defer unblock()
	h := testHandler(t, backend.URL, 2)
	var wg sync.WaitGroup
	for batch := 0; batch < 8; batch++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			requests := make([]TenantRequest, 10)
			for i := range requests {
				requests[i] = TenantRequest{Tenant: fmt.Sprint(i), Payload: countedPayload{&serialized, testPayload("body")}}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			for _, result := range h.dispatch(ctx, "", "", requests) {
				if result.Error != nil || result.Code != 204 {
					t.Errorf("dispatch failed: %+v", result)
				}
			}
		}()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("backend did not receive two requests")
		}
	}
	if got := serialized.Load(); got != 2 {
		t.Errorf("serialized %d requests while only two have capacity", got)
	}
	unblock()
	wg.Wait()
	if maximum.Load() != 2 || serialized.Load() != 80 {
		t.Fatalf("maximum concurrency=%d, serialized=%d", maximum.Load(), serialized.Load())
	}
}

func TestDispatchQueueDeadlineAndTransportError(t *testing.T) {
	h := testHandler(t, "http://backend.invalid", 1)
	h.dispatchSlots <- struct{}{}
	var serialized atomic.Int32
	requests := []TenantRequest{{Tenant: "one", Payload: countedPayload{&serialized, nil}}, {Tenant: "two", Payload: testPayload("body")}}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	results := h.dispatch(ctx, "", "", requests)
	<-h.dispatchSlots
	for i, result := range results {
		if result.Tenant != requests[i].Tenant || !errors.Is(result.Error, context.DeadlineExceeded) {
			t.Fatalf("queue result = %+v", result)
		}
	}
	if serialized.Load() != 0 {
		t.Fatal("serialized an expired queued request")
	}
	h.Cli.Dial = func(string) (net.Conn, error) { return nil, errors.New("connection failed") }
	result := h.dispatch(context.Background(), "", "", requests[:1])[0]
	if result.Tenant != "one" || result.Error == nil || result.Duration <= 0 {
		t.Fatalf("transport result = %+v", result)
	}
}

func TestSerializationFailuresDoNotSendOrLeakCapacity(t *testing.T) {
	h := testHandler(t, "http://backend.invalid", 1)
	h.Config.MaxDecodedBodySize = 8
	var dialed atomic.Int32
	h.Cli.Dial = func(string) (net.Conn, error) { dialed.Add(1); return nil, errors.New("offline") }
	for _, payload := range []Marshaler{failedPayload{testPayload("bad")}, testPayload("oversized")} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		result := h.dispatch(ctx, "", "", []TenantRequest{{Tenant: "tenant", Payload: payload}})[0]
		cancel()
		if result.Error == nil || result.Tenant != "tenant" || len(h.dispatchSlots) != 0 {
			t.Fatalf("invalid failure result or leaked capacity: %+v", result)
		}
	}
	if dialed.Load() != 0 {
		t.Fatal("attempted delivery after serialization failure")
	}
	h.process = func(*Handler, *fh.Request, []byte) ([]TenantRequest, error) {
		return []TenantRequest{{Tenant: "tenant", Payload: testPayload("body")}}, nil
	}
	ctx := pushContext(snappy.Encode(nil, []byte("input")))
	h.handle(ctx)
	if ctx.Response.StatusCode() != 429 || dialed.Load() == 0 || h.inFlightBytes.Load() != 0 || len(h.dispatchSlots) != 0 {
		t.Fatal("transport failure did not release its resources")
	}
}

func pushContext(body []byte) *fh.RequestCtx {
	ctx := &fh.RequestCtx{}
	ctx.Request.Header.SetMethod(fh.MethodPost)
	ctx.Request.SetRequestURI("http://proxy/push")
	ctx.Request.SetBody(body)
	return ctx
}

func TestBodyLimitsAndBudgetRelease(t *testing.T) {
	h := testHandler(t, "http://backend.invalid", 1)
	h.Config.MaxDecodedBodySize = 16
	var processed atomic.Int32
	h.process = func(*Handler, *fh.Request, []byte) ([]TenantRequest, error) {
		processed.Add(1)
		return nil, errors.New("invalid protobuf")
	}
	for _, tc := range []struct {
		name string
		body []byte
		want int
	}{
		{"decoded limit", snappy.Encode(nil, bytes.Repeat([]byte{'x'}, 17)), 413},
		{"invalid snappy", []byte{0xff}, 429},
		{"invalid protobuf", snappy.Encode(nil, []byte("bad")), 429},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := pushContext(tc.body)
			h.handle(ctx)
			if ctx.Response.StatusCode() != tc.want {
				t.Fatalf("status=%d, want %d", ctx.Response.StatusCode(), tc.want)
			}
			if h.inFlightBytes.Load() != 0 {
				t.Fatal("request leaked its byte reservation")
			}
		})
	}
	if processed.Load() != 1 {
		t.Fatal("oversized or malformed payload reached protobuf processing")
	}

	entered, release := make(chan struct{}), make(chan struct{})
	h.process = func(*Handler, *fh.Request, []byte) ([]TenantRequest, error) {
		close(entered)
		<-release
		return nil, nil
	}
	body := snappy.Encode(nil, []byte("input"))
	h.Config.MaxInFlightBytes = int64(len(body) + len("input"))
	first := pushContext(body)
	done := make(chan struct{})
	go func() { defer close(done); h.handle(first) }()
	<-entered
	second := pushContext(body)
	h.handle(second)
	if second.Response.StatusCode() != 429 {
		t.Errorf("busy status=%d", second.Response.StatusCode())
	}
	close(release)
	<-done
	if first.Response.StatusCode() != 200 || h.inFlightBytes.Load() != 0 {
		t.Fatal("request failed or retained byte budget")
	}
}

func TestAcceptAllKeepsDeliveryMetrics(t *testing.T) {
	h := testHandler(t, "http://backend.invalid", 1)
	h.Config.Tenant.AcceptAll = true
	ctx := &fh.RequestCtx{}
	h.respond(ctx, "", []DispatchResult{{Tenant: "one", Code: 503}, {Tenant: "two", Error: errors.New("timeout")}})
	if ctx.Response.StatusCode() != 200 {
		t.Fatalf("acceptAll status=%d", ctx.Response.StatusCode())
	}
	for _, tenant := range []string{"one", "two"} {
		if testutil.ToFloat64(h.Metrics.MetricTimeseriesRequests.WithLabelValues(tenant)) != 1 || testutil.ToFloat64(h.Metrics.MetricTimeseriesRequestErrors.WithLabelValues(tenant)) != 1 {
			t.Fatalf("missing outcome metrics for %s", tenant)
		}
	}
}
