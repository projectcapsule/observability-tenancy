---
title: "Tenant billing estimates"
weight: 20
---

The `capsule-billing` chart combines Capsule metadata with standard Kubernetes
metrics using Prometheus recording rules. Each tenant reads its own recorded
costs through its organisation's existing Grafana datasource. All example prices
are zero. Configure provider rates before treating the estimates as charges.

## Inputs and isolation

The evaluator needs Capsule's tenant/namespace and quota metrics, kubelet/cAdvisor
`container_cpu_usage_seconds_total` and `container_memory_working_set_bytes`, and
kube-state-metrics running-container inventory. Node-exporter totals are useful
for capacity planning; tenant attribution needs namespace-labelled usage joined
to Capsule's namespace relationships. No application-specific exporter is needed.

In a single Prometheus installation that already collects these inputs, install
only the recording rules. The optional private evaluator collects the few required
families when inputs otherwise live in isolated Mimir/Cortex organisations. Its
raw cross-tenant inputs remain private. Only `tenant:billing_*` recording results
with a nonempty `tenant` label are remotely written. Do not expose the evaluator
as a tenant datasource or enable tenant federation to make its joins work. The
chart sets `rule-scope: disabled` for organisation rule distributors; only the
private evaluator should evaluate these groups.

## Route namespace-less records by Capsule Tenant

Enable `config.tenant.capsuleTenantLabel: tenant` on the **Cortex write proxy**.
Its normal namespace routing stays authoritative. For a series without a namespace
routing label, the proxy resolves the named Capsule Tenant through its watched
metadata. Unknown, deleted, ambiguous or invalid Tenant mappings fail closed;
there is no fallback to the proxy's default org for those records.

Apply the same platform-controlled org annotation used by the tenant's namespaces:

```yaml
apiVersion: capsule.clastix.io/v1beta2
kind: Tenant
metadata:
  name: team-a
  annotations:
    observe.addons.projectcapsule.dev/org: team-a
spec:
  owners:
    - kind: User
      name: alice@example.org
```

This also resolves tenants with no namespaces. Alternatively, explicitly enable
`setCapsuleTenantAsDefault` when Tenant names themselves are the backend org IDs.
The feature is off by default and adds read-only Tenant RBAC only when enabled.
A configured `config.selector` must match both the namespaces and Capsule Tenants
that the proxy is allowed to resolve.
Keep Tenant/org metadata, collectors and routing configuration administrator-owned.
The legacy unauthenticated write endpoint assumes trusted central collectors;
existing ServiceAccount write authentication still limits a writer to its granted
org. Keep a privileged cross-tenant evaluator on a protected ingestion path.

Adapt [billing/proxy.values.yaml]({{< relurl "examples/billing/proxy.values.yaml" >}}).
Then adapt [billing/values.yaml]({{< relurl "examples/billing/values.yaml" >}}):

```sh
helm upgrade --install capsule-billing ./charts/capsule-billing \
  --namespace monitoring --create-namespace \
  --values docs/examples/billing/values.yaml
```

Prometheus Operator CRDs are required. The optional dashboard also needs Grafana
Operator and an `instanceSelector` matching the organisation clients. Change the
source addresses and verify all `billing_source` targets are healthy. The chart
adds its `cluster` label to every configured scrape job; keep it consistent with
any pre-existing data when installing just the rules.

## Pricing keys

| Key | Pricing unit |
| --- | --- |
| `pricing.tenantMonthly` | Currency per existing Tenant per UTC month |
| `pricing.namespaceMonthly` | Currency per namespace per UTC month |
| `pricing.cpuCoreHour` | Currency per used CPU core-hour |
| `pricing.memoryGiBHour` | Currency per GiB-hour of working-set memory |
| `pricing.ingressGiB`, `pricing.egressGiB` | Currency per GiB across an explicit boundary meter |
| `pricing.resources.<resource>.monthly` | Currency per assigned quota unit per UTC month |
| `pricing.resources.<resource>.unitSize` | Native quantity units in one priced unit |
| `pricing.resources.<resource>.unit` | Display name for that unit |

Fixed fees are prorated by the actual number of hours in the current UTC calendar
month. Memory/storage quota metrics are native bytes; use `unitSize: 1073741824`
for GiB. CPU is in cores. Count/custom resources use their declared native unit.
Every resource key is configurable, including extended resources. Unknown keys
remain visible with a zero price and raw units. CPU/memory usage fees and capacity
fees are additive; select the quota keys that match the provider's contract.

## One quota table

The dashboard normalizes all five Capsule quota families into one table:
`TenantResourceQuota` (legacy), `GlobalResourceQuota`, `ResourcePool`,
`CustomQuota` and `GlobalCustomQuota`. Namespaced quota mirrors are not charged
again. Custom-quota price keys use `custom/<quota-name>`.

A global cap is not a separate allocation for each selected namespace. Ownership
is inferred only when all observed namespace members map to one Tenant. Shared
or zero-namespace global quotas need explicit allocation contracts:

```yaml
quotaAssignments:
  - {system: GlobalResourceQuota, quota: shared-compute, tenant: team-a, fraction: 0.6}
  - {system: GlobalResourceQuota, quota: shared-compute, tenant: team-b, fraction: 0.4}
pricing:
  resources:
    requests.cpu: {monthly: 0, unitSize: 1, unit: cores}
    requests.memory: {monthly: 0, unitSize: 1073741824, unit: GiB}
```

Fractions sum to at most one; duplicate contracts and excessive allocations are
rejected. Assigned capacity is charged once. Usage follows exported namespace
measurements or a fully assigned global scope; it is not invented by multiplying
usage by a capacity fraction. Unavailable assignments/usages remain blank. Priced,
unassigned shared rows make the complete total unavailable. Global custom quotas
without namespace-item metrics need an explicit contract even when only one
Tenant uses them.

## Network and time accounting

Pod RX/TX includes internal traffic and must not stand in for internet ingress or
egress. Network charges default to zero. A positive price requires an explicit
`metrics.ingressBytesPerSecond` or `metrics.egressBytesPerSecond` PromQL expression
and a healthy `billing_source="network"` source. Supply a namespace-labelled,
bytes-per-second meter for the billing boundary. It must return zero for observed
idle traffic and remain unavailable when measurement fails. Gateway byte counters
can meter that gateway's traffic; its placement and callers determine whether
that traffic is external. Adapt the boundary and accounting policy explicitly.

Rules run once per minute and record monetary increments at the prices active at
that time. Later tariff changes do not reprice historical samples. The dashboard
sums those increments, shows component detail, complete-cost coverage and current
monthly projections. Missing priced inputs are unavailable, not free. A zero price
is an explicit disabled charge and needs no corresponding meter.

These are scrape-based cost estimates. Collection gaps, short-lived workloads,
rate-window warm-up, retention and failed evaluations affect completeness. Keep
full-resolution monetary records for the required accounting period; do not
average/downsample increments. Recording starts after installation and does not
backfill old bills. An authoritative invoice ledger needs reconciliation of
these measurements, lifecycle events, rounding and adjustments.

For a standard Prometheus outside the Operator, export the same rendered groups:

```sh
helm template capsule-billing ./charts/capsule-billing \
  --values docs/examples/billing/values.yaml |
  yq 'select(.kind == "PrometheusRule") | .spec' > billing.rules.yaml
promtool check rules billing.rules.yaml
```

Run `task billing:test` for native Prometheus rule fixtures covering all quota
families, shared allocations, zero-namespace tenants, optional zero prices,
missing inputs and explicit network meters.
