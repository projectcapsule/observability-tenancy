package loki

import (
	"fmt"

	"github.com/go-logr/logr"
	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
	fh "github.com/valyala/fasthttp"

	"github.com/peak-scale/observability-tenancy/internal/config"
	"github.com/peak-scale/observability-tenancy/internal/handlers/handler"
	"github.com/peak-scale/observability-tenancy/internal/metrics"
	"github.com/peak-scale/observability-tenancy/internal/stores"
)

func NewLokiProcessor(log logr.Logger, c config.Config, store *stores.NamespaceStore, metrics *metrics.ProxyRecorder) *handler.Handler {
	return handler.NewHandler(log, c, store, metrics, "loki-tenant", process, nil)
}

func process(h *handler.Handler, req *fh.Request, decoded []byte) ([]handler.TenantRequest, error) {
	pr := &push.PushRequest{}
	if err := pr.Unmarshal(decoded); err != nil {
		return nil, fmt.Errorf("unable to unmarshal protobuf: %w", err)
	}

	if len(pr.Streams) == 0 {
		return nil, fmt.Errorf("no streams found in the request")
	}

	return createTenantRequests(h, req, pr)
}

func createTenantRequests(h *handler.Handler, req *fh.Request, pr *push.PushRequest) ([]handler.TenantRequest, error) {
	batches := make(map[string]*push.PushRequest)

	resolver := handler.NewTenantResolver(h, req)
	for _, stream := range pr.Streams {
		tenant, err := processStreamRequest(h, resolver, &stream)
		if err != nil {
			return nil, err
		}

		batch := batches[tenant]
		if batch == nil {
			batch = &push.PushRequest{}
			batches[tenant] = batch
		}

		batch.Streams = append(batch.Streams, stream)
	}

	requests := make([]handler.TenantRequest, 0, len(batches))
	for tenant, batch := range batches {
		if !h.Config.ServiceAccountAuth.Enabled {
			h.Metrics.MetricTimeseriesReceived.WithLabelValues(tenant).Add(float64(len(batch.Streams)))
		}

		requests = append(requests, handler.TenantRequest{Tenant: tenant, Payload: batch, Items: len(batch.Streams)})
	}

	if !h.Config.ServiceAccountAuth.Enabled {
		h.Metrics.MetricTimeseriesReceived.WithLabelValues("").Add(float64(len(pr.Streams)))
	}

	return requests, nil
}

func processStreamRequest(h *handler.Handler, resolver *handler.TenantResolver, stream *push.Stream) (string, error) {
	streamLabels, err := parseStreamLabels(stream.Labels)
	if err != nil {
		return "", err
	}

	var namespace, namespaceLabel string

	debug := h.Log.V(5)

	streamLabels.Range(func(l labels.Label) {
		for _, configuredLabel := range h.Config.Tenant.Labels {
			if l.Name == configuredLabel {
				namespace, namespaceLabel = l.Value, l.Name
				if debug.Enabled() {
					debug.Info("found", "label", configuredLabel, "value", namespace)
				}

				break
			}
		}
	})

	tenant, err := resolver.Resolve(namespace)
	if err != nil {
		return "", err
	}

	remove := namespaceLabel != "" && h.Config.Tenant.LabelRemove
	if len(tenant.Labels) == 0 && h.Config.Tenant.TenantLabel == "" && !remove {
		return tenant.ID, nil
	}

	builder := labels.NewBuilder(streamLabels)
	for name, value := range tenant.Labels {
		builder.Set(name, value)
	}

	if h.Config.Tenant.TenantLabel != "" {
		builder.Set(h.Config.Tenant.TenantLabel, tenant.ID)
	}

	if remove {
		builder.Del(namespaceLabel)
	}

	stream.Labels = builder.Labels().String()

	return tenant.ID, nil
}

func parseStreamLabels(s string) (labels.Labels, error) {
	return parser.NewParser(parser.Options{}).ParseMetric(s)
}
