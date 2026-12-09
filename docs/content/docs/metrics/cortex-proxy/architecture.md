---
aliases: ["/docs/cortex-proxy/architecture/"]
title: "Architecture"
weight: 20
---

The metrics proxy accepts Snappy-compressed Prometheus remote-write protobuf.
It uses each sample's configured namespace label to find the namespace's org
annotation, groups series by destination, and sends one batch per organisation
to a fixed Cortex or Mimir write endpoint.

```mermaid
flowchart LR
  Collector[Prometheus / Alloy] --> Decode[Decode and bound write batch]
  Namespaces[Namespace informer] --> Mapping[Namespace to org cache]
  Decode --> Route[Resolve every series]
  Mapping --> Route
  Route --> Split[Split batch by org]
  Split --> Backend[Cortex / Mimir remote write]
```

One shared Namespace informer serves all tenants. Optional ServiceAccount
TokenReview authentication runs before forwarding and restricts writes to the
selected account's namespace organisation. Trusted collector mode remains
available when that feature is disabled.

The proxy owns delivery and tenant headers. It does not store metrics, evaluate
rules, create organisations, or authorize queries. Namespace selection filters
watched routing metadata; it does not prove that arbitrary input labels are
trustworthy. Preserve namespace labels on collector output and protect the write
endpoint and routing metadata.

Its health listener reports process readiness; verify backend delivery with
proxy error counters and stored metrics, especially when `tenant.acceptAll` is
enabled. See the [shared configuration]({{< relref "/docs/guides/write-configuration" >}}).
