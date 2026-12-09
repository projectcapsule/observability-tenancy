// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package otlpproxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc/codes"

	"github.com/peak-scale/observability-tenancy/internal/meta"
	"github.com/peak-scale/observability-tenancy/internal/writeauth"
)

const tenantHeader = "X-Scope-Orgid"

type Resolver interface {
	Resolve(ctx context.Context, headers []string) (string, error)
}

type orgKey struct{}

type route struct {
	signal string
	grpc   bool
	proxy  *httputil.ReverseProxy
}

type Handler struct {
	config     Config
	resolver   Resolver
	routes     map[string]route
	slots      chan struct{}
	requests   *prometheus.CounterVec
	transports []*http.Transport
}

func NewHandler(c Config, resolver Resolver, log logr.Logger, registerer prometheus.Registerer) (*Handler, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}

	if resolver == nil {
		return nil, errors.New("ServiceAccount org resolver is required")
	}

	defaultTransport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, errors.New("default HTTP transport must support cloning")
	}

	tlsConfig, err := upstreamTLS(c.UpstreamCAFile)
	if err != nil {
		return nil, err
	}

	h := &Handler{config: c, resolver: resolver, routes: map[string]route{}, slots: make(chan struct{}, c.MaxConcurrentRequests)}

	h.requests = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "otlp_proxy_requests_total", Help: "OTLP ingress decisions by bounded signal, transport and outcome."}, []string{"signal", "transport", "outcome"})
	if registerer != nil {
		if err := registerer.Register(h.requests); err != nil {
			return nil, err
		}
	}

	for _, signal := range []struct {
		name, service string
		endpoint      Endpoint
	}{
		{signalTraces, "trace", c.Traces}, {signalMetrics, signalMetrics, c.Metrics}, {signalLogs, signalLogs, c.Logs},
	} {
		for _, grpc := range []bool{false, true} {
			address := signal.endpoint.HTTP

			path := "/v1/" + signal.name
			if grpc {
				address = signal.endpoint.GRPC
				service := strings.ToUpper(signal.service[:1]) + signal.service[1:]
				path = "/opentelemetry.proto.collector." + signal.service + ".v1." + service + "Service/Export"
			}

			if address == "" {
				continue
			}

			upstream, _ := url.Parse(address) // Validate checked each configured URL.
			transport := defaultTransport.Clone()
			transport.TLSClientConfig = tlsConfig.Clone()
			transport.MaxIdleConns = c.MaxConcurrentRequests * 2
			transport.MaxIdleConnsPerHost = c.MaxConcurrentRequests
			transport.MaxConnsPerHost = c.MaxConcurrentRequests
			transport.ResponseHeaderTimeout = c.RequestTimeout
			transport.DisableCompression = true
			transport.Proxy = nil // Credentials and tenant traffic go only to the configured backend.

			transport.Protocols = protocols(!grpc)
			if grpc {
				transport.Protocols.SetUnencryptedHTTP2(true)
			}

			h.transports = append(h.transports, transport)
			h.routes[path] = route{signal: signal.name, grpc: grpc, proxy: reverseProxy(upstream, transport, log, func() { h.count(route{signal: signal.name, grpc: grpc}, "upstream_error") })}
		}
	}

	return h, nil
}

func upstreamTLS(caFile string) (*tls.Config, error) {
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile == "" {
		return config, nil
	}

	data, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("read upstream CA: %w", err)
	}

	pool, err := x509.SystemCertPool()
	if err != nil {
		return nil, fmt.Errorf("load system CAs: %w", err)
	}

	if !pool.AppendCertsFromPEM(data) {
		return nil, errors.New("upstream CA file contains no PEM certificates")
	}

	config.RootCAs = pool

	return config, nil
}

func reverseProxy(upstream *url.URL, transport http.RoundTripper, log logr.Logger, onError func()) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{Transport: transport, FlushInterval: -1, Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(upstream)
		r.SetXForwarded()

		for _, header := range []string{"Authorization", "Cookie", "Proxy-Authorization", "X-ID-Token", "X-Forwarded-User", "X-Forwarded-Groups", "X-Grafana-User"} {
			r.Out.Header.Del(header)
		}

		org, _ := r.In.Context().Value(orgKey{}).(string)
		r.Out.Header.Set(tenantHeader, org)
	}, ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
		code, httpCode := codes.Unavailable, http.StatusBadGateway
		if errors.Is(r.Context().Err(), context.DeadlineExceeded) {
			code, httpCode = codes.DeadlineExceeded, http.StatusGatewayTimeout
		}

		if errors.Is(r.Context().Err(), context.Canceled) {
			code, httpCode = codes.Canceled, 499
		}

		onError()
		log.Error(err, "OTLP upstream request failed")
		writeError(w, r, httpCode, code, "upstream request failed")
	}}
}

func protocols(http1 bool) *http.Protocols {
	p := new(http.Protocols)
	p.SetHTTP1(http1)
	p.SetHTTP2(true)

	return p
}

func NewServer(c Config, handler http.Handler) *http.Server {
	p := protocols(true)
	p.SetUnencryptedHTTP2(true)

	return &http.Server{Addr: c.ListenAddress, Handler: handler, Protocols: p, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: c.RequestTimeout, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32 << 10}
}

func (h *Handler) CloseIdleConnections() {
	for _, transport := range h.transports {
		transport.CloseIdleConnections()
	}
}

// ServeHTTP establishes the org before buffering or forwarding an opaque request.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	grpc := strings.HasPrefix(contentType, contentTypeGRPC)

	route, found := h.routes[r.URL.Path]
	if !found || route.grpc != grpc || r.URL.RawPath != "" || r.URL.RawQuery != "" {
		writeError(w, r, http.StatusNotFound, codes.Unimplemented, "OTLP signal/transport is disabled or path is not permitted")

		return
	}

	if r.Method != http.MethodPost || err != nil || (grpc && (r.ProtoMajor != 2 || (contentType != contentTypeGRPC && contentType != contentTypeGRPC+"+proto"))) || (!grpc && contentType != contentTypeProtobuf && contentType != contentTypeJSON) {
		h.reject(w, r, route, "protocol", http.StatusUnsupportedMediaType, codes.InvalidArgument, "require OTLP POST with the matching HTTP or gRPC content type")

		return
	}

	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		h.reject(w, r, route, "overload", http.StatusTooManyRequests, codes.ResourceExhausted, "gateway request capacity is exhausted")

		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), h.config.RequestTimeout)
	defer cancel()

	if deadline, ok := ctx.Deadline(); ok {
		_ = http.NewResponseController(w).SetReadDeadline(deadline)
	}

	org, err := h.resolver.Resolve(ctx, r.Header.Values("Authorization"))
	if err != nil || !meta.ValidOrganizationID(org) {
		code, httpCode := codes.PermissionDenied, http.StatusForbidden
		if errors.Is(err, writeauth.ErrUnauthenticated) {
			code, httpCode = codes.Unauthenticated, http.StatusUnauthorized
		}

		if errors.Is(err, writeauth.ErrUnavailable) {
			code, httpCode = codes.Unavailable, http.StatusServiceUnavailable
		}

		h.reject(w, r, route, "authorization", httpCode, code, "ServiceAccount is not authorized to ingest")

		return
	}

	if r.ContentLength > h.config.MaxBodyBytes {
		h.reject(w, r, route, "size", http.StatusRequestEntityTooLarge, codes.ResourceExhausted, "request body too large")

		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, h.config.MaxBodyBytes+1))
	if int64(len(body)) > h.config.MaxBodyBytes {
		h.reject(w, r, route, "size", http.StatusRequestEntityTooLarge, codes.ResourceExhausted, "request body too large")

		return
	}

	if err != nil {
		if ctx.Err() != nil || os.IsTimeout(err) {
			h.reject(w, r, route, "deadline", http.StatusGatewayTimeout, codes.DeadlineExceeded, "request deadline exceeded")

			return
		}

		h.reject(w, r, route, "body", http.StatusBadRequest, codes.InvalidArgument, "request body could not be read")

		return
	}

	r = r.WithContext(context.WithValue(ctx, orgKey{}, org))
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	r.Trailer = nil // Caller trailers cannot introduce credentials or a second org.

	h.count(route, "forwarded")
	route.proxy.ServeHTTP(w, r)
}

func (h *Handler) reject(w http.ResponseWriter, r *http.Request, route route, outcome string, httpCode int, code codes.Code, message string) {
	h.count(route, outcome)
	writeError(w, r, httpCode, code, message)
}

func (h *Handler) count(route route, outcome string) {
	transport := transportHTTP
	if route.grpc {
		transport = transportGRPC
	}

	h.requests.WithLabelValues(route.signal, transport, outcome).Inc()
}
