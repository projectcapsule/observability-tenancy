---
title: "Tracing and profiling compatibility"
weight: 70
---

The repository includes a dedicated authenticated OTLP gateway. It shares
ServiceAccount authorization with the metrics/log proxies and uses
`observe.addons.projectcapsule.dev/org` as the namespace org annotation.

| Requirement | Component and status |
| --- | --- |
| Tenant ServiceAccounts sending OTLP/HTTP or native OTLP/gRPC | [OTLP proxy]({{< relref "/docs/tracing/otlp-proxy/installation" >}}): TokenReview, account/namespace selectors and org derived from namespace annotation |
| Tempo HTTP queries | Existing `read-proxy` with OIDC `query` grants and a query-path allowlist |
| Pyroscope HTTP/Connect queries | Existing `read-proxy` with OIDC `query` grants and named query RPCs |
| Trusted platform-owned per-org collection | Alloy/OTel exporters with fixed, platform-controlled headers and isolated backends |
| Optional OIDC HTTP writers | Separate generic proxy releases with explicit `write-traces` or `write-profiles` grants |
| Pyroscope pprof/Push writes using self-service ServiceAccounts | Still requires wiring shared authorization into a suitable HTTP ingest route; these formats are not OTLP |
| OTLP profiles | Not enabled by this gateway; verify development protocol and backend/collector support before adding it |
| Mixed-org requests | Not split by the OTLP gateway; use separately authenticated per-org pipelines |

## What is reused

`internal/writeauth` performs TokenReview for a required audience, checks the live
ServiceAccount UID and opt-in labels, applies the namespace selector and resolves
the namespace org annotation, falling back to a same-key label only when it is
absent. `otlp-proxy` uses that policy to set the trusted
backend header and forwards opaque HTTP/gRPC export requests. There is no new
Tempo-specific controller or payload decoder.

The generic `read-proxy` continues to enforce OIDC grants for queries. Its existing
HTTP forwarding can also support optional explicit machine OIDC writers using
[tempo-ingest-proxy.values.yaml]({{< relurl "examples/tracing/tempo-ingest-proxy.values.yaml" >}})
and [pyroscope-ingest-proxy.values.yaml]({{< relurl "examples/profiling/pyroscope-ingest-proxy.values.yaml" >}}),
with [machine-write-grants.yaml]({{< relurl "examples/machine-write-grants.yaml" >}}).
That is a different write policy and is not required for ServiceAccount OTLP writers.
Keep write releases and permissions separate from queries.

`cortex-proxy` and `loki-proxy` decode their specific Snappy/protobuf formats;
they cannot accept OTLP or Pyroscope profile payloads at `/push`. The OTLP proxy
also does not convert OTLP metrics/logs into those formats. Configure native OTLP
backend endpoints or put a trusted collector conversion pipeline after the gateway.

## Profiling boundary

The documented [Pyroscope installation]({{< relref "/docs/profiling/installation" >}})
and [Alloy pprof collector]({{< relref "/docs/profiling/guide" >}}) use Pyroscope's
native profile ingestion. The per-org platform pipeline works without a custom
profiling operator. HTTP/Connect queries work through the existing OIDC read proxy.

Self-service ServiceAccount pushes to `/ingest` or
`/push.v1.PusherService/Push` still need a dedicated authorized HTTP route using
the shared org resolver. Those paths are deliberately absent from `otlp-proxy`.
Do not assume OTel tracing support also enables OTLP profiles: the
[OTLP specification](https://opentelemetry.io/docs/specs/otlp/) currently marks the
profiles signal as development, and the selected backend must support its format.

## Trusted collection and multiple orgs

The platform-owned examples have fixed org headers and configured target/input
selection. Namespace org metadata records the intended mapping; those static examples
do not regenerate collector pipelines automatically when it changes.

For centralized OTLP, upstream
[Kubernetes attributes](https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/processor/k8sattributesprocessor)
and the [routing connector](https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/connector/routingconnector)
can split data into explicit per-org exporters. Derive namespace association from
trusted Kubernetes/connection identity, not a caller-supplied resource attribute.
Sending the result through this ServiceAccount gateway requires an appropriate
per-org identity for each pipeline; one account does not gain multiple orgs by
setting a header.

For profiling, configure separate target groups and endpoint headers per org.
Loki's `__tenant_id__` mechanism does not apply to the
[Pyroscope writer](https://grafana.com/docs/alloy/latest/reference/components/pyroscope/pyroscope.write/).

## Operational requirements and validation

Tempo's pinned distributed installation needs Kafka and object storage; Pyroscope's
pinned v2 topology needs object storage and a persistent metastore quorum. Their
installation chapters describe version-specific values, capacity and placement.
Backend NetworkPolicies must prevent tenant header bypass.

No new Grafana org-sync component, backend operator or rule distributor is required
for these signals. Collect backend/gateway metrics and availability alerts into
`infrastructure`, including storage, Kafka lag, exporter failures and data freshness.

Tests cover authenticated OTLP HTTP/native gRPC forwarding and org isolation
contracts, and examples are rendered/validated locally. Real TokenReview, rotating
projected tokens, backend storage/querying, network isolation and failure recovery
remain production rollout acceptance checks.
