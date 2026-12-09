---
title: "Usage"
weight: 30
---

Complete [installation]({{< relref "/docs/tracing/otlp-proxy/installation" >}}) first.
Use one namespace-mapped ServiceAccount identity per org pipeline. Tenant-managed
collectors inherit the collector account's org, not the namespace attributes in
individual spans. Central mixed-org collection needs separate trusted pipelines.

## Send through a tenant Alloy collector

The example Alloy runs in `team-a-apps` as `tenant-otlp-writer`. A projected token
has audience `observability-write`, expires after one hour and rotates through
Kubernetes. `local.file` watches it and updates the bearer authenticator; the
token is not copied into a ConfigMap or fixed environment variable.

{{< example file="otlp/alloy.alloy" lang="hcl" >}}

```sh
kubectl -n team-a-apps create configmap alloy-otlp \
  --from-file=config.alloy=docs/examples/otlp/alloy.alloy \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f docs/examples/otlp/alloy.yaml
kubectl -n team-a-apps rollout status deployment/alloy-otlp
```

The collector accepts application traces locally over OTLP/HTTP or gRPC and
exports HTTP to the gateway. Its token authenticates the whole outgoing request.
Configure SDKs with `OTEL_EXPORTER_OTLP_ENDPOINT=http://alloy-otlp:4318` and
`OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf`, plus the application's service name.
This receiver is tenant-controlled; restrict its ingress to intended applications
through that namespace's existing network policy. Its queues/storage are ephemeral.

For native gRPC export to the gateway, replace the HTTP exporter and its batch
output reference with:

```hcl
otelcol.exporter.otlp "tenant" {
  client {
    endpoint = "otlp-proxy.monitoring.svc:4317"
    auth     = otelcol.auth.bearer.service_account.handler
    tls {
      insecure = true
    }
  }
}
```

This uses the example's cleartext cluster endpoint. For TLS, remove `insecure`,
use the TLS service DNS name and configure the CA file. HTTP and gRPC upstreams
must each be enabled on the proxy for the transport you choose. See
[Alloy bearer authentication](https://grafana.com/docs/alloy/latest/reference/components/otelcol/otelcol.auth.bearer/).

## Send directly from an SDK

An SDK can call the gateway directly with an eligible ServiceAccount token as
`Authorization: Bearer ...`. The SDK/exporter must refresh the projected token
as it rotates. A startup-only environment variable does not provide token refresh;
use an appropriate credential provider or the Alloy sender above.

Use gateway port 4318 for HTTP and 4317 for native gRPC. No org header is needed.
Supplying one cannot broaden access: the proxy overwrites it from the verified
namespace label. HTTP metrics/logs use their own `/v1/metrics` and `/v1/logs` paths
only when enabled; they are not converted into Prometheus or Loki push formats.

## Verify access and delivery

Generate the current-time OTLP/HTTP payload from the
[trace verification guide]({{< relref "/docs/tracing/guide#verify-ingestion-and-querying" >}}),
then port-forward the gateway:

```sh
kubectl -n monitoring port-forward service/otlp-proxy 14318:4318
```

From another terminal, request a short-lived token and submit the trace:

```sh
TOKEN=$(kubectl -n team-a-apps create token tenant-otlp-writer \
  --audience=observability-write --duration=10m)
curl --fail-with-body http://127.0.0.1:14318/v1/traces \
  --header "Authorization: Bearer $TOKEN" \
  --header 'Content-Type: application/json' \
  --data-binary @/tmp/tenant-trace-check.json
unset TOKEN
```

Confirm the trace is searchable through the Tempo read proxy with `team-a` query
grants. Also verify:

- Missing, expired or wrong-audience credentials return HTTP 401 / gRPC Unauthenticated.
- An unselected account/namespace or missing org mapping returns HTTP 403 / gRPC PermissionDenied.
- Annotation-only and label-only mappings resolve the same org; matching pairs work too.
- A conflicting label/annotation pair or a multi-org annotation returns HTTP 403 / gRPC PermissionDenied without using a fallback.
- A forged org header does not change the stored org.
- Disabled signals and arbitrary APIs are denied; direct backend access from tenant Pods is blocked.
- New namespace label/account changes take effect without restarting the gateway.

Run `task e2e:otlp-proxy` for a disposable Kind cluster with real TokenReview,
wrong-audience checks and account/namespace revocation. It also runs the HTTP/native
gRPC contracts against local backends, including statuses/trailers, TLS trust,
limits and cancellation. The task never uses the default kubeconfig and removes
only the cluster it created. A production acceptance test must additionally verify
projected-token rotation, backend storage/querying and NetworkPolicy enforcement.

## Monitor and scale

`otlp_proxy_requests_total{signal,transport,outcome}` records bounded routing and
authorization outcomes. Collect this and Go/process metrics into `infrastructure`;
use platform ServiceMonitor labels so they do not become tenant workload metrics.
Monitor denied/unavailable requests, overload, memory and exporter/backend failures.
`/readyz` checks the local process, not backend freshness or Kubernetes API health.

Eight concurrent 8 MiB requests per replica are the default. Tune concurrency,
wire size, request deadline and Pod resources together; excess requests receive
retry guidance instead of building an unbounded queue. Collectors own retry and
persistent-delivery configuration. Scale stateless replicas without leader election.
