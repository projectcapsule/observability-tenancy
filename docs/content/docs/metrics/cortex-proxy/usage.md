---
aliases: ["/docs/cortex-proxy/usage/"]
title: "Usage"
weight: 30
---

Optional [ServiceAccount write authentication]({{< relref "/docs/guides/service-account-auth" >}}) verifies
collector tokens and scopes each selected writer to its namespace org.

`cortex-proxy` splits a Prometheus remote-write batch into storage orgs. A
configured metric label supplies a Kubernetes namespace name; the namespace's
`observe.addons.projectcapsule.dev/org` annotation supplies its storage ID. The
proxy sends one Snappy-compressed protobuf request per org to a fixed backend,
setting `X-Scope-OrgID` by default.

The same-key Namespace label remains supported when the annotation is absent.
If both are present, their single-org values must agree for ingestion. Empty,
invalid or multi-org annotations are rejected rather than using a label/default
fallback. See the [compatibility table]({{< relref "/docs/guides/namespace-association#label-and-annotation-compatibility" >}}).


Use it between trusted Prometheus/Alloy collectors and the Mimir/Cortex write
endpoint. It handles metrics remote write; it is not a trace collector or an
interactive query authorization proxy. Restrict who can submit telemetry and
edit namespace routing metadata.

## Configure and run

Prepare a namespace association:

```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: team-a-apps
  annotations:
    observe.addons.projectcapsule.dev/org: team-a
```

Save an ingestion configuration as `cortex-proxy.yaml`:

```yaml
bind: 0.0.0.0:8080
backend:
  url: http://mimir-distributed-gateway.monitoring.svc/api/v1/push
tenant:
  labels: [namespace]
  setHeader: true
  header: X-Scope-OrgID
  labelRemove: false
  default: infrastructure
```

Every series with `namespace="team-a-apps"` resolves to storage org `team-a`.
Missing namespace identity or an unmapped namespace uses `infrastructure` in
this example. Omit the default to reject that data. Invalid explicit org metadata
is still rejected. Preserve namespace labels on collected series so the proxy
can look up their Namespace mapping.

```sh
go build -o bin/cortex-proxy ./cmd/cortex-proxy
./bin/cortex-proxy --config=cortex-proxy.yaml
```

For Kubernetes, use the local chart and put that configuration under its `config`
value. Override its built image tag and backend URL:

```sh
helm upgrade --install cortex-proxy ./charts/cortex-proxy \
  --namespace monitoring --create-namespace -f /path/to/cortex-values.yaml
```

The process uses in-cluster credentials or your kubeconfig and needs to get,
list and watch Namespaces. The chart provides that reader RBAC. See the
[chart reference](https://github.com/peak-scale/observability-tenancy/blob/main/charts/cortex-proxy/README.md) for image, resource and
monitoring values.

## Send metrics

Point Prometheus remote write at the proxy Service:

```yaml
remote_write:
  - url: http://cortex-proxy.monitoring.svc:8080/push
```

Use the equivalent remote-write URL in an Alloy collector. The input is a
Snappy-compressed Prometheus protobuf WriteRequest; a JSON body or a GET query
does not exercise this protocol. The configured backend URL controls the
outgoing destination.

See [configuration]({{< relref "/docs/guides/write-configuration" >}}) for fallback, prefix, label enrichment,
acknowledgement and batching settings. In particular, `tenant.acceptAll` defaults
to true in the loader: successful HTTP acknowledgement alone is not proof that
all backend writes succeeded. Check backend-error metrics and storage ingestion.

## Verify and troubleshoot

Health endpoints are `/healthz` and `/readyz` on port 10080; metrics are on
8081. These health checks do not verify backend delivery. Inspect
`cortex_proxy_timeseries_requests_total` and
`cortex_proxy_timeseries_request_errors_total`, then query stored data through
the [read proxy]({{< relref "/docs/guides/read-proxy/usage" >}}) with a valid user identity.

For routing failures, check the series namespace value, Namespace org annotation
or fallback label, namespace selector and configured fallback. For delivery failures, check the fixed backend
URL, DNS, network access and storage. The input server limits compressed bodies
to 8 MiB; the decoded-body limit defaults to 32 MiB. Large or overloaded batches
can be rejected before delivery. See [monitoring]({{< relref "/docs/guides/monitoring" >}}) for counters.

This ingestion implementation is a permanent fork of
[blind-oracle/cortex-tenant](https://github.com/blind-oracle/cortex-tenant).
