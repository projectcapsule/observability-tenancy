---
aliases: ["/docs/cortex-rule-distributor/usage/"]
title: "Usage"
weight: 30
---

`cortex-rule-distributor` watches PrometheusRules and namespace metadata, then copies rule
groups into selected Cortex or Mimir organisations. It is deployed as one shared controller
with leader election; it does not need a process or watcher per tenant. The backend Ruler
evaluates the rules. The distributor does not evaluate rules, rewrite PromQL,
create Grafana orgs, or configure notification receivers.

## Deploy

Prerequisites are the `monitoring.coreos.com/v1` PrometheusRule CRD, a Cortex or Mimir Ruler
with its configuration API enabled, and administrator-controlled routing
metadata. Enforce tenant destinations with Capsule, Kyverno or another admission
system before enabling this controller. The controller trusts admitted metadata;
its namespace selector is not a tenant-authorization mechanism.

Install the dedicated `charts/cortex-rule-distributor` chart. The
[installation chapter]({{< relref "/docs/alerting/cortex-rule-distributor/installation" >}}) covers Cortex, Mimir, local images and
migration from the old binary. A raw Kubernetes manifest remains available in
[examples/cortex-rule-distributor.yaml]({{< relurl "examples/cortex-rule-distributor.yaml" >}}).

The command uses in-cluster credentials. A host `KUBECONFIG` is not a substitute
for running this controller in a Pod. You can still build it and inspect flags
locally with `go build -o bin/cortex-rule-distributor ./cmd/cortex-rule-distributor` and
`./bin/cortex-rule-distributor --help`.

| Flag | Default / purpose |
| --- | --- |
| `--ruler-url` | Required fixed Cortex or Mimir backend root URL, excluding the API path |
| `--ruler-api-path` | `/api/v1/rules` for Cortex; set `/prometheus/config/v1/rules` for Mimir |
| `--lease-namespace` | Required namespace containing the pre-created Lease |
| `--lease-name` | `cortex-rule-distributor` |
| `--namespace-selector` | Empty selects every source namespace |
| `--standalone-orgs` | Empty; comma-separated additional registered storage org IDs |
| `--workers` | 4 concurrent org reconciliations; allowed range 1–32 |
| `--listen-address` | `:8081` for health and metrics |

Both APIs use tenant-scoped YAML rule groups and `X-Scope-OrgID`. Backend-specific
rule fields still depend on the installed Cortex or Mimir version.

The ruler URL is an internal trusted write path, separate from the user read
proxy. This client sends the exact org header but has no configurable bearer or
Basic-auth credentials. Restrict access to the Ruler accordingly. Use one Lease
for all replicas of this distributor; the leader alone starts the caches and
workers. Lease namespace/name changes create a different election group and
must not leave two writers owning the same rule namespaces.

## Register destinations and route a workload rule

Org destinations support annotations and same-key single-org labels on both
Namespaces and PrometheusRules. An annotation takes precedence over that
resource's label. The source namespace selector and rule-scope selector still
read labels. See the [shared compatibility table]({{< relref "/docs/guides/namespace-association#label-and-annotation-compatibility" >}}).

The metadata keys are constants and cannot be renamed with flags:

| Resource | Key | Value |
| --- | --- | --- |
| Namespace annotation | `observe.addons.projectcapsule.dev/org` | Comma-separated default destinations; registers those IDs |
| PrometheusRule annotation | `observe.addons.projectcapsule.dev/org` | Explicit comma-separated registered destinations |
| Namespace or PrometheusRule label | `observe.addons.projectcapsule.dev/org` | One fallback destination, only when that resource's annotation is absent |
| PrometheusRule label | `observability.addons.projectcapsule.dev/rule-scope` | `workload`, `shared`, `targeted` or `disabled` |

For example, the namespace part of
[examples/prometheus-rules.yaml]({{< relurl "examples/prometheus-rules.yaml" >}}) registers `team-a`:

```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: team-a-apps
  labels:
    observability.addons.projectcapsule.dev/rules: enabled
  annotations:
    observe.addons.projectcapsule.dev/org: team-a
```

The same org annotation routes ingested data and registers default rule
destinations. Namespace defaults and explicit rule annotations may contain several
orgs. Namespaces that ingest telemetry or authorize writers must resolve to one
org; write proxies reject multi-org mappings. Without explicit rule targets,
empty/`workload` scope uses the Namespace defaults. This routing metadata does not
grant user query access.

The example Deployment also registers the namespace-less org `platform` with
`--standalone-orgs=platform`. Registration is a controller directory entry, not
Grafana organisation provisioning.

## Share a rule with all orgs

In an administrator-owned source namespace selected by the controller:

```yaml
metadata:
  namespace: monitoring
  labels:
    observability.addons.projectcapsule.dev/rule-scope: shared
```

Omit both the rule's explicit org annotation and its same-key fallback label. Each registered org,
including standalone entries, gets its own copy evaluated against its own data.
New registered orgs receive the shared definitions automatically. A namespace
default is not an explicit per-rule override and does not suppress sharing.

## Target selected orgs

On an administrator-owned PrometheusRule, use:

```yaml
metadata:
  namespace: monitoring
  labels:
    observability.addons.projectcapsule.dev/rule-scope: targeted
  annotations:
    observe.addons.projectcapsule.dev/org: team-a,platform
```

Keep the destination list in annotations: commas are not valid in Kubernetes
label values. One PrometheusRule can target several registered orgs. A same-key
single-org label is supported only as a compatibility fallback when the annotation
is absent.

The [complete examples]({{< relurl "examples/prometheus-rules.yaml" >}}) contain workload, shared
and targeted rules. Do not let ordinary tenants set destinations outside their
own org; platform admission policy must pin or reject such metadata.

Routing precedence is:

1. `disabled` skips the rule.
2. Resolve explicit per-rule org metadata: use the annotation when present,
   otherwise the same-key label. Explicit destinations win over shared scope and
   namespace defaults. `targeted` requires explicit destinations.
3. Without explicit rule destinations, `shared` broadcasts to the directory.
4. Empty/`workload` scope uses the Namespace annotation, or its same-key label
   fallback. No destination means no copy.

A present empty/malformed annotation is rejected rather than trying the label.
For rule distribution, a valid annotation is authoritative even when a label is
present; multi-org annotations remain valid. Ingestion applies the stricter
single-org and conflict checks described in the shared compatibility table.

Destination discovery uses all namespaces, including those outside the source
selector. The controller uses two cluster-wide shared caches, for Namespaces and
PrometheusRules. The selector filters rule sources without reducing its
Kubernetes read permissions or destination directory.

## Ownership, updates and removal

The controller adds `mimir_org` and `rule_scope` labels to each rule; it preserves
alert names, group names and expressions. The Mimir rule namespace is the exact
PrometheusRule object name:

```text
<PrometheusRule name>
kube-prometheus-stack-kubernetes-apps
```

Names are flat: no Kubernetes namespace prefix, slash, generated prefix, hash or
truncation. The source Kubernetes namespace remains in the PrometheusRule's
metadata. Find a source across namespaces with:

```sh
kubectl get prometheusrules --all-namespaces \
  --field-selector metadata.name=kube-prometheus-stack-kubernetes-apps
```

Object names must be unique among the sources targeting the same org. If two
namespaces contain same-named PrometheusRules targeting an overlapping org, the
controller rejects that org's plan, reports both source paths, and retains its
last valid configuration. Other orgs continue reconciling. Give the sources
distinct object names to resolve the collision; no suffix or hash is added.
Routing scope remains in `rule_scope`, so changing scope does not rename a source.

Ownership uses the existing `mimir_org` and `rule_scope` labels on every rule in
the group. No extra rule labels are added for naming. A flat namespace containing
user-authored groups is not adopted, even when its group names differ; the
controller stops before any writes to that org.

Previous `<Kubernetes namespace>/<PrometheusRule name>` destinations are
recognized by ownership labels. Reserved hashed `git-workload-*` and
`git-shared-*` namespaces are also retained for migration. Reconciliation loads
all desired flat groups before removing old owned copies; a failed load keeps
the old copies for retry. Brief overlap is possible during migration.
User groups and other synchronizers' namespaces are preserved.

Use an updated read proxy before migrating to flat names. It checks the selected
org's current rule index before UI writes and protects controller-owned
namespaces. UI payloads cannot set the controller ownership-label combination.

Edit the source PrometheusRule to update a Git-managed definition. Deleting it,
retargeting it, setting `disabled`, or deselecting its source namespace withdraws
its old copies from active registered orgs. UI-authored namespaces and
Alertmanager configuration are preserved. An org removed from the directory
retains backend configuration for explicit administrator lifecycle handling.

Malformed routing retains last-applied configuration and may block updates for
all registered orgs until corrected. IDs must be explicit single orgs: wildcards,
federation separators, empty list elements, and unknown targets are rejected.
Do not include `source_tenants` in rule groups. Source events enqueue changed
orgs; a five-minute reconciliation also checks for backend drift.

In Grafana, use the Metrics datasource to view Git rules. Author custom
data source-managed rules in a separate namespace such as `applications`.
[Read-proxy alerting]({{< relref "/docs/guides/read-proxy/usage#manage-mimir-rules-and-notifications" >}}) protects
Git-owned namespaces and authorizes UI management. Configure receivers and
notification policies through the org's Alertmanager; no delivery destination
is installed by the distributor.

## Health and troubleshooting

```sh
kubectl -n monitoring logs deployment/cortex-rule-distributor
kubectl -n monitoring get lease cortex-rule-distributor
kubectl -n monitoring port-forward deployment/cortex-rule-distributor 18081:8081
curl --fail http://127.0.0.1:18081/readyz
curl --fail http://127.0.0.1:18081/metrics
```

`/healthz` is process liveness. The leader's `/readyz` checks cache startup, not
successful delivery to Mimir; healthy standbys are Ready too. Check the leader's
logs and metrics, and the destination's actual Ruler API:

| Metric / symptom | Meaning / action |
| --- | --- |
| `cortex_rule_distributor_tenants` | Registered destinations; check Namespace org annotations/label fallbacks and standalone flags |
| `cortex_rule_distributor_invalid_tenants` | Last-good config retained; fix routing/group metadata |
| `cortex_rule_distributor_reconciliations_total{result="success"}` | Successful org reconciliations |
| Reconciliations with `result="error"` | Inspect fixed ruler URL, API enablement, network and backend storage |
| No leader | Verify the named Lease exists and the ServiceAccount has get/update access |
| No copy for a valid rule | Check source namespace labels, explicit target precedence and destination registration |
| Duplicate evaluations | Give each writer distinct owned namespaces; exclude shared/targeted definitions from legacy writers |

See the [command](https://github.com/peak-scale/observability-tenancy/blob/main/cmd/cortex-rule-distributor/main.go),
[routing planner](https://github.com/peak-scale/observability-tenancy/blob/main/internal/ruledistributor/planner.go) and
[backend client](https://github.com/peak-scale/observability-tenancy/blob/main/internal/ruledistributor/client.go) for the implementation.
