---
title: "Ingestion proxy monitoring"
weight: 30
---

`cortex-proxy` and `loki-proxy` expose `/metrics` on port **8081** by default.
`--metrics-bind-address` changes this listener. `/healthz` and `/readyz` use the
separate health listener, default **10080**. `/alive` on the ingestion listener
(default **8080**) returns 503 during shutdown. Process health is not a backend
delivery check.

```sh
kubectl -n monitoring port-forward service/cortex-proxy 18081:8081
curl --fail http://127.0.0.1:18081/metrics
```

For Loki, forward its Service instead. The metric namespace is `cortex_proxy`
or `loki_proxy`:

| Suffix after the metric namespace | Meaning |
| --- | --- |
| `_write_auth_decisions_total{outcome=...}` | ServiceAccount checks: allowed, unauthenticated, forbidden or unavailable |
| `_timeseries_batches_received_total` | Incoming batches |
| `_timeseries_batches_received_bytes` | Histogram of received batch sizes |
| `_timeseries_received_total{tenant=...}` | Series/streams grouped for delivery |
| `_timeseries_requests_total{tenant=...}` | Outgoing per-tenant requests |
| `_timeseries_request_errors_total{tenant=...}` | Outgoing delivery errors |
| `_timeseries_request_duration_seconds{code=...,tenant=...}` | Outgoing request duration histogram |

The timeseries counters use `tenant=""` for the aggregate count as well as
individual tenant values. Runtime and controller-runtime metrics are available
on the same endpoint. The ingestion charts can install a ServiceMonitor with
`monitoring.enabled: true`; its CRD must exist first.

Incoming acknowledgements can hide upstream failures when `tenant.acceptAll` is
enabled. Verify outgoing error counters, query freshly ingested data, and check
backend storage rather than relying on Pod Ready or a successful push alone.
ServiceAccount authentication and authorization failures always return their
401/403/503 status, regardless of `tenant.acceptAll`.
Resource limits include a compressed input cap of 8 MiB, a configurable decoded
body limit (32 MiB by default), and a 64 MiB default in-flight input byte budget.
The byte budget excludes protobuf object overhead and outgoing buffers; it is
not a process-memory limit.

The newer components have their own metrics and readiness semantics:
[read-proxy]({{< relref "/docs/guides/read-proxy/usage#health-and-troubleshooting" >}}),
[Grafana sync]({{< relref "/docs/grafana/grafana-org-sync/usage#health-and-troubleshooting" >}}), and
[rule distribution]({{< relref "/docs/alerting/cortex-rule-distributor/usage#health-and-troubleshooting" >}}).
