package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-logr/logr"
	"github.com/golang/snappy"
	"github.com/google/uuid"
	me "github.com/hashicorp/go-multierror"
	fh "github.com/valyala/fasthttp"
	authenticationv1 "k8s.io/api/authentication/v1"

	"github.com/peak-scale/observability-tenancy/internal/config"
	"github.com/peak-scale/observability-tenancy/internal/handlers/middleware"
	"github.com/peak-scale/observability-tenancy/internal/metrics"
	"github.com/peak-scale/observability-tenancy/internal/stores"
	"github.com/peak-scale/observability-tenancy/internal/writeauth"
)

type Handler struct {
	Config          config.Config
	Srv             *fh.Server
	Cli             *fh.Client
	Log             logr.Logger
	Store           *stores.NamespaceStore
	Metrics         *metrics.ProxyRecorder
	ServiceAccounts writeauth.Reviewer
	Auth            struct {
		EgressHeader []byte
	}
	Closing       uint32
	dispatchSlots chan struct{}
	inFlightBytes atomic.Int64
	// Process Payload
	process    func(*Handler, *fh.Request, []byte) ([]TenantRequest, error)
	headerFunc func(clientIP, reqID, tenant string, req *fh.Request)
}

// NewHandler initializes a proxy request processor.
func NewHandler(
	log logr.Logger,
	c config.Config,
	store *stores.NamespaceStore,
	metrics *metrics.ProxyRecorder,
	name string,
	processFunc func(*Handler, *fh.Request, []byte) ([]TenantRequest, error),
	headerFunc func(clientIP, reqID, tenant string, req *fh.Request),
) *Handler {
	c.SetResourceDefaults()

	p := &Handler{
		Config:        c,
		Log:           log,
		Store:         store,
		Metrics:       metrics,
		process:       processFunc,
		headerFunc:    headerFunc,
		dispatchSlots: make(chan struct{}, c.MaxConnsPerHost),
	}

	p.Srv = &fh.Server{
		Name:               name,
		Handler:            middleware.LoggerMiddleware(log)(p.handle),
		MaxRequestBodySize: 8 * 1024 * 1024,
		ReadTimeout:        c.Timeout,
		WriteTimeout:       c.Timeout,
		IdleTimeout:        60 * time.Second,
		Concurrency:        c.Concurrency,
	}

	p.Cli = &fh.Client{
		Name:               name,
		ReadTimeout:        c.Timeout,
		WriteTimeout:       c.Timeout,
		MaxConnWaitTimeout: 1 * time.Second,
		MaxConnsPerHost:    c.MaxConnsPerHost,
		MaxConnDuration:    c.MaxConnDuration,
		DialDualStack:      c.EnableIPv6,
	}

	if c.Backend.Auth.Username != "" {
		authString := []byte(fmt.Sprintf("%s:%s", c.Backend.Auth.Username, c.Backend.Auth.Password))
		p.Auth.EgressHeader = []byte("Basic " + base64.StdEncoding.EncodeToString(authString))
	}

	// For testing
	if c.PipeOut != nil {
		p.Cli.Dial = func(_ string) (net.Conn, error) {
			return c.PipeOut.Dial()
		}
	}

	return p
}

// Start implements the Runnable interface.
// It should block until the context is done (i.e. shutdown is triggered).
func (p *Handler) Start(ctx context.Context) error {
	p.Log.Info("starting", "name", p.Srv.Name, "addr", p.Config.Bind)

	// Run your processor (blocking call)
	if err := p.run(ctx); err != nil {
		return fmt.Errorf("failed to run processor: %w", err)
	}

	// Wait for shutdown signal via the context
	<-ctx.Done()

	// Perform any graceful shutdown/cleanup
	if err := p.close(); err != nil {
		return fmt.Errorf("failed to shutdown processor: %w", err)
	}

	return nil
}

func (p *Handler) Health() error {
	// If the processor is shutting down, return an error
	if atomic.LoadUint32(&p.Closing) == 1 {
		return fmt.Errorf("processor is shutting down")
	}

	// Here you can add additional health checks (e.g., backend reachability)
	return nil
}

// Handles all the requests.
func (p *Handler) handle(ctx *fh.RequestCtx) {
	if bytes.Equal(ctx.Path(), []byte("/alive")) {
		if atomic.LoadUint32(&p.Closing) == 1 {
			ctx.SetStatusCode(fh.StatusServiceUnavailable)
		}

		return
	}

	if !bytes.Equal(ctx.Method(), []byte("POST")) {
		p.Log.Error(
			fmt.Errorf("invalid HTTP method"),
			"Expecting POST",
			"method", string(ctx.Method()),
		)

		ctx.Error("Expecting POST", fh.StatusBadRequest)

		return
	}

	if !bytes.Equal(ctx.Path(), []byte("/push")) {
		p.Log.Error(
			fmt.Errorf("invalid request path"),
			"Expecting /push",
			"path", string(ctx.Path()),
		)

		ctx.SetStatusCode(fh.StatusNotFound)

		return
	}

	requestCtx, cancel := context.WithTimeout(context.Background(), p.Config.Timeout)
	defer cancel()

	var identity authenticationv1.UserInfo

	if p.Config.ServiceAccountAuth.Enabled {
		if p.ServiceAccounts == nil {
			p.rejectWriteAuth(ctx, writeauth.ErrUnavailable)

			return
		}

		headers := ctx.Request.Header.PeekAll("Authorization")

		values := make([]string, len(headers))
		for index, value := range headers {
			values[index] = string(value)
		}

		var err error

		identity, err = p.ServiceAccounts.Authenticate(requestCtx, values)
		if err != nil {
			p.rejectWriteAuth(ctx, err)

			return
		}
	}

	body := ctx.Request.Body()
	p.Metrics.MetricTimeseriesBatchesReceivedBytes.Observe(float64(len(body)))
	p.Metrics.MetricTimeseriesBatchesReceived.Inc()

	decodedSize, err := snappy.DecodedLen(body)
	if err != nil {
		ctx.Error("Invalid Snappy body", p.Config.HTTPErrorCode)

		return
	}

	if decodedSize > p.Config.MaxDecodedBodySize {
		ctx.Error("Decoded request body exceeds the configured limit", fh.StatusRequestEntityTooLarge)

		return
	}

	weight := int64(len(body)) + int64(decodedSize)
	if !p.reserveBytes(weight) {
		ctx.Error("In-flight request byte budget exhausted", p.Config.HTTPErrorCode)

		return
	}
	defer p.inFlightBytes.Add(-weight)

	decoded := acquireBuffer(decodedSize)
	// Loki protobuf strings alias this buffer. Keep it until every send completes.
	defer releaseBuffer(decoded)

	decoded.bytes, err = snappy.Decode(decoded.bytes, body)
	if err != nil {
		ctx.Error("Invalid Snappy body", p.Config.HTTPErrorCode)

		return
	}

	data, err := p.process(p, &ctx.Request, decoded.bytes)
	if err != nil {
		p.Log.Error(err, "Processing function failed")
		ctx.Error("Internal Server Error", p.Config.HTTPErrorCode)

		return
	}

	if p.Config.ServiceAccountAuth.Enabled {
		orgs := make([]string, len(data))
		for index, request := range data {
			orgs[index] = request.Tenant
		}

		if err := p.ServiceAccounts.Authorize(requestCtx, identity, orgs); err != nil {
			p.rejectWriteAuth(ctx, err)

			return
		}

		p.observeWriteAuth("allowed")
		p.recordAuthorized(data)
	}

	var clientIP, reqID string

	if p.headerFunc != nil {
		id, idErr := uuid.NewRandom()
		if idErr != nil {
			ctx.Error("Unable to generate request ID", p.Config.HTTPErrorCode)

			return
		}

		reqID = id.String()
		clientIP = ctx.RemoteAddr().String()
	}

	results := p.dispatch(requestCtx, clientIP, reqID, data)
	p.respond(ctx, reqID, results)
}

// Authenticated writes publish org-labelled counters only after authorization,
// so rejected callers cannot create labels using arbitrary source prefixes.
func (p *Handler) recordAuthorized(requests []TenantRequest) {
	total := 0

	for _, request := range requests {
		p.Metrics.MetricTimeseriesReceived.WithLabelValues(request.Tenant).Add(float64(request.Items))
		total += request.Items
	}

	p.Metrics.MetricTimeseriesReceived.WithLabelValues("").Add(float64(total))
}

func (p *Handler) rejectWriteAuth(ctx *fh.RequestCtx, err error) {
	code, outcome, message := fh.StatusServiceUnavailable, "unavailable", writeauth.ErrUnavailable.Error()

	switch {
	case errors.Is(err, writeauth.ErrUnauthenticated):
		code, outcome, message = fh.StatusUnauthorized, "unauthenticated", writeauth.ErrUnauthenticated.Error()
	case errors.Is(err, writeauth.ErrForbidden):
		code, outcome, message = fh.StatusForbidden, "forbidden", writeauth.ErrForbidden.Error()
	}

	p.observeWriteAuth(outcome)
	ctx.Error(message, code)

	if code == fh.StatusUnauthorized {
		ctx.Response.Header.Set("WWW-Authenticate", "Bearer")
	}
}

func (p *Handler) observeWriteAuth(outcome string) {
	if p.Metrics != nil && p.Metrics.MetricWriteAuthDecisions != nil {
		p.Metrics.MetricWriteAuthDecisions.WithLabelValues(outcome).Inc()
	}
}

func (p *Handler) reserveBytes(weight int64) bool {
	for {
		current := p.inFlightBytes.Load()
		if weight > p.Config.MaxInFlightBytes-current {
			return false
		}

		if p.inFlightBytes.CompareAndSwap(current, current+weight) {
			return true
		}
	}
}

func (p *Handler) respond(ctx *fh.RequestCtx, reqID string, results []DispatchResult) {
	var errs *me.Error

	code, body := fh.StatusOK, []byte("Ok")

	debug := p.Log.V(5)
	for _, r := range results {
		p.Metrics.MetricTimeseriesRequests.WithLabelValues(r.Tenant).Inc()
		p.Metrics.MetricTimeseriesRequestDurationSeconds.WithLabelValues(strconv.Itoa(r.Code), r.Tenant).Observe(r.Duration)

		if r.Error != nil {
			p.Metrics.MetricTimeseriesRequestErrors.WithLabelValues(r.Tenant).Inc()
			errs = me.Append(errs, r.Error)
			p.Log.Error(r.Error, "request failed", "source", ctx.RemoteAddr())

			continue
		}

		if r.Code < 200 || r.Code >= 300 {
			p.Metrics.MetricTimeseriesRequestErrors.WithLabelValues(r.Tenant).Inc()

			if debug.Enabled() {
				debug.Info("handling request", "src", ctx.RemoteAddr(), "req_id", reqID, "code", r.Code, "body", string(r.Body))
			}
		}

		if r.Code > code {
			code, body = r.Code, r.Body
		}
	}
	// AcceptAll affects the response, but must not hide delivery metrics.
	if p.Config.Tenant.AcceptAll {
		ctx.SetStatusCode(fh.StatusOK)
		ctx.SetBody(nil)

		return
	}

	if errs.ErrorOrNil() != nil {
		ctx.Error(errs.Error(), p.Config.HTTPErrorCode)

		return
	}

	ctx.SetBody(body)
	ctx.SetStatusCode(code)
}

// dispatch acquires shared capacity before starting a goroutine or allocating
// serialization buffers. Waiting batches retain only their decoded protobufs.
func (p *Handler) dispatch(ctx context.Context, clientIP, reqID string, requests []TenantRequest) []DispatchResult {
	results := make([]DispatchResult, len(requests))

	var wg sync.WaitGroup

	for i, request := range requests {
		start := time.Now()

		if err := p.acquireDispatch(ctx); err != nil {
			for j := i; j < len(requests); j++ {
				results[j] = DispatchResult{Tenant: requests[j].Tenant, Error: err, Duration: time.Since(start).Seconds()}
			}

			break
		}
		// A single tenant needs no additional goroutine or wait group.
		if len(requests) == 1 {
			results[i] = p.send(ctx, clientIP, reqID, request)
			<-p.dispatchSlots

			results[i].Duration = time.Since(start).Seconds()

			break
		}

		wg.Go(func() {
			defer func() { <-p.dispatchSlots }()

			results[i] = p.send(ctx, clientIP, reqID, request)
			results[i].Duration = time.Since(start).Seconds()
		})
	}

	wg.Wait()

	return results
}

func (p *Handler) acquireDispatch(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	select {
	case p.dispatchSlots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *Handler) send(ctx context.Context, clientIP, reqID string, request TenantRequest) (r DispatchResult) {
	r.Tenant = request.Tenant
	if err := ctx.Err(); err != nil {
		r.Error = err

		return r
	}

	size := request.Payload.Size()
	if size > p.Config.MaxDecodedBodySize {
		r.Error = fmt.Errorf("serialized tenant request exceeds the configured body limit")

		return r
	}

	plain := acquireBuffer(size)

	n, err := request.Payload.MarshalToSizedBuffer(plain.bytes)
	if err != nil {
		releaseBuffer(plain)

		r.Error = fmt.Errorf("marshal tenant request: %w", err)

		return r
	}

	encoded := acquireBuffer(snappy.MaxEncodedLen(n))
	encoded.bytes = snappy.Encode(encoded.bytes, plain.bytes[len(plain.bytes)-n:])

	releaseBuffer(plain)
	defer releaseBuffer(encoded)

	req := fh.AcquireRequest()
	resp := fh.AcquireResponse()

	defer func() { fh.ReleaseRequest(req); fh.ReleaseResponse(resp) }()

	if p.headerFunc != nil {
		p.headerFunc(clientIP, reqID, request.Tenant, req)
	}

	req.Header.Set("Content-Encoding", "snappy")
	req.Header.Set("Content-Type", "application/x-protobuf")

	if p.Config.Tenant.SetHeader {
		req.Header.Set(p.Config.Tenant.Header, request.Tenant)
	}

	req.SetRequestURI(p.Config.Backend.URL)

	if p.Auth.EgressHeader != nil {
		req.Header.SetBytesV("Authorization", p.Auth.EgressHeader)
	}

	req.Header.SetMethod(fh.MethodPost)
	// DoDeadline completes synchronously, including its timeout path. The encoded
	// buffer stays owned until it returns and the request has been released.
	req.SetBodyRaw(encoded.bytes)

	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(p.Config.Timeout)
	}

	if err := p.Cli.DoDeadline(req, resp, deadline); err != nil {
		r.Error = err

		return r
	}

	r.Code = resp.StatusCode()
	// Own every retained response byte before returning the response to its pool.
	if !p.Config.Tenant.AcceptAll || p.Log.V(5).Enabled() {
		r.Body = bytes.Clone(resp.Body())
	}

	return r
}

func (p *Handler) run(ctx context.Context) (err error) {
	lc := net.ListenConfig{}

	l, err := lc.Listen(ctx, "tcp", p.Config.Bind)
	if err != nil {
		return err
	}

	go func() {
		if err := p.Srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			p.Log.Error(err, "failed to serve HTTP")

			return
		}
	}()

	return
}

// Close shuts down the server (common behavior for all processors).
func (p *Handler) close() (err error) {
	// Signal that we're shutting down
	atomic.StoreUint32(&p.Closing, 1)
	// Let healthcheck detect that we're offline
	time.Sleep(p.Config.TimeoutShutdown)
	// Shutdown
	return p.Srv.Shutdown()
}
