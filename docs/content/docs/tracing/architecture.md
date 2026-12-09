---
title: "Architecture"
weight: 20
---

Tempo stores traces by `X-Scope-OrgID`. An OpenTelemetry resource attribute such
as `k8s.namespace.name` is searchable metadata; it is not a storage tenant or an
authorization credential. Both HTTP and gRPC OTLP ingestion support tenancy.
See [Tempo multi-tenancy](https://grafana.com/docs/tempo/latest/operations/manage-advanced-systems/multitenancy/).

```mermaid
flowchart LR
  SDK[Application OTel SDK] -->|OTLP gRPC or HTTP| Alloy[Platform-owned per-org Alloy]
  Alloy -->|OTLP HTTP and fixed org header| Distributor[Tempo distributor]
  Distributor --> Kafka[Kafka topic]
  Kafka --> Builders[Block builders]
  Kafka --> Live[Live stores]
  Builders --> Bucket[Trace object storage]
  User[Grafana or API user] --> Access[OIDC read-proxy]
  Access --> Frontend[Tempo query frontend]
  Frontend --> Live
  Frontend --> Workers[Backend query workers]
  Workers --> Bucket
```

The example uses a protected platform namespace, `monitoring`, for backends and
collectors. A collector instance belongs to one storage org and always sends that
fixed org header. Its NetworkPolicy accepts OTLP only from namespaces bearing
the same platform-controlled `observe.addons.projectcapsule.dev/org`
label. Backend policies allow traffic only from the platform namespace, closing
the direct-header bypass from tenant Pods. An enforcing CNI is required.

This is namespace/network-based trusted collection. It does not check the
calling Pod's ServiceAccount token or opt-in account label. The Namespace org
annotation and matching NetworkPolicy label record the mapping, but this
example pipeline is configured by the platform;
it does not automatically watch and apply namespace mapping changes.

For tenant-managed writers, the [OTLP proxy]({{< relref "/docs/tracing/otlp-proxy" >}})
provides TokenReview, namespace/account selectors and org derivation from the same
namespace annotation. It supports both OTLP/HTTP and native OTLP/gRPC. The platform-owned
fixed-org pipeline above remains an alternative for trusted collection.

## Reused and additional components

`read-proxy` handles Tempo's HTTP query surface with the same selected `query`
grants as metrics/logs. Grafana org-sync needs no Tempo-specific logic.
`cortex-proxy` and `loki-proxy` cannot process OTLP messages: they decode their
own Snappy/protobuf schemas. Sending OTLP to either `/push` is unsupported.

Tempo 3's Kafka-backed write path, block builders and live stores differ from
the Tempo 2 ingester architecture. The [installation]({{< relref "/docs/tracing/installation" >}})
pins a chart/application pair and keeps its topic partition count aligned with
the consumer replica counts. No custom Tempo operator is required.

## Correlation and derived metrics

Use consistent service and namespace attributes across spans, log records and
metrics. Configure trace-to-logs, exemplars and service graphs in the appropriate
Grafana org after the individual signal paths work. A cross-service trace whose
spans are stored in different orgs is intentionally incomplete in a single-org
query; correlation settings do not bypass tenancy.

The baseline disables Tempo's metrics generator. If enabling span metrics or
service graphs later, configure the metrics write path to preserve the trace
org and apply appropriate write authorization. Do not send namespace-less derived
metrics through a mapper that falls back to an unrelated org. The PrometheusRule
distributor continues to distribute metrics rules; it does not distribute
TraceQL definitions or create notification receivers.
