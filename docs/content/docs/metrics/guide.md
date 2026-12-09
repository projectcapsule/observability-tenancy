---
title: "Collect and query metrics"
weight: 10
---

This guide uses Prometheus or Alloy to send namespaced application metrics
through `cortex-proxy`, then queries the resulting org through `read-proxy`.
Run Kubernetes and Helm commands from the repository root against your intended
cluster. Build or publish the component images before installing their charts.

## Architecture and prerequisites

```mermaid
flowchart LR
  App[Application metrics] --> Collector[Prometheus or Alloy]
  Collector -->|namespace label| Write[cortex-proxy /push]
  Mapping[Namespace org annotation] --> Write
  Write -->|X-Scope-OrgID| Backend[Cortex or Mimir]
  Grafana[Grafana or API user] --> Read[read-proxy]
  Grants[OIDC identity and Kubernetes grants] --> Read
  Read --> Backend
```

Provide a multi-tenant Cortex or Mimir backend, its remote-write endpoint, an
OIDC issuer for reads and network access between these components. These charts
install the tenancy components; they do not install the storage backend or a
metrics collector. The examples use Mimir's gateway and one org, `team-a`.

## 1. Map the application namespaces

The proxy reads the **namespace org annotation**, while each incoming series must carry the
**namespace name** in its `namespace` label:

```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: team-a-apps
  labels:
    observability.addons.projectcapsule.dev/enabled: "true"
  annotations:
    observe.addons.projectcapsule.dev/org: team-a
```

Apply equivalent platform-controlled metadata to every namespace contributing
to `team-a`. Save and apply the Namespace manifest before starting collection.
Multiple namespaces may map to the same org. See
[namespace association]({{< relref "/docs/guides/namespace-association" >}}) for
selection, Capsule integration and fallback behavior.

This same annotation registers the namespace's default rule destination. Do not
add another org key. It must contain a single org for ingestion; multi-org values
are rejected rather than copied to several storage orgs.

## 2. Install the ingestion proxy

Adapt [metrics/proxy.values.yaml]({{< relurl "examples/metrics/proxy.values.yaml" >}}):

{{< example file="metrics/proxy.values.yaml" lang="yaml" >}}

```sh
helm upgrade --install cortex-proxy ./charts/cortex-proxy \
  --namespace monitoring --create-namespace \
  --values docs/examples/metrics/proxy.values.yaml \
  --set-string image.tag="${IMAGE_TAG:?set the built cortex-proxy image tag}"
kubectl -n monitoring rollout status deployment/cortex-proxy
```

Keep the configured upstream's native `/api/v1/push` path. The **incoming proxy
URL is `http://cortex-proxy.monitoring.svc:8080/push`**. This example has no
fallback org and sets `acceptAll: false`, so unmapped data and backend failures
are visible to the sender. Only trusted central collectors should use the
unauthenticated endpoint. For tenant-managed collectors, enable
[ServiceAccount write authentication]({{< relref "/docs/guides/service-account-auth" >}})
and use an audience-bound token for that collector's org.

## 3. Choose a sender

### ServiceMonitors with Prometheus Operator or Alloy

If your cluster already uses `ServiceMonitor` resources, keep that discovery
model. Install the Prometheus Operator CRDs and either let the Operator configure
Prometheus/Prometheus Agent, or let Alloy consume the same ServiceMonitors.
Choose one active collector per target unless you have configured HA sharding
or backend deduplication.

There are three separate selectors and a separate org mapping:

| Field | Selects or controls |
| --- | --- |
| Prometheus `serviceMonitorNamespaceSelector` | Namespaces containing ServiceMonitor objects |
| Prometheus `serviceMonitorSelector` | Labels on those ServiceMonitor objects |
| ServiceMonitor `spec.namespaceSelector` and `spec.selector` | Namespaces and labels of Services whose endpoints should be scraped |
| Namespace annotation `observe.addons.projectcapsule.dev/org` | The proxy's destination org for the namespace named by each series |

#### Tag a ServiceMonitor for collection

Apply [metrics/service-monitor.yaml]({{< relurl "examples/metrics/service-monitor.yaml" >}})
after creating application Pods labelled `app: example-app` with a named
`metrics` container port. The example creates a matching Service and a
ServiceMonitor tagged as a workload source:

{{< example file="metrics/service-monitor.yaml" lang="yaml" >}}

```sh
kubectl apply -f docs/examples/metrics/service-monitor.yaml
```

The `observability.addons.projectcapsule.dev/scrape-scope: workload` label is an
example **collector selection tag**, not an org grant or an extra org mapping.
Use a separate platform collector/selection tag for platform sources.

ServiceMonitor metadata labels are not automatically attached to samples.
`spec.targetLabels: [team, environment]` copies those labels from the selected
**Service** onto its targets. Use `podTargetLabels` for selected Pod labels or
`endpoints.relabelings` for target relabeling. The example explicitly sets
`namespace` from Kubernetes discovery and uses `honorLabels: false`, so a target's
conflicting exported label cannot replace it. Sample `metricRelabelings` run
after scraping; keep the routing label intact.

Changing a descriptive `team` label does not choose a backend org. The proxy
always resolves the actual `namespace` label through that namespace's single
`org` annotation. Treat monitor selectors/relabelings as trusted
collector configuration: admission/RBAC must prevent tenant-authored monitors
from selecting another namespace or forging its routing labels.

#### Select the tagged monitors in Prometheus

For kube-prometheus-stack, merge
[metrics/kube-prometheus-stack.values.yaml]({{< relurl "examples/metrics/kube-prometheus-stack.values.yaml" >}})
into the existing collector release's values:

{{< example file="metrics/kube-prometheus-stack.values.yaml" lang="yaml" >}}

For a directly managed Prometheus/PrometheusAgent resource, the same selectors
and `remoteWrite` belong under its `spec`. Adjust any Helm `release` label
selection your stack already uses; do not assume an arbitrary tag is selected
by its defaults. An empty selector and an omitted selector can have different
Operator meanings. Keep the intended selectors explicit.

This workload-only selection can stop selecting your platform ServiceMonitors.
Use a dedicated workload collector or adapt the existing stack's collectors and
write routing together, preserving platform collection into `infrastructure`.
Do not add a second raw Pod scrape for a target already selected here.

#### Consume the same monitors in Alloy

[metrics/alloy-servicemonitors.alloy]({{< relurl "examples/metrics/alloy-servicemonitors.alloy" >}})
selects the same tag from ServiceMonitors in `team-a-apps`, uses EndpointSlice
discovery, and writes to the proxy. This component both discovers and scrapes;
it does not need an additional `prometheus.scrape` block.

{{< example file="metrics/alloy-servicemonitors.alloy" lang="hcl" >}}

The existing raw Pod example below does not consume ServiceMonitors on its own.
For the Alloy Deployment from the logging guide, add
[metrics/alloy-servicemonitors.rbac.yaml]({{< relurl "examples/metrics/alloy-servicemonitors.rbac.yaml" >}})
to grant reads in `team-a-apps` for the monitor, Services, EndpointSlices, Pods
and referenced configuration. Change its ServiceAccount subject if your collector
uses another account. Repeat narrowly scoped grants for other selected namespaces.
Keep the component's arbitrary local-file access disabled.

Validate the Alloy example with `task docs:examples`. Then inspect the collector's
targets/debug view and query, for example:
`up{namespace="team-a-apps",team="team-a",environment="development"}`.
If the monitor is absent, check all three selectors, collector RBAC, Service
endpoints, the **Service port name** in `endpoints.port`, and the namespace map.

See the [ServiceMonitor API](https://prometheus-operator.dev/docs/api-reference/api/#monitoring.coreos.com/v1.ServiceMonitorSpec)
and [Alloy ServiceMonitor component](https://grafana.com/docs/alloy/latest/reference/components/prometheus/prometheus.operator.servicemonitors/)
for the complete selection and labeling options.

### Prometheus with raw Pod discovery

Merge [metrics/prometheus.yaml]({{< relurl "examples/metrics/prometheus.yaml" >}})
into your collector's configuration. It discovers only Pods opted into the
example's scrape contract: `prometheus.io/scrape: "true"`, with a named `metrics`
container port. Adjust the discovery and TLS/authentication settings to your
applications. Do not create a second scrape path for targets already collected
through ServiceMonitors or PodMonitors.

{{< example file="metrics/prometheus.yaml" lang="yaml" >}}

The namespace label comes from Kubernetes discovery. A target's own conflicting
`namespace` label must not replace it; keep `honor_labels: false`. This applies to
the scrape target's namespace. Exporters such as kube-state-metrics that describe
many namespaces need a separate pipeline preserving their per-series namespace
labels, rather than assigning every series the exporter's namespace.

### Alloy with raw Pod discovery

[metrics/alloy.alloy]({{< relurl "examples/metrics/alloy.alloy" >}}) implements the
same scrape contract. Deploy it in an Alloy collector with Pod get/list/watch
permissions and a writable storage directory for the remote-write WAL. The
[Alloy logging guide]({{< relref "/docs/logging/alloy#deploy-alloy" >}}) provides an Alloy
Deployment and RBAC that can also load this configuration; use a distinct release
or merge the blocks into your existing Alloy configuration.

{{< example file="metrics/alloy.alloy" lang="hcl" >}}

Use one collector or an explicitly configured HA/sharding arrangement. Adding
replicas without sharding or backend HA deduplication can duplicate collection.

## 4. Separate platform and tenant collection

Namespace-based routing is a delivery mechanism. It does not prove that every
sample from a target belongs to that namespace. Kubelet, API server, node,
collector Go runtime and monitoring backend metrics are platform signals.
Route those through a platform-owned pipeline into `infrastructure`. A static
tenant header on a trusted direct remote-write endpoint is suitable for that
pipeline; a namespace-less series cannot be resolved by the strict proxy example.

Do not broadcast whole kubelet or control-plane scrapes into every tenant.
Expose only the intended namespace-scoped series through explicitly filtered
tenant collection or recording rules. Keep namespace labels on application
metrics and test which series each org actually stores.

## 5. Install query access and verify

Apply trusted [authorization grants]({{< relref "/docs/guides/authorization" >}})
and install the metrics [read proxy]({{< relref "/docs/guides/read-proxy/installation" >}}).
For Mimir, adapt `docs/examples/mimir-read-proxy.values.yaml` with your issuer,
audience and backend. Cortex can use the same query proxy with allowlisted query
paths and datasource URLs matching its configured HTTP prefix. The Mimir-specific
management extension is optional.

Forward the read proxy, then query from another terminal with an access token
whose subject has the `team-a` query grant:

```sh
kubectl -n monitoring port-forward service/mimir-read-proxy 18080:8080
```

```sh
curl --fail-with-body --get http://127.0.0.1:18080/prometheus/api/v1/query \
  --header "Authorization: Bearer ${ACCESS_TOKEN:?set your OIDC access token}" \
  --header 'X-Scope-OrgID: team-a' \
  --data-urlencode 'query=up{namespace="team-a-apps"}'
```

Check recent timestamps and the expected namespace, then test that an identity
without a grant to another org gets HTTP 403 when requesting it. Follow the
[Grafana guide]({{< relref "/docs/grafana/guide" >}}) to provision an interactive
datasource and [Alerting]({{< relref "/docs/alerting/guide" >}}) to evaluate rules.

## Troubleshoot

| Symptom | Check |
| --- | --- |
| Proxy 404 | Sender must use `/push`; the upstream uses the backend's native write path |
| Missing or rejected series | Discovery opt-in, named port, namespace label, namespace label and selector |
| 401/403 with writer auth | Token audience, writer label and inherited namespace org |
| Repeated retries or stale data | Sender WAL/queue, proxy error metrics, backend ingestion and storage health |
| Runtime or cluster metrics in a tenant | Scrape selection, target-label conflicts and infrastructure pipeline routing |
| Query denied or empty | Read grant, org header, datasource URL prefix and actual recent backend ingestion |

See the [cortex-proxy architecture]({{< relref "/docs/metrics/cortex-proxy/architecture" >}})
and [monitoring reference]({{< relref "/docs/guides/monitoring" >}}) for process
health, batch limits and error counters.

## Native OTLP senders

The [OTLP proxy]({{< relref "/docs/tracing/otlp-proxy" >}}) supports this signal
when its matching HTTP/gRPC upstream is configured. It authenticates a tenant
ServiceAccount and derives one org from the namespace annotation. Verify the backend's
native OTLP endpoint and enable it explicitly; this gateway does not convert
OTLP into Prometheus remote-write or Loki PushRequest batches.
