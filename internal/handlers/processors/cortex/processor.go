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

func NewCortexProcessor(log logr.Logger, c config.Config, store *stores.NamespaceStore, metrics *metrics.ProxyRecorder) *handler.Handler {
	return handler.NewHandler(log, c, store, metrics, "cortex-tenant", process, fillRequestHeaders)
}

func process(h *handler.Handler, req *fh.Request, decoded []byte) ([]handler.TenantRequest, error) {
	wr := &prompb.WriteRequest{}
	if err := wr.Unmarshal(decoded); err != nil {
		return nil, fmt.Errorf("unable to unmarshal protobuf: %w", err)
	}

	if len(wr.Timeseries) == 0 && len(wr.Metadata) > 0 {
		return nil, fmt.Errorf("no streams found in the request")
	}

	return createTenantRequests(h, req, wr)
}

func createTenantRequests(h *handler.Handler, req *fh.Request, wr *prompb.WriteRequest) ([]handler.TenantRequest, error) {
	batches := make(map[string]*prompb.WriteRequest)

	resolver := handler.NewTenantResolver(h, req)
	for _, ts := range wr.Timeseries {
		tenant, err := processTimeseries(h, resolver, &ts)
		if err != nil {
			return nil, err
		}

		batch := batches[tenant]
		if batch == nil {
			batch = &prompb.WriteRequest{}
			batches[tenant] = batch
		}

		batch.Timeseries = append(batch.Timeseries, ts)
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

func processTimeseries(h *handler.Handler, resolver *handler.TenantResolver, ts *prompb.TimeSeries) (string, error) {
	var (
		namespace, namespaceLabel string
		capsuleTenant             string
	)

	capsuleLabelSeen := false

	debug := h.Log.V(5)
	for _, l := range ts.Labels {
		if h.Config.Tenant.CapsuleTenantLabel != "" && l.Name == h.Config.Tenant.CapsuleTenantLabel {
			if capsuleLabelSeen && capsuleTenant != l.Value {
				return "", fmt.Errorf("conflicting Capsule Tenant routing labels")
			}

			capsuleTenant, capsuleLabelSeen = l.Value, true
		}

		for _, configuredLabel := range h.Config.Tenant.Labels {
			if l.Name == configuredLabel {
				if debug.Enabled() {
					debug.Info("found", "label", configuredLabel, "value", l.Value)
				}

				namespace, namespaceLabel = l.Value, l.Name

				break
			}
		}
	}

	var (
		tenant handler.ResolvedTenant
		err    error
	)
	if namespace == "" && capsuleLabelSeen {
		tenant, err = resolver.ResolveCapsule(capsuleTenant)
		namespaceLabel = h.Config.Tenant.CapsuleTenantLabel
	} else {
		tenant, err = resolver.Resolve(namespace)
	}

	if err != nil {
		return "", err
	}

	for name, value := range tenant.Labels {
		ts.Labels = setLabel(ts.Labels, name, value)
	}

	if name := h.Config.Tenant.TenantLabel; name != "" {
		ts.Labels = setLabel(ts.Labels, name, tenant.ID)
	}

	if h.Config.Tenant.LabelRemove && namespaceLabel != "" {
		for i, label := range ts.Labels {
			if label.Name == namespaceLabel {
				ts.Labels = slices.Delete(ts.Labels, i, i+1)

				break
			}
		}
	}
	// Keep remote-write labels ordered and avoid duplicates when adding labels.
	if len(tenant.Labels) > 0 || h.Config.Tenant.TenantLabel != "" {
		slices.SortFunc(ts.Labels, func(a, b prompb.Label) int { return strings.Compare(a.Name, b.Name) })
	}

	return tenant.ID, nil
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
