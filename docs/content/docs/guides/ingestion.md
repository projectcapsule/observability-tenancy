---
title: "Proxies"
weight: 30
---

| Proxy | Input | Destination | Guide |
| --- | --- | --- | --- |
| `cortex-proxy` | Prometheus remote-write protobuf | One Cortex/Mimir write request per resolved org | [Metrics ingestion]({{< relref "/docs/metrics/cortex-proxy/usage" >}}) |
| `loki-proxy` | Loki push protobuf | One Loki write request per resolved org | [Log ingestion]({{< relref "/docs/logging/loki-proxy/usage" >}}) |
| `otlp-proxy` | ServiceAccount-authenticated OTLP/HTTP or native gRPC | One configured OTLP backend per enabled signal/transport | [OTLP ingestion]({{< relref "/docs/tracing/otlp-proxy/usage" >}}) |
| `read-proxy` | OIDC-authenticated query or enabled Mimir management request | One fixed backend with the authorized tenant header | [Queries and alerting]({{< relref "/docs/guides/read-proxy/usage" >}}) |

Cortex and Loki ingestion resolve the Namespace identified by each series or
stream. OTLP ingestion resolves the verified ServiceAccount's Namespace.
All three use the [same org mapping contract]({{< relref "/docs/guides/namespace-association" >}}):
`observe.addons.projectcapsule.dev/org` annotations take precedence, with a
same-key single-org label fallback. Invalid, multi-org or conflicting mappings
cannot authorize writes.

Cortex/Loki proxies can serve trusted platform collectors or enable optional
[ServiceAccount authentication]({{< relref "/docs/guides/service-account-auth" >}}).
The OTLP proxy always requires an eligible ServiceAccount token. Namespace and
account eligibility use labels, independently of the org annotation.
The read proxy authorizes requested scopes through
[selected RBAC grants]({{< relref "/docs/guides/authorization" >}}).

For Grafana organisation mappings and rule distribution, see the
[component index]({{< relref "/docs/getting-started/overview" >}}). Ingestion settings are described in
[configuration]({{< relref "/docs/guides/write-configuration" >}}), with [monitoring]({{< relref "/docs/guides/monitoring" >}}) separately.
