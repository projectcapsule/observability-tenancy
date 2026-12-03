---
title: "Overview"
weight: 10
---

Observability Tenancy connects Kubernetes namespace and access metadata to
Cortex, Grafana Mimir, Loki and Grafana, with integration guides for Tempo traces
and Pyroscope profiles. You can use each component independently.
The charts do not install these backends, Grafana, an identity provider, or tenant
admission policies.

## Start with an end-to-end guide

| Type | Guide |
| --- | --- |
| Metrics | [Collect with Prometheus or Alloy, route by namespace and query]({{< relref "/docs/metrics/guide" >}}) |
| Logging | [Collect with Alloy or Vector, choose direct or proxy routing and query]({{< relref "/docs/logging/guide" >}}) |
| Tracing | [Install Tempo, receive OTLP and query traces]({{< relref "/docs/tracing" >}}) |
| Profiling | [Install Pyroscope, collect profiles and query them]({{< relref "/docs/profiling" >}}) |
| Alerting | [Distribute rules, inspect evaluation and deliver notifications]({{< relref "/docs/alerting/guide" >}}) |
| Grafana | [Configure orgs, OAuth, datasources and dashboards]({{< relref "/docs/grafana/guide" >}}) |

## Component references

Each component retains installation, architecture and usage chapters within its
subject area. Deploy only the parts your chosen topology needs.

| Component | Purpose | Installation |
| --- | --- | --- |
| `cortex-proxy` | Split remote-write metrics into storage organisations | [Metrics ingestion]({{< relref "/docs/metrics/cortex-proxy/installation" >}}) |
| `loki-proxy` | Split protobuf log batches into storage organisations | [Log ingestion]({{< relref "/docs/logging/loki-proxy/installation" >}}) |
| `otlp-proxy` | Authenticate ServiceAccounts and route OTLP/HTTP and native gRPC by namespace org | [OTLP ingestion]({{< relref "/docs/tracing/otlp-proxy/installation" >}}) |
| `read-proxy` | Verify OIDC identities and authorise every requested organisation | [Query access]({{< relref "/docs/guides/read-proxy/installation" >}}) |
| `grafana-org-sync` | Reconcile Kubernetes grants into Generic OAuth org mappings | [Grafana organisation sync]({{< relref "/docs/grafana/grafana-org-sync/installation" >}}) |
| `cortex-rule-distributor` | Copy PrometheusRule groups to Cortex or Mimir organisations | [Rule distribution]({{< relref "/docs/alerting/cortex-rule-distributor/installation" >}}) |

## Tenancy model

A **storage organisation** is the exact `X-Scope-OrgID` understood by the backend.
It can collect data from several Kubernetes namespaces. A **Grafana organisation**
has its own numeric ID; its name must match the storage ID when using org-sync.
These identities are related by configuration, not by matching numeric IDs.

- Org routing supports both the Namespace annotation and label
  `observe.addons.projectcapsule.dev/org`. The annotation takes precedence; the
  same-key label is used only when it is absent. Write paths require one resolved
  org and reject conflicting label/annotation values.
- The rule distributor accepts comma-separated destinations in Namespace and
  PrometheusRule annotations. A label can supply one fallback destination.
- The direct Alloy/Vector examples read a matching single-org Namespace label
  mirror. Their discovery path does not read org annotations directly.
- Selected RoleBindings grant users/groups query, editing and notification access.
  Follow the [authorization contract]({{< relref "/docs/guides/authorization" >}}).
- Selector and opt-in keys use `observability.addons.projectcapsule.dev/` and
  remain labels. See the [metadata compatibility table]({{< relref "/docs/guides/namespace-association#label-and-annotation-compatibility" >}}).
- Optional ServiceAccount write authentication uses namespace selection and an
  explicitly labelled account. Follow the [writer guide]({{< relref "/docs/guides/service-account-auth" >}}).

Capsule is optional: the applications watch ordinary Kubernetes resources.
Your platform must protect routing labels/annotations and trusted authorization bindings
from changes that could grant access to another organisation.

## Typical deployment

```mermaid
flowchart LR
  Collectors[Metrics and log collectors] --> Write[Write proxies]
  Write --> Storage[Cortex / Mimir / Loki]
  Collectors -->|optional direct log routing| Storage
  Senders[Tenant SDKs or Alloy] -->|ServiceAccount token and OTLP| OTLP[OTLP proxy]
  OTLP --> Tempo[Tempo or enabled OTLP backends]
  Pprof[Platform per-org Alloy] --> Profiles[Pyroscope]
  Users[OIDC users and Grafana] --> Read[Read proxies]
  Read --> Storage
  Read --> Tempo
  Read --> Profiles
  Grants[Kubernetes access grants] --> Read
  Grants --> Sync[Grafana org-sync]
  Sync --> Grafana[Grafana Generic OAuth]
  Rules[PrometheusRules] --> Distributor[Cortex rule distributor]
  Distributor --> Ruler[Cortex / Mimir Ruler]
```

Configure ingestion first, then read access and Grafana, and add rule distribution
when the Ruler is ready. Datasources, dashboards, storage organisations and
notification receivers remain owned by your deployment tooling.

## Images and charts

Install from this checkout with `helm upgrade --install ... ./charts/COMPONENT`.
Select an image tag you have built or published. New component names and charts
are not available from OCI until a release publishes them. Local
`task image:build:COMPONENT KO_TAGS=local` builds into Docker and does not publish;
load that image onto your test nodes and use `image.pullPolicy=Never` there.
See [development]({{< relref "/docs/development/contributing" >}}) for workflows.

Tempo/Pyroscope are installed from their upstream charts. The dedicated
`otlp-proxy` supplies ServiceAccount-authenticated OTLP/HTTP and native gRPC.
The generic `read-proxy` supplies scoped HTTP queries and optional explicit-OIDC
HTTP writes. Pyroscope's native profile write API still needs a suitable route
to use the shared ServiceAccount policy; see the
[compatibility assessment]({{< relref "/docs/guides/tracing-profiling-compatibility" >}}).
