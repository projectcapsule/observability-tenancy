// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package otlpproxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	_ "google.golang.org/grpc/encoding/gzip"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	kubetesting "k8s.io/client-go/testing"

	"github.com/peak-scale/observability-tenancy/internal/meta"
	"github.com/peak-scale/observability-tenancy/internal/writeauth"
)

const traceMethod = "/opentelemetry.proto.collector.trace.v1.TraceService/Export"

func testConfig() Config {
	var c Config
	c.RegisterFlags(flag.NewFlagSet("test", flag.ContinueOnError))
	return c
}

func testResolver(t *testing.T) (*writeauth.Authorizer, *fake.Clientset, *atomic.Bool) {
	t.Helper()
	api := fake.NewClientset(
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "apps", Labels: map[string]string{"observability.addons.projectcapsule.dev/enabled": "true", meta.LabelOrg: "team-a"}}},
		&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "sender", Namespace: "apps", UID: "sa-uid", Labels: map[string]string{"observability.addons.projectcapsule.dev/write": "true", meta.LabelOrg: "forged"}}},
	)
	valid := &atomic.Bool{}
	valid.Store(true)
	api.PrependReactor("create", "tokenreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		review := action.(kubetesting.CreateAction).GetObject().(*authenticationv1.TokenReview)
		if len(review.Spec.Audiences) != 1 || review.Spec.Audiences[0] != "observability-write" {
			t.Error("TokenReview lost the required audience")
		}
		return true, &authenticationv1.TokenReview{Status: authenticationv1.TokenReviewStatus{
			Authenticated: valid.Load() && review.Spec.Token == "good", Audiences: []string{"observability-write"},
			User: authenticationv1.UserInfo{Username: "system:serviceaccount:apps:sender", UID: "sa-uid"},
		}}, nil
	})
	c := testConfig()
	resolver, err := writeauth.NewForSelectors(c.ServiceAccountAuth(), c.NamespaceSelector, api)
	if err != nil {
		t.Fatal(err)
	}
	return resolver, api, valid
}

func serveProxy(t *testing.T, c Config, resolver Resolver) *httptest.Server {
	t.Helper()
	h, err := NewHandler(c, resolver, logr.Discard(), prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.CloseIdleConnections)
	s := httptest.NewUnstartedServer(h)
	s.Config = NewServer(c, h)
	s.Start()
	t.Cleanup(s.Close)
	return s
}

func post(t *testing.T, address, path, token, contentType string, data []byte) *http.Response {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, address+path, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	r.Header.Set("Content-Type", contentType)
	r.Header.Set("X-Scope-OrgID", "forged|scope")
	r.Header.Add("X-Scope-OrgID", "another-forgery")
	r.Header.Set("Cookie", "session=private")
	r.Header.Set("Connection", "X-Scope-OrgID")
	response, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = response.Body.Close() })
	return response
}

func TestHTTPRoutesKeepPayloadsAndUseOnlyTheLiveNamespaceOrg(t *testing.T) {
	resolver, api, valid := testResolver(t)
	var calls atomic.Int32
	var expectedOrg atomic.Value
	expectedOrg.Store("team-a")
	payload := []byte{0x0a, 0x02, 0xff, 0x00}
	partial := []byte(`{"partialSuccess":{"rejectedSpans":"1","errorMessage":"example"}}`)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if !strings.HasPrefix(r.URL.Path, "/otlp/v1/") || r.Header.Get(tenantHeader) != expectedOrg.Load() {
			t.Errorf("wrong route or org: %s %v", r.URL.Path, r.Header.Values(tenantHeader))
		}
		if len(r.Header.Values(tenantHeader)) != 1 || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("caller scope or credentials reached backend")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(body, payload) {
			t.Error("opaque request bytes changed")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(partial)
	}))
	defer backend.Close()
	c := testConfig()
	c.Traces.HTTP, c.Metrics.HTTP, c.Logs.HTTP = backend.URL+"/otlp", backend.URL+"/otlp", backend.URL+"/otlp"
	proxy := serveProxy(t, c, resolver)
	for _, signal := range []string{"traces", "metrics", "logs"} {
		response := post(t, proxy.URL, "/v1/"+signal, "good", "application/x-protobuf", payload)
		body, _ := io.ReadAll(response.Body)
		if response.StatusCode != 200 || !bytes.Equal(body, partial) {
			t.Fatalf("response changed: %d %s", response.StatusCode, body)
		}
	}
	namespace, _ := api.CoreV1().Namespaces().Get(t.Context(), "apps", metav1.GetOptions{})
	namespace.Labels[meta.LabelOrg] = "team-b"
	_, _ = api.CoreV1().Namespaces().Update(t.Context(), namespace, metav1.UpdateOptions{})
	expectedOrg.Store("team-b")
	if response := post(t, proxy.URL, "/v1/traces", "good", "application/x-protobuf", payload); response.StatusCode != 200 {
		t.Fatal("live mapping change was not applied")
	}
	valid.Store(false)
	before := calls.Load()
	if response := post(t, proxy.URL, "/v1/traces", "good", "application/x-protobuf", payload); response.StatusCode != 401 || calls.Load() != before {
		t.Fatal("revoked token still forwarded")
	}
}

func TestDeniedAndOversizedHTTPRequestsNeverReachBackend(t *testing.T) {
	for _, tc := range []struct {
		name, path, token, contentType string
		size                           int64
		change                         func(*fake.Clientset)
		want                           int
	}{
		{name: "missing token", path: "/v1/traces", contentType: "application/json", want: 401},
		{name: "bad token", path: "/v1/traces", token: "bad", contentType: "application/json", want: 401},
		{name: "unconfigured signal", path: "/v1/logs", token: "good", contentType: "application/json", want: 404},
		{name: "query is not ingestion", path: "/api/search", token: "good", contentType: "application/json", want: 404},
		{name: "encoded path", path: "/v1/%74races", token: "good", contentType: "application/json", want: 404},
		{name: "query suffix", path: "/v1/traces?org=other", token: "good", contentType: "application/json", want: 404},
		{name: "wrong protocol", path: "/v1/traces", token: "good", contentType: "text/plain", want: 415},
		{name: "wire body limit", path: "/v1/traces", token: "good", contentType: "application/json", size: 1, want: 413},
		{name: "account not opted in", path: "/v1/traces", token: "good", contentType: "application/json", want: 403, change: func(api *fake.Clientset) {
			account, _ := api.CoreV1().ServiceAccounts("apps").Get(context.Background(), "sender", metav1.GetOptions{})
			account.Labels = nil
			_, _ = api.CoreV1().ServiceAccounts("apps").Update(context.Background(), account, metav1.UpdateOptions{})
		}},
		{name: "namespace not mapped", path: "/v1/traces", token: "good", contentType: "application/json", want: 403, change: func(api *fake.Clientset) {
			ns, _ := api.CoreV1().Namespaces().Get(context.Background(), "apps", metav1.GetOptions{})
			delete(ns.Labels, meta.LabelOrg)
			_, _ = api.CoreV1().Namespaces().Update(context.Background(), ns, metav1.UpdateOptions{})
		}},
		{name: "API unavailable", path: "/v1/traces", token: "good", contentType: "application/json", want: 503, change: func(api *fake.Clientset) {
			api.PrependReactor("get", "namespaces", func(kubetesting.Action) (bool, runtime.Object, error) { return true, nil, errors.New("offline") })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolver, api, _ := testResolver(t)
			if tc.change != nil {
				tc.change(api)
			}
			var calls atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
			defer backend.Close()
			c := testConfig()
			c.Traces.HTTP = backend.URL
			if tc.size > 0 {
				c.MaxBodyBytes = tc.size
			}
			proxy := serveProxy(t, c, resolver)
			response := post(t, proxy.URL, tc.path, tc.token, tc.contentType, []byte(`{}`))
			if response.StatusCode != tc.want || calls.Load() != 0 {
				t.Fatalf("status=%d calls=%d", response.StatusCode, calls.Load())
			}
		})
	}
}

func grpcBackend(t *testing.T, serve func(grpc.ServerStream) error) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.UnknownServiceHandler(func(_ any, stream grpc.ServerStream) error { return serve(stream) }))
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	return "http://" + listener.Addr().String()
}

func grpcClient(t *testing.T, address string) *grpc.ClientConn {
	t.Helper()
	client, err := grpc.NewClient(strings.TrimPrefix(address, "http://"), grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithDisableRetry())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func writerContext(ctx context.Context) context.Context {
	return metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", "Bearer good", "x-scope-orgid", "forged", "cookie", "private"))
}

func TestNativeGRPCPreservesMessagesHeadersTrailersAndBackendErrors(t *testing.T) {
	backend := grpcBackend(t, func(stream grpc.ServerStream) error {
		md, _ := metadata.FromIncomingContext(stream.Context())
		if len(md.Get("x-scope-orgid")) != 1 || md.Get("x-scope-orgid")[0] != "team-a" || len(md.Get("authorization")) != 0 || len(md.Get("cookie")) != 0 {
			t.Errorf("untrusted gRPC metadata: %v", md)
		}
		var request wrapperspb.StringValue
		if err := stream.RecvMsg(&request); err != nil {
			return err
		}
		_ = stream.SendHeader(metadata.Pairs("backend-header", "preserved"))
		stream.SetTrailer(metadata.Pairs("backend-trailer", "preserved"))
		if request.Value == "reject" {
			return status.Error(codes.InvalidArgument, "backend rejected payload")
		}
		return stream.SendMsg(wrapperspb.String("ack:" + request.Value))
	})
	resolver, _, _ := testResolver(t)
	c := testConfig()
	c.Traces.GRPC, c.Metrics.GRPC, c.Logs.GRPC = backend, backend, backend
	proxy := serveProxy(t, c, resolver)
	client := grpcClient(t, proxy.URL)
	for _, method := range []string{traceMethod, "/opentelemetry.proto.collector.metrics.v1.MetricsService/Export", "/opentelemetry.proto.collector.logs.v1.LogsService/Export"} {
		var reply wrapperspb.StringValue
		var headers, trailers metadata.MD
		err := client.Invoke(writerContext(t.Context()), method, wrapperspb.String("opaque bytes"), &reply, grpc.Header(&headers), grpc.Trailer(&trailers), grpc.UseCompressor("gzip"))
		if err != nil || reply.Value != "ack:opaque bytes" || len(headers.Get("backend-header")) != 1 || len(trailers.Get("backend-trailer")) != 1 {
			t.Fatalf("gRPC forwarding: %q %v %v %v", reply.Value, err, headers, trailers)
		}
	}
	err := client.Invoke(writerContext(t.Context()), traceMethod, wrapperspb.String("reject"), new(wrapperspb.StringValue))
	if status.Code(err) != codes.InvalidArgument || status.Convert(err).Message() != "backend rejected payload" {
		t.Fatalf("backend gRPC status changed: %v", err)
	}
	err = client.Invoke(t.Context(), traceMethod, wrapperspb.String("no token"), new(wrapperspb.StringValue))
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("missing token: %v", err)
	}
	err = client.Invoke(writerContext(t.Context()), "/admin.Service/Delete", wrapperspb.String("no"), new(wrapperspb.StringValue))
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("unlisted method: %v", err)
	}
}

func TestGRPCCancellationAndOverload(t *testing.T) {
	entered := make(chan struct{}, 1)
	canceled := make(chan struct{}, 1)
	backend := grpcBackend(t, func(stream grpc.ServerStream) error {
		var request wrapperspb.StringValue
		if err := stream.RecvMsg(&request); err != nil {
			return err
		}
		entered <- struct{}{}
		<-stream.Context().Done()
		canceled <- struct{}{}
		return stream.Context().Err()
	})
	resolver, _, _ := testResolver(t)
	c := testConfig()
	c.Traces.GRPC = backend
	c.MaxConcurrentRequests = 1
	proxy := serveProxy(t, c, resolver)
	client := grpcClient(t, proxy.URL)
	ctx, cancel := context.WithCancel(writerContext(t.Context()))
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- client.Invoke(ctx, traceMethod, wrapperspb.String("block"), new(wrapperspb.StringValue))
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("backend did not receive gRPC request")
	}
	err := client.Invoke(writerContext(t.Context()), traceMethod, wrapperspb.String("overload"), new(wrapperspb.StringValue))
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("overload status: %v", err)
	}
	details := status.Convert(err).Details()
	if len(details) != 1 {
		t.Fatalf("missing retry information: %v", details)
	}
	if _, ok := details[0].(*errdetails.RetryInfo); !ok {
		t.Fatalf("wrong retry information: %T", details[0])
	}
	cancel()
	select {
	case err := <-done:
		if status.Code(err) != codes.Canceled {
			t.Fatalf("cancellation: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("client cancellation did not finish")
	}
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("upstream did not observe cancellation")
	}
}

func TestUpstreamTLSRequiresTrustAndSupportsAnAdditionalCA(t *testing.T) {
	backend := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	defer backend.Close()
	resolver, _, _ := testResolver(t)
	c := testConfig()
	c.Traces.HTTP = backend.URL
	proxy := serveProxy(t, c, resolver)
	if response := post(t, proxy.URL, "/v1/traces", "good", "application/json", []byte(`{}`)); response.StatusCode != 502 {
		t.Fatal("untrusted upstream certificate was accepted")
	}
	cert, err := x509.ParseCertificate(backend.TLS.Certificates[0].Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	c.UpstreamCAFile = ca
	trusted := serveProxy(t, c, resolver)
	if response := post(t, trusted.URL, "/v1/traces", "good", "application/json", []byte(`{}`)); response.StatusCode != 200 {
		t.Fatalf("additional CA failed: %d", response.StatusCode)
	}
}

func TestHTTPDenialUsesTheClientsProtobufEncoding(t *testing.T) {
	resolver, _, _ := testResolver(t)
	c := testConfig()
	c.Traces.HTTP = "http://127.0.0.1:1"
	proxy := serveProxy(t, c, resolver)
	response := post(t, proxy.URL, "/v1/traces", "bad", "application/x-protobuf", []byte{0x00})
	data, _ := io.ReadAll(response.Body)
	var failure statuspb.Status
	if response.StatusCode != 401 || response.Header.Get("Content-Type") != "application/x-protobuf" || proto.Unmarshal(data, &failure) != nil || failure.Code != int32(codes.Unauthenticated) {
		t.Fatalf("wrong OTLP error encoding: %d %v", response.StatusCode, failure)
	}
}

func TestNativeGRPCWithVerifiedTLSOnBothConnections(t *testing.T) {
	backendRPC := grpc.NewServer(grpc.UnknownServiceHandler(func(_ any, stream grpc.ServerStream) error {
		var request wrapperspb.StringValue
		if err := stream.RecvMsg(&request); err != nil {
			return err
		}
		return stream.SendMsg(wrapperspb.String("tls:" + request.Value))
	}))
	defer backendRPC.Stop()
	backend := httptest.NewUnstartedServer(backendRPC)
	backend.EnableHTTP2 = true
	backend.StartTLS()
	defer backend.Close()
	ca := filepath.Join(t.TempDir(), "backend-ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: backend.TLS.Certificates[0].Certificate[0]}), 0600); err != nil {
		t.Fatal(err)
	}
	resolver, _, _ := testResolver(t)
	c := testConfig()
	c.Traces.GRPC = backend.URL
	c.UpstreamCAFile = ca
	h, err := NewHandler(c, resolver, logr.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseIdleConnections()
	proxy := httptest.NewUnstartedServer(h)
	proxy.Config = NewServer(c, h)
	proxy.EnableHTTP2 = true
	proxy.StartTLS()
	defer proxy.Close()
	pool := x509.NewCertPool()
	certificate, err := x509.ParseCertificate(proxy.TLS.Certificates[0].Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	pool.AddCert(certificate)
	client, err := grpc.NewClient(proxy.Listener.Addr().String(), grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12})), grpc.WithDisableRetry())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var reply wrapperspb.StringValue
	if err := client.Invoke(writerContext(t.Context()), traceMethod, wrapperspb.String("opaque"), &reply); err != nil || reply.Value != "tls:opaque" {
		t.Fatalf("native gRPC over verified TLS: %v %q", err, reply.Value)
	}
}

func TestGRPCWireLimitPreventsBackendDelivery(t *testing.T) {
	var calls atomic.Int32
	backend := grpcBackend(t, func(stream grpc.ServerStream) error { calls.Add(1); return nil })
	resolver, _, _ := testResolver(t)
	c := testConfig()
	c.Traces.GRPC = backend
	c.MaxBodyBytes = 64
	proxy := serveProxy(t, c, resolver)
	client := grpcClient(t, proxy.URL)
	err := client.Invoke(writerContext(t.Context()), traceMethod, wrapperspb.String(strings.Repeat("x", 128)), new(wrapperspb.StringValue))
	if status.Code(err) != codes.ResourceExhausted || calls.Load() != 0 {
		t.Fatalf("oversized gRPC request: %v calls=%d", err, calls.Load())
	}
}

func TestOTLPLegacyNamespaceAnnotationCompatibility(t *testing.T) {
	for _, tc := range []struct {
		name, label, annotation string
		want                    int
	}{
		{name: "annotation only", annotation: "team-a", want: 200},
		{name: "legacy long ID", annotation: strings.Repeat("a", 80), want: 200},
		{name: "matching label and annotation", label: "team-a", annotation: "team-a", want: 200},
		{name: "conflicting metadata", label: "team-a", annotation: "team-b", want: 403},
		{name: "invalid annotation", annotation: "team-a|team-b", want: 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolver, api, _ := testResolver(t)
			ns, _ := api.CoreV1().Namespaces().Get(t.Context(), "apps", metav1.GetOptions{})
			delete(ns.Labels, meta.LabelOrg)
			if tc.label != "" {
				ns.Labels[meta.LabelOrg] = tc.label
			}
			ns.Annotations = map[string]string{meta.LabelOrg: tc.annotation}
			_, _ = api.CoreV1().Namespaces().Update(t.Context(), ns, metav1.UpdateOptions{})
			var calls atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get(tenantHeader) != tc.annotation {
					t.Error("annotation org was not enforced")
				}
				w.WriteHeader(200)
			}))
			defer backend.Close()
			c := testConfig()
			c.Traces.HTTP = backend.URL
			proxy := serveProxy(t, c, resolver)
			response := post(t, proxy.URL, "/v1/traces", "good", "application/json", []byte(`{}`))
			if response.StatusCode != tc.want || (tc.want != 200 && calls.Load() != 0) {
				t.Fatalf("status=%d calls=%d", response.StatusCode, calls.Load())
			}
		})
	}
}
