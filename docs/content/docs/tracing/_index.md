---
title: "Tracing"
description: "Install multi-tenant Tempo, send OpenTelemetry traces and query them through authorized Grafana access."
weight: 40
---

- [Installation]({{< relref "/docs/tracing/installation" >}}): pinned Tempo Helm values, Kafka, object storage, network isolation and query access.
- [Architecture]({{< relref "/docs/tracing/architecture" >}}): protocols, tenant boundaries and current proxy compatibility.
- [Collect and query traces]({{< relref "/docs/tracing/guide" >}}): Alloy, application instrumentation, Grafana and live verification.

For tenant-managed collection, install the [dedicated OTLP proxy]({{< relref "/docs/tracing/otlp-proxy" >}})
to authenticate ServiceAccounts over HTTP or native gRPC. The
[compatibility assessment]({{< relref "/docs/guides/tracing-profiling-compatibility" >}})
explains how OTLP, query access and profiling ingestion fit together.
