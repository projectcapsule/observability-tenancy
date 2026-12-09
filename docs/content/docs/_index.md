---
title: Documentation
weight: 10
---

Choose a guide for the type of observability you want to set up:

- [Metrics]({{< relref "/docs/metrics/guide" >}}): Prometheus/Alloy collection, org routing and PromQL.
- [Logging]({{< relref "/docs/logging/guide" >}}): Alloy/Vector, namespace-label routing or Loki proxy, and LogQL.
- [Tracing]({{< relref "/docs/tracing" >}}): Tempo, OTLP collection and authorized trace queries.
- [Profiling]({{< relref "/docs/profiling" >}}): Pyroscope, continuous profiles and query access.
- [Alerting]({{< relref "/docs/alerting/guide" >}}): rules, evaluation, notifications and infrastructure monitoring.
- [Grafana]({{< relref "/docs/grafana/guide" >}}): identity, organizations, datasources and dashboards.

Each subject also contains its component's installation, architecture and usage
chapters. [Shared tenancy and access]({{< relref "/docs/guides" >}}) covers common
contracts and the read proxy. [Development]({{< relref "/docs/development/contributing" >}})
explains the locked Devbox shell, Task workflows and documentation checks.

See the [compatibility assessment]({{< relref "/docs/guides/tracing-profiling-compatibility" >}}) for authenticated OTLP ingestion, HTTP query access and remaining profile-ingestion work.
