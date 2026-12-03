---
title: "OTLP proxy"
weight: 40
---

`otlp-proxy` authenticates tenant ServiceAccounts and forwards OTLP/HTTP and
native OTLP/gRPC using the org assigned to the sender's namespace.

- [Installation]({{< relref "/docs/tracing/otlp-proxy/installation" >}}): Helm, backend isolation and sender credentials.
- [Architecture]({{< relref "/docs/tracing/otlp-proxy/architecture" >}}): trust boundary, transports and delivery behavior.
- [Usage]({{< relref "/docs/tracing/otlp-proxy/usage" >}}): Alloy, SDKs, verification and operations.
