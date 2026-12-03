---
title: "Collect and query traces"
weight: 30
---

Complete [Tempo installation]({{< relref "/docs/tracing/installation" >}}) first.
This collection example is platform-owned and scoped to `team-a`. It supports
OTLP/gRPC and OTLP/HTTP from application SDKs, then sends OTLP/HTTP to Tempo.
The [architecture]({{< relref "/docs/tracing/architecture" >}}) explains its trust
boundary. For tenant-managed senders, use the dedicated
[OTLP proxy]({{< relref "/docs/tracing/otlp-proxy" >}}).

## Prepare namespace metadata

Adapt [tracing/namespace.yaml]({{< relurl "examples/tracing/namespace.yaml" >}})
through your platform's namespace owner. It uses one org key,
`observe.addons.projectcapsule.dev/org`, as the canonical org annotation.
A matching single-org label supplies the example collector NetworkPolicy selector.
Both fields are platform-controlled and must agree.

```sh
kubectl apply -f docs/examples/tracing/namespace.yaml
```

The label permits access to that org's collector; it is not a ServiceAccount
opt-in check. All Pods in a namespace allowed by this example's policy can submit
to its collector. For account-level authorization, use the
[OTLP proxy]({{< relref "/docs/tracing/otlp-proxy/installation" >}}).

## Install the per-org Alloy receiver

[tracing/alloy.alloy]({{< relurl "examples/tracing/alloy.alloy" >}}) sets the org
in the **exporter's HTTP header**. A tenant header or resource attribute supplied
by an SDK does not override this fixed deployment setting.

{{< example file="tracing/alloy.alloy" lang="hcl" >}}

The [Alloy manifest]({{< relurl "examples/tracing/alloy.yaml" >}}) installs two
receiver replicas, a ClusterIP Service and an ingress NetworkPolicy in the
trusted namespace. No Kubernetes API token is needed by this fixed-org receiver.

```sh
kubectl -n monitoring create configmap alloy-traces-team-a \
  --from-file=config.alloy=docs/examples/tracing/alloy.alloy \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f docs/examples/tracing/alloy.yaml
kubectl -n monitoring rollout status deployment/alloy-traces-team-a
```

On a ConfigMap change, reload through your deployment owner or restart the example
Deployment. For another org, create a distinct pipeline/Service/policy and update
the fixed header and namespace label selector together. Do not run a collector
that tenants can reconfigure with direct, unrestricted access to Tempo.

The example's batching/queues and storage are not a persistent delivery queue.
Pending spans can be lost when a Pod is replaced. Configure persistent exporter
queues, retry budgets and resource limits for your outage requirements, then
monitor dropped spans and export failures.

## Instrument applications

Use an OpenTelemetry SDK or supported auto-instrumentation for the application
language. A normal SDK configuration for this HTTP receiver is:

```text
OTEL_SERVICE_NAME=example-application
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
OTEL_EXPORTER_OTLP_ENDPOINT=http://alloy-traces-team-a.monitoring.svc:4318
OTEL_RESOURCE_ATTRIBUTES=k8s.namespace.name=team-a-apps,deployment.environment.name=development
```

The general OTLP endpoint is the root URL; SDKs append `/v1/traces`. If configuring
the signal-specific `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`, include `/v1/traces`
exactly once. For gRPC use port 4317 and the SDK's gRPC protocol setting. Route
only traces to this pipeline; metrics/logs require their separately configured
exporters. Resource attributes improve search but do not authorize an org.

The OpenTelemetry Operator is optional for injection/collector lifecycle; it does
not add this repository's namespace/account authorization policy. See
[OpenTelemetry instrumentation](https://opentelemetry.io/docs/languages/) and the
[Alloy OTLP receiver](https://grafana.com/docs/alloy/latest/reference/components/otelcol/otelcol.receiver.otlp/).

## Verify ingestion and querying

Produce a span from the instrumented application. An administrator can also
forward the org's collector to a local port and submit an OTLP/HTTP test payload:

```sh
kubectl -n monitoring port-forward service/alloy-traces-team-a 14318:4318
```

In another terminal, generate a current-time trace payload:

```sh
python3 - <<'PY'
import json, time, uuid
trace_id = uuid.uuid4().hex
start = time.time_ns()
payload = {"resourceSpans": [{
    "resource": {"attributes": [{"key": "service.name", "value": {"stringValue": "tenant-trace-check"}}]},
    "scopeSpans": [{"scope": {"name": "manual-check"}, "spans": [{
        "traceId": trace_id, "spanId": uuid.uuid4().hex[:16], "name": "tenant-check",
        "kind": 1, "startTimeUnixNano": str(start), "endTimeUnixNano": str(start + 1000000)
    }]}]
}]}
with open("/tmp/tenant-trace-check.json", "w") as stream:
    json.dump(payload, stream)
print("trace ID:", trace_id)
PY
curl --fail-with-body http://127.0.0.1:14318/v1/traces \
  --header 'Content-Type: application/json' \
  --data-binary @/tmp/tenant-trace-check.json
```

This uses an administrator's port-forward. It does not prove tenant-side
NetworkPolicy enforcement. Test that separately from Pods in allowed and
unmapped namespaces.

Forward the query proxy:

```sh
kubectl -n monitoring port-forward service/tempo-read-proxy 18080:8080
```

With a valid user access token granting `query` on `team-a`, search from another
terminal after export batching has completed:

```sh
curl --fail-with-body --get http://127.0.0.1:18080/api/search \
  --header "Authorization: Bearer ${ACCESS_TOKEN:?set your OIDC access token}" \
  --header 'X-Scope-OrgID: team-a' \
  --data-urlencode 'q={ resource.service.name = "tenant-trace-check" }'
```

Retrieve `/api/traces/TRACE_ID` through the same proxy. Confirm the test span is
visible in the intended org, then verify another ungranted org returns 403.
The [Tempo HTTP API](https://grafana.com/docs/tempo/latest/api_docs/) describes
TraceQL search and trace retrieval.

## Configure Grafana and operate

Merge [grafana-traces-profiles-datasources.yaml]({{< relurl "examples/grafana-traces-profiles-datasources.yaml" >}})
through your Grafana provisioning owner. Set the actual numeric Grafana org ID
and matching storage org header. The Tempo datasource uses the read-proxy root,
forwards the OAuth identity, and does not use the OTLP port. Existing org-sync
membership/grants remain applicable.

Monitor receiver/exporter failures, dropped spans, ingest rate, Kafka lag/storage,
block-building delay, live-store availability, object-store errors and query
latency in the infrastructure org. A collector/backend ready probe does not
prove fresh traces are searchable. Compare timestamps and test tenant denial.

| Symptom | Check |
| --- | --- |
| HTTP 415 or protobuf decode error | OTLP protocol, content type and HTTP/gRPC port; metrics/Loki `/push` is unsupported |
| No spans after an ACK | Collector queue/export failures, Kafka consumers, live stores and object storage |
| Missing org or wrong-tenant data | Fixed exporter header, pipeline ownership, backend multi-tenancy and direct-access isolation |
| Grafana 401/403 | OAuth access-token audience/forwarding and the selected org grant |
| Pending backend Pods | Three-node placement, resources, PVC class/quota and matching Kafka partitions |
| Partial cross-service trace | Span propagation and whether services sent their spans into different orgs |
