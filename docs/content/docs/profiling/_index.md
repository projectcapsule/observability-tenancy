---
title: "Profiling"
description: "Install multi-tenant Pyroscope, collect continuous profiles and query them from the correct Grafana org."
weight: 50
---

- [Installation]({{< relref "/docs/profiling/installation" >}}): Pyroscope v2 Helm values, persistent metastore, object storage and authorized query access.
- [Architecture]({{< relref "/docs/profiling/architecture" >}}): pprof, SDK push, tenant headers and the current proxy boundaries.
- [Collect and query profiles]({{< relref "/docs/profiling/guide" >}}): an Alloy pprof collector, Grafana provisioning and live verification.

The [compatibility assessment]({{< relref "/docs/guides/tracing-profiling-compatibility" >}})
explains when the existing generic proxy is sufficient and what is missing for
the namespace/ServiceAccount-selector write policy.
