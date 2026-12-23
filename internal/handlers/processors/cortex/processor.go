package cortex

import (
	"fmt"
	"slices"
	"strings"

	"github.com/go-logr/logr"
	"github.com/prometheus/prometheus/prompb"
	fh "github.com/valyala/fasthttp"

	"github.com/peak-scale/observability-tenancy/internal/config"
	"github.com/peak-scale/observability-tenancy/internal/handlers/handler"
	"github.com/peak-scale/observability-tenancy/internal/metrics"
	"github.com/peak-scale/observability-tenancy/internal/stores"
)

func NewCortexProcessor(log logr.Logger, c config.Config, store *stores.NamespaceStore, metrics *metrics.ProxyRecorder) (*handler.Handler, error) {
	routes, err := compileMetricRoutes(c.MetricRoutes)
	if err != nil {
		return nil, err
	}

	processor := process
	if len(routes) > 0 {
		processor = func(h *handler.Handler, req *fh.Request, decoded []byte) ([]handler.TenantRequest, error) {
			return processWithRoutes(h, req, decoded, routes)
		}
	}

	return handler.NewHandler(log, c, store, metrics, "cortex-tenant", processor, fillRequestHeaders), nil
}

func process(h *handler.Handler, req *fh.Request, decoded []byte) ([]handler.TenantRequest, error) {
	return processWithRoutes(h, req, decoded, nil)
}

func processWithRoutes(h *handler.Handler, req *fh.Request, decoded []byte, routes metricRoutes) ([]handler.TenantRequest, error) {
	wr := &prompb.WriteRequest{}
	if err := wr.Unmarshal(decoded); err != nil {
		return nil, fmt.Errorf("unable to unmarshal protobuf: %w", err)
	}

	if len(wr.Timeseries) == 0 && len(wr.Metadata) > 0 {
		return nil, fmt.Errorf("no streams found in the request")
	}

	if len(routes) == 0 {
		return createTenantRequests(h, req, wr)
	}

	return createTenantRequestsWithRoutes(h, req, wr, routes)
}

func createTenantRequests(h *handler.Handler, req *fh.Request, wr *prompb.WriteRequest) ([]handler.TenantRequest, error) {
	return createTenantRequestsWithRoutes(h, req, wr, nil)
}

func createTenantRequestsWithRoutes(h *handler.Handler, req *fh.Request, wr *prompb.WriteRequest, routes metricRoutes) ([]handler.TenantRequest, error) {
	batches := make(map[string]*prompb.WriteRequest)

	resolver := handler.NewTenantResolver(h, req)

	for _, ts := range wr.Timeseries {
		destinations, err := routes.evaluate(ts.Labels, resolver)
		if err != nil {
			return nil, err
		}

		if len(destinations) == 0 {
			tenant, err := processTimeseries(h, resolver, &ts)
			if err != nil {
				return nil, err
			}

			appendTimeseries(batches, tenant, ts)

			continue
		}
		// Rules read original labels. Rewriting one destination must not
		// mutate the labels forwarded to another organisation.
		for _, destination := range destinations {
			out := ts
			if len(destination.target.Labels) > 0 || h.Config.Tenant.TenantLabel != "" || len(destination.removeLabels) > 0 {
				out.Labels = slices.Clone(ts.Labels)
				rewriteTimeseries(h, &out, destination.target, destination.removeLabels)
			}

			appendTimeseries(batches, destination.target.ID, out)
		}
	}

	requests := make([]handler.TenantRequest, 0, len(batches))
	for tenant, batch := range batches {
		if !h.Config.ServiceAccountAuth.Enabled {
			h.Metrics.MetricTimeseriesReceived.WithLabelValues(tenant).Add(float64(len(batch.Timeseries)))
		}

		requests = append(requests, handler.TenantRequest{Tenant: tenant, Payload: batch, Items: len(batch.Timeseries)})
	}

	if !h.Config.ServiceAccountAuth.Enabled {
		h.Metrics.MetricTimeseriesReceived.WithLabelValues("").Add(float64(len(wr.Timeseries)))
	}

	return requests, nil
}

func appendTimeseries(batches map[string]*prompb.WriteRequest, org string, ts prompb.TimeSeries) {
	batch := batches[org]
	if batch == nil {
		batch = &prompb.WriteRequest{}
		batches[org] = batch
	}

	batch.Timeseries = append(batch.Timeseries, ts)
}

func processTimeseries(h *handler.Handler, resolver *handler.TenantResolver, ts *prompb.TimeSeries) (string, error) {
	var namespace, routingLabel string

	debug := h.Log.V(5)
	for _, label := range ts.Labels {
		for _, configuredLabel := range h.Config.Tenant.Labels {
			if label.Name == configuredLabel {
				if debug.Enabled() {
					debug.Info("found", "label", configuredLabel, "value", label.Value)
				}

				namespace, routingLabel = label.Value, label.Name

				break
			}
		}
	}

	tenant, err := resolver.Resolve(namespace)
	if err != nil {
		return "", err
	}

	var removeLabels []string
	if h.Config.Tenant.LabelRemove && routingLabel != "" {
		removeLabels = []string{routingLabel}
	}

	rewriteTimeseries(h, ts, tenant, removeLabels)

	return tenant.ID, nil
}

func rewriteTimeseries(h *handler.Handler, ts *prompb.TimeSeries, target handler.ResolvedTenant, removeLabels []string) {
	for name, value := range target.Labels {
		ts.Labels = setLabel(ts.Labels, name, value)
	}

	if name := h.Config.Tenant.TenantLabel; name != "" {
		ts.Labels = setLabel(ts.Labels, name, target.ID)
	}

	if len(removeLabels) > 0 {
		ts.Labels = slices.DeleteFunc(ts.Labels, func(label prompb.Label) bool {
			return slices.Contains(removeLabels, label.Name)
		})
	}

	if len(target.Labels) > 0 || h.Config.Tenant.TenantLabel != "" {
		slices.SortFunc(ts.Labels, func(a, b prompb.Label) int { return strings.Compare(a.Name, b.Name) })
	}
}

func setLabel(labels []prompb.Label, name, value string) []prompb.Label {
	for i := range labels {
		if labels[i].Name == name {
			labels[i].Value = value

			return labels
		}
	}

	return append(labels, prompb.Label{Name: name, Value: value})
}

func fillRequestHeaders(
	clientIP string,
	reqID string,
	_ string,
	req *fh.Request,
) {
	req.Header.Set("X-Prometheus-Remote-Write-Version", "0.1.0")
	req.Header.Set("X-Cortex-Tenant-Client", clientIP)
	req.Header.Set("X-Cortex-Tenant-ReqID", reqID)
}
