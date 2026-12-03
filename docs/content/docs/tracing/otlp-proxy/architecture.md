---
title: "Architecture"
weight: 20
---

```mermaid
flowchart LR
  Sender[Tenant SDK or Alloy] -->|OTLP and ServiceAccount bearer token| Proxy[OTLP proxy replicas]
  Proxy -->|TokenReview and live metadata| API[Kubernetes API]
  API --> Mapping[Namespace org annotation and account opt-in]
  Proxy -->|Verified org header and unchanged OTLP| Tempo[Tempo OTLP receiver]
  Proxy -->|Optional configured signals| Other[OTLP metrics or logs backend]
```

Every request is authenticated through Kubernetes TokenReview with the configured
audience. The proxy checks the live ServiceAccount UID, deletion state and opt-in
label selector, then the namespace selector and its
`observe.addons.projectcapsule.dev/org` annotation. The annotation supplies exactly one
org. There is no default org, namespace-name fallback or caller-controlled prefix
in this component. API failures deny forwarding with a retryable unavailable error.
A same-key single-org label remains a compatibility fallback when the annotation
is absent. A multi-org annotation is rejected for ingestion and cannot use that fallback.

The policy is shared with metrics/log write authentication through
`internal/writeauth`. The proxy does not create accounts, change namespace labels,
provision Grafana orgs or require per-writer RoleBindings. The platform controls
namespace selection/mapping; tenants may create opted-in accounts in eligible
namespaces. Each request performs one TokenReview and two live metadata reads.

Before forwarding, the proxy replaces all caller org headers and strips bearer
tokens, cookies and forwarded identity headers. Span/resource attributes and
ServiceAccount labels cannot choose the storage org. All data in a request belongs
to that authenticated namespace's org. A mixed-org collector must split into
separately authenticated per-org pipelines before this boundary.

## Transport and routing

The listener accepts HTTP/1.1 and HTTP/2, including native cleartext HTTP/2 inside
the cluster and HTTP/2 over configured TLS. The chart exposes ports 4318 and 4317
on that listener. HTTP requests and gRPC exports have separately configured
upstreams; no transport conversion is performed.

| Signal | OTLP/HTTP path | Native gRPC method |
| --- | --- | --- |
| Traces | `/v1/traces` | `/opentelemetry.proto.collector.trace.v1.TraceService/Export` |
| Metrics | `/v1/metrics` | `/opentelemetry.proto.collector.metrics.v1.MetricsService/Export` |
| Logs | `/v1/logs` | `/opentelemetry.proto.collector.logs.v1.LogsService/Export` |

Only configured signal/transport pairs are available. Queries, reflection,
arbitrary RPCs and OTLP profiles are not exposed. HTTP upstream URLs can contain
a path prefix: a root ending `/otlp` receives `/otlp/v1/metrics`, for example.
Native gRPC URLs must have no path prefix and use HTTP/2 to the backend.

Bodies, content encoding, backend partial-success responses, gRPC metadata and
response trailers pass through. The proxy does not decode or transform OTLP.
The metrics/logs backends must support native OTLP at the configured endpoints;
pointing to the existing Snappy `/push` proxies does not convert the protocol.
Pyroscope's pprof/Push API also needs its own ingestion route and is not covered
by this component. See the [compatibility assessment]({{< relref "/docs/guides/tracing-profiling-compatibility" >}}).

## Bounds and delivery

Requests authenticate before body buffering. The wire-body limit and concurrency
limit bound active buffers; defaults are 8 MiB and eight requests per replica.
Budget memory above their product for buffer allocation, HTTP/2, Go and API clients.
Compressed bytes and gRPC framing count toward the wire limit; configure decoded
message/decompression limits on receivers too.

Authentication, reading and upstream forwarding share a request deadline. Client
cancellation propagates to the backend. Overload returns HTTP 429 with Retry-After,
or gRPC ResourceExhausted with RetryInfo; unavailable backends produce retryable
gateway errors. There is no persistent queue or automatic replay. Collector/SDK
exporters own retries, batching and durable buffering. An acknowledgment is the
backend response, and cancellation/retries can still produce duplicate telemetry.
See the [OTLP delivery specification](https://opentelemetry.io/docs/specs/otlp/).

Replicas are stateless and require no leader election. Graceful shutdown stops
new connections and drains active requests up to its configured deadline.
Certificates/CA files are loaded at startup: roll replicas after changing them.
Keep backend Services isolated so tenant Pods cannot bypass this authorization.
