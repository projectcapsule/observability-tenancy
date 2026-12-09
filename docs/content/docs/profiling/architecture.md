---
title: "Architecture"
weight: 20
---

Pyroscope's storage tenancy uses `X-Scope-OrgID`, with multi-tenancy explicitly
enabled. A profile label named `namespace`, `service_name` or `org` does not
select or authorize that storage org. Pyroscope delegates authentication to an
access layer; see its [tenant documentation](https://grafana.com/docs/pyroscope/latest/configure-server/about-tenant-ids/).

```mermaid
flowchart LR
  Pprof[Application pprof endpoints] --> Scraper[Platform-owned per-org Alloy]
  Scraper -->|profile push and fixed org header| Distributor[Pyroscope distributor]
  Distributor --> Segments[Segment writers]
  Segments --> Bucket[Profile object storage]
  Segments --> Metadata[Three-member metastore]
  User[Grafana or API user] --> Access[OIDC read-proxy]
  Access --> Frontend[Pyroscope query frontend]
  Frontend --> Backend[Query backends]
  Backend --> Bucket
  Backend --> Metadata
```

The installation example selects Pyroscope v2 storage in distributed mode. Its
stateful metastore needs persistent storage and a quorum; the collector is a
separate deployment with an explicit org. Backend NetworkPolicies allow only the
trusted platform namespace, preventing tenant Pods from bypassing the access
layer by choosing their own header.

## Supported ingestion choices

- **pprof pull:** Alloy discovers explicitly selected application Pods, scrapes
  their profile endpoints and writes with a platform-owned org header. The
  [collection guide]({{< relref "/docs/profiling/guide" >}}) demonstrates this for Go.
- **SDK push:** supported language SDKs submit profiles to Pyroscope's ingestion
  API. For untrusted writers, they need a suitable authenticated gateway. The
  existing generic proxy can handle supported HTTP ingestion paths with explicit
  OIDC `write-profiles` grants as an optional, different policy.
- **eBPF:** Alloy can collect supported host/process profiles using an appropriately
  privileged, node-scoped deployment. The non-root pprof/logging examples do not
  provide the host access needed by that mode.

The profile wire format is not a Loki PushRequest or a Prometheus WriteRequest.
The metrics/logs `/push` handlers are therefore unsuitable. Likewise, OTLP
profiles are a separate signal/protocol capability: do not assume every
OpenTelemetry SDK or the Tempo `/v1/traces` endpoint accepts them. Check the
selected Pyroscope/collector/SDK versions before adopting that ingestion path.

## Query compatibility

The [Pyroscope public API](https://grafana.com/docs/pyroscope/latest/reference-server-api/)
includes unary Connect requests over HTTP, including JSON/protobuf query methods.
The generic `read-proxy` can preserve those HTTP bodies and headers while
enforcing OIDC/org grants. The example allowlist selects named query methods;
it does not expose ingestion, ad-hoc profile upload, tenant-settings or admin APIs.
This is not a claim of end-to-end native gRPC support.

Grafana org-sync continues to use the existing selected grants. No profiling
operator, separate membership controller or profile rule distributor is needed.
Profiling availability alerts use ordinary metrics collected into the
infrastructure org.

## Namespace-driven authorization gap

The per-org pprof pipeline limits discovery to named namespaces and uses a fixed
header. `observe.addons.projectcapsule.dev/org` remains the one org
mapping key, but the example is not an automatic namespace-to-writer controller.
Platform deployment tooling must keep the mapping and pipeline aligned.

For self-service tenant ServiceAccounts, the existing TokenReview/selector policy
must be wired into a profile HTTP ingestion route. It is already shared by
metrics/logs and the dedicated OTLP proxy, whose export allowlist does not include
Pyroscope pprof/Push endpoints. See the [assessment]({{< relref "/docs/guides/tracing-profiling-compatibility" >}})
for the proposed shared extension and the explicit-OIDC alternative.

Do not add `__tenant_id__` to profile labels expecting Loki-style routing.
Configure separate Pyroscope writers/endpoint headers for the desired orgs;
the [Alloy writer reference](https://grafana.com/docs/alloy/latest/reference/components/pyroscope/pyroscope.write/)
describes its supported headers and internal-label behavior.
