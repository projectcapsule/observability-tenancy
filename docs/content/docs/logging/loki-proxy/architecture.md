---
aliases: ["/docs/loki-proxy/architecture/"]
title: "Architecture"
weight: 20
---

The logs proxy accepts Snappy-compressed Loki protobuf PushRequest batches.
It resolves each stream's namespace labels through one shared Kubernetes
Namespace cache and sends a separate batch for each storage organisation.

```mermaid
flowchart LR
  Collector[Log collector] --> Decode[Decode and bound protobuf push]
  Namespace[Namespace informer] --> Cache[Namespace to org cache]
  Cache --> Route[Resolve each stream]
  Decode --> Route
  Route --> Split[Split by org]
  Split --> Loki[Loki write endpoint]
```

The configured backend URL is fixed. The outgoing org header comes from trusted
routing metadata, with the configured fallback and prefix rules. Optional
ServiceAccount authentication shares the metrics proxy's namespace selector,
account label and TokenReview contract.

This process does not query logs, authenticate OIDC users or store log chunks.
Run the read proxy on the query path. JSON pushes are not supported by this
implementation; collectors must emit the documented protobuf wire format.
Readiness does not prove Loki accepted the outgoing batch: inspect delivery
errors and query the intended organisation.
