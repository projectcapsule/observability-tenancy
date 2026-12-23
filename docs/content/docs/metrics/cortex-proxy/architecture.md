---
aliases: ["/docs/cortex-proxy/architecture/"]
title: "Architecture"
weight: 20
---

The metrics proxy accepts Snappy-compressed Prometheus remote-write protobuf.
It evaluates optional CEL rules over the original metric name and all metric
labels. Rules compute org IDs directly or resolve Capsule Tenant metadata from
a label value. All matching destinations are deduplicated. If none matches, the
existing namespace/default routing applies. Series are grouped into one request
per destination at a fixed Cortex or Mimir write endpoint.

```mermaid
flowchart LR
  Collector[Prometheus / Alloy] --> Decode[Decode and bound write batch]
  Namespaces[Namespace informer] --> Mapping[Namespace to org cache]
  Tenants[Optional Capsule Tenant informer] --> TenantMapping[Tenant to org cache]
  Decode --> Route[Resolve every series]
  Mapping --> Route
  TenantMapping --> Route
  Route --> Split[Split batch by org]
  Split --> Backend[Cortex / Mimir remote write]
```

One shared Namespace informer and an optional Capsule Tenant informer keep
lookups local and cache each mapping for the duration of an incoming batch.
Optional ServiceAccount
TokenReview authentication runs before forwarding and restricts writes to the
selected account's namespace organisation. Trusted collector mode remains
available when that feature is disabled.

The proxy owns delivery and tenant headers. It does not store metrics, evaluate
Prometheus recording rules, create organisations, or authorize queries. Namespace selection filters
watched routing metadata; it does not prove that arbitrary input labels are
trustworthy. Preserve namespace labels on collector output and protect the write
endpoint and routing metadata.

Its health listener reports process readiness; verify backend delivery with
proxy error counters and stored metrics, especially when `tenant.acceptAll` is
enabled. See the [shared configuration]({{< relref "/docs/guides/write-configuration" >}}).
