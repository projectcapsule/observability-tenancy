---
title: "Tenant billing estimates"
weight: 20
---

The `capsule-billing` chart calculates costs from **Capsule quota allocations** and optional measured usage. Ordered pricing rules select quota systems and tariffs using Tenant or
namespace labels. Tenant and namespace fees use the same price format as resource
charges. All default and installation-example prices are zero.

## Pricing rules

```yaml
pricing:
  currency: EUR
  rules:
    - name: production
      match:
        namespaceSelector:
          matchLabels: {environment: prod}
      quotaSystems: [GlobalResourceQuota, ResourcePool]
      namespace: {price: 5, period: month}
      resources:
        requests.cpu: {price: 0.10, period: hour, unitSize: 1, unit: cores}
        limits.memory: {price: 0.02, period: hour, unitSize: 1073741824, unit: GiB}
    - name: development
      match:
        namespaceSelector:
          matchLabels: {environment: dev}
      quotaSystems: [GlobalResourceQuota, ResourcePool]
      namespace: {price: 0, period: month}
      resources:
        requests.cpu: {price: 0.02, period: hour, unitSize: 1, unit: cores}
        limits.memory: {price: 0.005, period: hour, unitSize: 1073741824, unit: GiB}
    - name: default
      match: {}
      quotaSystems: [TenantResourceQuota, GlobalResourceQuota, ResourcePool, CustomQuota, GlobalCustomQuota]
      tenant: {price: 0, period: month}
      namespace: {price: 0, period: month}
      resources: {}
```

The rates above are illustrative. Adapt the zero-priced
[tariff overlay]({{< relurl "examples/billing/pricing.values.yaml" >}}) for an
installation.

The **first matching rule wins**, independently for each namespace and Tenant.
A rule is a complete tariff: omitted fees/resources and unselected quota systems
have zero prices; rules do not merge or stack. A final `match: {}` catch-all is
required. At most 32 rules are supported and their names must be unique.

`tenantSelector.matchLabels` matches Tenant metadata. A namespace can match its
own labels and its owning Tenant's labels; when both selectors are present, both
must match. Selectors support exact, nonempty `matchLabels` values. Namespace
rules cannot configure a Tenant fee. Tenant fees and Tenant-scoped quota
quantities use Tenant/default rules and are counted once, including for a Tenant
with no namespaces. A mixed dev/prod Tenant receives each namespace's tariff.
Adding a Tenant or namespace requires no pricing configuration entry.

Every price has `price` and `period` (`hour`, `day` or `month`). `unitSize` defaults
to `1`; optional `unit` is a display label. Quantities stay in native units:
CPU cores, memory/storage bytes, object counts or a custom quota's own unit.
Every resource key is supported, including extended Kubernetes resource names.
Custom quotas use `custom/<quota-name>` as their price key.

```text
hourly charge = reported quantity / unitSize × price / hours in pricing period
```

An hour is one hour, a day is 24 hours, and a month uses the actual number of
hours in the current UTC calendar month. A one-CPU allocation reported for ten
minutes accrues approximately one sixth of its hourly tariff. The pricing period
is the tariff unit, not a minimum charge or a rounding interval.

## Capsule inputs

| Quota system | Allocated quantity used for billing |
| --- | --- |
| TenantResourceQuota | `capsule_tenant_resource_usage`; namespace usage is preferred when `capsule_tenant_namespace_resource_usage` is available |
| GlobalResourceQuota | `capsule_global_resource_quota_namespace_usage` |
| ResourcePool | `capsule_pool_namespace_usage` (claimed allocation) |
| CustomQuota | `capsule_custom_quota_resource_usage` |
| GlobalCustomQuota | Sum of `capsule_global_custom_quota_resource_item_usage` by namespace, or `capsule_global_custom_quota_namespace_usage` when available |

`requests.cpu` and `limits.cpu` select the resource label on the quota usage
metric. These are the amounts accounted against the quota, not runtime CPU/RAM
utilization. ResourcePool claims remain billable until released; deleting a Pod
does not necessarily release its pool claim. Quota allocation billing requires no
cAdvisor collection, per-Tenant fractions or new pool metrics. Upstream Capsule
input names retain their `_usage` suffix; the billing records call them allocated.

The rules normalize `target_namespace` into the actual `namespace`, resolve its
Tenant through `capsule_tenant_namespace_relationship`, and retain `system`,
`quota`, `resource` and `scope`. The exporter's scrape namespace is not used for
attribution. Replicated metric sources are deduplicated before quantities are
summed. Selecting overlapping quota systems is additive and can charge the same
reservation more than once; select the systems defining the intended contracts.

A shared global hard limit is a budget, not a separate namespace allocation.
The dashboard shows attributable limits for reference; charges use allocated
quantities. It does not multiply a shared cap by the namespace count. Tenant
aggregate usage is not also charged when its namespace quantities are present.
Cluster-scoped GlobalCustomQuota usage remains at Tenant scope when an owner is
explicitly declared. Global usage is attributed to a Tenant only through a
`capsule_global_resource_quota_info` / `capsule_global_custom_quota_info` ownership
metric, or the matching `kube_customresource_capsule_*_info` metadata metric.
Names and current claim membership are not used to guess an owner.

Existing releases can provide global owner metadata through kube-state-metrics,
without modifying Capsule. Tenant-generated GlobalResourceQuotas already carry
`projectcapsule.dev/tenant`; administrator-created global quotas must declare
that label when their Tenant-scoped quantities should be billed. For namespace
pricing of GlobalCustomQuotas, enable their existing
`spec.options.emitMetricPerClaimUsage` option unless a namespace aggregate is
already exposed. Legacy quota metrics available only at Tenant scope follow
Tenant tariffs; a namespace tariff cannot split an unreported Tenant quantity.

## Optional measured usage

Enable `usage.enabled` and price `used.cpu` or `used.memory` in the same ordered
pricing rules. The `usage.queries` map is configurable: its `cpu` and `memory`
defaults use cAdvisor CPU rates and minute-average memory working-set bytes.
Override either, or add a query and its matching `used.<key>` tariff. See the
[usage overlay]({{< relurl "examples/billing/usage.values.yaml" >}}) for the exact
default queries and zero-priced tariffs.

Each query must return exactly one finite, nonnegative quantity per
`(cluster, namespace)` in native units. Queries own source selection, container
filtering and replica deduplication. Defaults calculate CPU rates before
aggregation, excluding sandbox/parent containers and preserving separate
container `id` values across restarts. A sustained CPU rate of 0.2 cores for ten
minutes is approximately 0.0333 core-hours.

Supply the inputs through the existing evaluator or `prometheus.scrapeConfigs`.
Mark authoritative usage targets `billing_source=usage`, or configure
`usage.healthSelector`. All selected targets must be up; overridden queries must
use the same authoritative sources. The default `usage.emptyNamespacesQuery`
uses `kube_namespace_status_phase` and `kube_pod_status_phase` from healthy
kube-state-metrics to prove zero active workloads. It is configurable and must
return 1 for proven empty namespaces. The default CPU/memory queries use the
result as zero; arbitrary resource queries must provide their own explicit
zeros. An empty Pod inventory cannot prove zero storage or other resource use.
Set the proof query to `""` to disable it. Missing inventory is not proof of emptiness.

Missing, duplicate, negative or nonfinite measurements cannot become free usage,
even when empty-namespace proof is present. Positive `used.*` prices require the
toggle and a configured query. Missing required quantities or failed usage
scrapes make the affected total incomplete; zero prices disable a charge.
Measured usage is counted once per namespace, independently of `quotaSystems`.
Pricing both `requests.cpu` and `used.cpu` deliberately adds allocation and
measured-consumption charges. Periods and units use the existing price format.

`capsule:billing:allocated` reports native quota allocations;
`capsule:billing:used` reports native measured quantities. The quota table shows
Allocated units; a measured-usage table shows its units, price and hourly cost.
Both sources feed the same monetary records and tenant/infra distribution.
Sampling cannot reconstruct usage missed between scrapes.

## Labels used by selectors

Use administrator-controlled labels for tariff selection. Export the label keys
referenced by pricing rules. The default metadata inputs
are `kube_namespace_labels` and `kube_customresource_capsule_tenant_labels`;
`metrics.namespaceLabels` and `metrics.tenantLabels` can select equivalent metric
families. They must expose `namespace` or `tenant`, plus Kubernetes labels as
`label_<sanitized_key>`. For example, `billing.example.com/tier` becomes
`label_billing_example_com_tier`. Conflicting configured keys after sanitization
are rejected.

Adapt the kube-prometheus-stack
[metadata overlay]({{< relurl "examples/billing/metadata.values.yaml" >}}), merging
its RBAC and custom-resource entries with existing entries. Namespace labels need
the kube-state-metrics label allowlist; Tenant label and global-owner metrics use
its custom-resource metadata support. See the upstream
[namespace metrics](https://github.com/kubernetes/kube-state-metrics/blob/main/docs/metrics/cluster/namespace-metrics.md)
and [custom-resource configuration](https://github.com/kubernetes/kube-state-metrics/blob/main/docs/metrics/extend/customresourcestate-metrics.md).

A missing label on a healthy metadata record simply does not match that selector.
Missing metadata records, contradictory label snapshots or a metadata scrape
outage cannot silently fall through to a cheaper tariff: the affected total is
unavailable. Ensure the selected keys are actually exported; an omitted allowlist
key is indistinguishable from a label absent on the Kubernetes object. Metadata
is required only for selector types used in pricing rules.

## Evaluate and distribute

Use one evaluator with access to the required Capsule quantities and metadata.
If an existing Prometheus already has those inputs, install just the recording
rules. The optional private Prometheus is useful when raw metrics otherwise live
in isolated backend organisations. It scrapes every 15 seconds and evaluates the
billing group every minute. A single replica avoids duplicate cost records.

Adapt the [source values]({{< relurl "examples/billing/values.yaml" >}}) and optional
tariff overlay:

```sh
helm upgrade --install capsule-billing ./charts/capsule-billing \
  --namespace monitoring --create-namespace \
  --values docs/examples/billing/values.yaml \
  --values docs/examples/billing/pricing.values.yaml
```

Prometheus Operator CRDs are required. The optional dashboard needs Grafana
Operator and an explicit administrator-owned instance selector. Configure a
consistent `cluster` label and keep all `billing_source="capsule"` and, when
needed, `billing_source="metadata"` targets healthy. Billing rules set
`rule-scope: disabled` so organisation rule distributors do not evaluate them
again in each org.

All billing recordings use `capsule:billing:`. Private intermediates use
`capsule:billing:internal:` and are explicitly excluded from remote write.
The private evaluator sends public `capsule:billing:*` records with a nonempty
`tenant` label. All distributed records retain the original Capsule Tenant name;
namespace records also retain `namespace`, and detailed charges identify
`pricing_rule`, resource and quota system. Raw quota/label inputs remain private.
The private Prometheus is not a Grafana datasource, and its NetworkPolicy denies
API ingress.

For separate Tenant organisations and an infrastructure copy, configure the
**Cortex write proxy**:

```yaml
config:
  metricRoutes:
    - metrics: ["capsule:billing:*"]
      match: '"tenant" in labels && labels["tenant"] != ""'
      capsuleTenant: 'labels["tenant"]'
    - metrics: ["capsule:billing:*"]
      match: '"tenant" in labels && labels["tenant"] != ""'
      organization: '"infrastructure"'
  tenant:
    tenantLabel: ""
```

The first rule resolves the destination org from watched Capsule Tenant metadata,
using the same platform-controlled `observe.addons.projectcapsule.dev/org`
annotation as namespace routing. Tenant RBAC/watch setup is enabled when a
`capsuleTenant` route is used. Enable `setCapsuleTenantAsDefault` only if Tenant
names are the intended org IDs. A configured `config.selector` must match the
namespaces and Tenants being resolved.

`metrics` accepts exact names or `*` globs; omitted/empty lists accept all
metrics. Any list entry may match, and the filter and CEL predicate must both
match. Filters are checked before CEL. Every matching rule runs.
The second rule sends one copy to infrastructure. Destinations are deduplicated;
metadata enrichment/removal stays local to each destination. Keeping
`tenant.tenantLabel` empty preserves the original Tenant identity across copies.
Unknown explicit Tenant targets reject the batch. Existing ServiceAccount
permissions still apply to every destination, so use the trusted collector path
for platform-wide fan-out. See the
[proxy overlay]({{< relurl "examples/billing/proxy.values.yaml" >}}).

For a single central backend org, use the
[central storage overlay]({{< relurl "examples/billing/centralized.values.yaml" >}})
or evaluate the rules in the existing central Prometheus/ruler. Calculations
use Tenant labels, not backend org IDs, so the same rules work in both layouts.
Tenant dashboard variables are display filters, not an authorization boundary;
Tenant access must use an isolated datasource or an enforcing query gateway.

For a Prometheus/ruler outside the Operator, export the native rule groups:

```sh
helm template billing ./charts/capsule-billing \
  --values docs/examples/billing/pricing.values.yaml \
  | yq 'select(.kind == "PrometheusRule") | .spec' > billing.rules.yaml
promtool check rules billing.rules.yaml
```

## Recorded costs and completeness

`capsule:billing:charge_hourly:rate` contains individual charges, and
`capsule:billing:total_hourly:rate` contains complete Tenant totals. The
`capsule:billing:total_cost:sum` and `capsule:billing:namespace_cost:sum` records
store one-minute monetary increments. Sum them over a time range for recorded
cost. Later tariff changes do not reprice existing increments.

The dashboard provides complete recorded totals, coverage, namespace breakdowns,
matched fixed fees and one table for all quota systems with their rule, period,
allocated quantity, attributable budget, unit price and hourly cost. Missing
priced quota allocations or unattributed global allocations prevents an affected total from
appearing as free. Zero prices explicitly disable a charge.

These are sampled estimates. Scrape gaps and reconciliation delays affect
creation/deletion boundaries, and allocations shorter than the sampling interval
can be missed. Recording starts at installation and does not backfill history.
Retain monetary increments at full resolution for the required accounting period;
these metrics are not a durable invoice ledger.

Run `task billing:test` for native Prometheus fixtures covering all five systems,
period conversion, first-match tariffs, mixed namespaces, metadata failures,
unattributed quantities and a ten-minute allocation whose recorded cost survives
its release, configurable measured sources, replica deduplication, CPU resets
and missing/nonfinite usage inputs.
