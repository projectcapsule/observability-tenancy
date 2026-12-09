---
title: "Rules, evaluation and notifications"
weight: 10
---

This guide connects Git-managed PrometheusRules to tenant Rulers and notification
delivery. Rule distribution works with Cortex and Mimir. The optional read-proxy
management extension and the Grafana API examples below use **Mimir** paths;
changing the distributor's API path does not add Cortex management APIs to the
read proxy.

## Architecture and ownership

```mermaid
flowchart LR
  Git[PrometheusRule resources] --> Distributor[cortex-rule-distributor]
  Directory[Registered org destinations] --> Distributor
  Distributor --> Ruler[Cortex or Mimir Ruler]
  Data[Tenant metrics] --> Ruler
  Ruler --> AM[Org Alertmanager]
  AM --> Receiver[Notification receiver]
  Grafana[Grafana data source-managed UI] --> Read[read-proxy, Mimir management]
  Read --> Ruler
  Read --> AM
```

The distributor copies definitions. The Ruler evaluates them against each
destination org's metrics. Alertmanager groups and routes firing alerts to
receivers. Grafana displays these resources through datasources; it does not need
to evaluate the Git-managed rules itself.

Provide the Prometheus Operator `PrometheusRule` CRD, a working metrics pipeline,
a reachable Ruler with its configuration API and writable rule storage enabled,
and the backend's tenant-aware Alertmanager delivery configuration. Provision
notification receiver credentials and permitted receiver egress separately.
Neither the distributor nor its chart installs these backend prerequisites.

## 1. Register rule destinations

`docs/examples/prometheus-rules.yaml` contains workload, shared and targeted
examples. Its namespace metadata uses an org annotation:

```yaml
metadata:
  name: team-a-apps
  labels:
    observability.addons.projectcapsule.dev/rules: enabled
  annotations:
    observe.addons.projectcapsule.dev/org: team-a
```

The `org` annotation supplies the ingestion org and registers/defaults the rule
destination. Use exactly one org on namespaces that send telemetry; explicit
PrometheusRule targets can list several orgs. Same-key single-org labels remain
supported when annotations are absent. Selector and `rule-scope` metadata stay
labels. Routing metadata grants no query or editing access. Register an org with
no application namespace through `watch.standaloneOrgs`, for example
`infrastructure`. Protect destination metadata through platform admission.

## 2. Install the distributor

Choose the matching values file and set the actual Ruler address:

| Backend | Values file | Ruler configuration API |
| --- | --- | --- |
| Cortex | `docs/examples/cortex-rule-distributor.values.yaml` | `/api/v1/rules` (default) |
| Mimir | `docs/examples/mimir-rule-distributor.values.yaml` | `/prometheus/config/v1/rules` |

For Mimir:

```sh
helm upgrade --install cortex-rule-distributor ./charts/cortex-rule-distributor \
  --namespace monitoring --create-namespace \
  --values docs/examples/mimir-rule-distributor.values.yaml \
  --set-string image.tag="${IMAGE_TAG:?set the built distributor image tag}"
kubectl -n monitoring rollout status deployment/cortex-rule-distributor
```

The source selector in these examples is
`observability.addons.projectcapsule.dev/rules=enabled`. Opt administrator-owned shared-rule source
namespaces into that selector as well. Keep tenant admission from granting
cross-org or shared destinations. If migrating an existing writer, preserve the
shared Lease while old/new processes overlap; follow the
[upgrade instructions]({{< relref "/docs/alerting/cortex-rule-distributor/installation#upgrade-from-mimir-rule-sync" >}}).

Apply the namespace registration and source opt-in before creating rules:

```sh
kubectl label namespace team-a-apps observability.addons.projectcapsule.dev/rules=enabled --overwrite
kubectl annotate namespace team-a-apps \
  observe.addons.projectcapsule.dev/org=team-a --overwrite
kubectl label namespace monitoring observability.addons.projectcapsule.dev/rules=enabled --overwrite
```

## 3. Choose the scope of each definition

| Scope label `observability.addons.projectcapsule.dev/rule-scope` | Distribution |
| --- | --- |
| `workload` or absent | Namespace defaults, unless the rule has explicit targets |
| `shared` | Every registered org when no explicit per-rule targets exist |
| `targeted` | Explicit per-rule comma-separated org annotation |
| `disabled` | Withdraw owned copies |

Shared rules should be useful when evaluated against a tenant's own data, such
as workload health or certificate expiry. Scope application-specific rules to
orgs that run those applications. Send backend/platform alerts only to
`infrastructure` with explicit targets; do not copy Kafka, compactor or kubelet
health rules into every tenant org.

The remote rule namespace is exactly the **PrometheusRule object name**, with no
hash, generated prefix or Kubernetes namespace prefix. Source object names must
be unique among sources targeting overlapping orgs. The
[routing reference]({{< relref "/docs/alerting/cortex-rule-distributor/usage" >}})
covers collisions, ownership, invalid targets and removal.

## 4. Configure interactive management

Install the Mimir read proxy using
`docs/examples/mimir-read-proxy.values.yaml`, which enables
`--enable-alerting-management=true`. Configure your real IdP, backend and trusted
[authorization grants]({{< relref "/docs/guides/authorization" >}}).
Each operation needs a single `X-Scope-OrgID` and the caller's verified bearer
token:

| Access | Permissions |
| --- | --- |
| Inspect rules/evaluation and ordinary alert state | `query` |
| Create/edit/delete custom rules or silences | `query` plus `grafana-editor` or `grafana-admin` |
| Read/write notification configuration | `query` plus `grafana-editor` or `grafana-admin` |

The proxy protects controller-owned rule namespaces from UI writes. Edit their
PrometheusRule sources in Git. Create UI-authored rules in a separate namespace
such as `applications`. Do not expose backend admin APIs through an ordinary
query allowlist.

In Grafana, use **Data source-managed** rules with the Metrics datasource. For
contacts, policies, templates and silences, select the org's external Alertmanager
datasource. See the [Grafana guide]({{< relref "/docs/grafana/guide" >}}).

## 5. Configure notifications for an org

The distributor does not create a receiver. For Mimir, edit a private copy of
[alerting/alertmanager.yaml]({{< relurl "examples/alerting/alertmanager.yaml" >}}),
replace its placeholder webhook URL and add any required credentials. Keep real
credentials outside Git. The wrapper contains the complete configuration for
that org, so include existing receivers/routes you intend to retain.

{{< example file="alerting/alertmanager.yaml" lang="yaml" >}}

Forward the read proxy, then upload the edited file from another terminal with
an Editor/Admin identity for `team-a`:

```sh
kubectl -n monitoring port-forward service/mimir-read-proxy 18080:8080
```

```sh
curl --fail-with-body --request POST http://127.0.0.1:18080/api/v1/alerts \
  --header "Authorization: Bearer ${ACCESS_TOKEN:?set your OIDC access token}" \
  --header 'X-Scope-OrgID: team-a' \
  --header 'Content-Type: application/yaml' \
  --data-binary @/private/path/team-a-alertmanager.yaml
```

Receiver URLs still need DNS, network access and receiver authorization from the
backend's Alertmanager. The proxy rejects server-side file references and
unsafe template paths. Repeat receiver configuration explicitly for other orgs;
sharing a rule does not share its receiver or deliver its notification.

## 6. Verify distribution, evaluation and delivery separately

1. Check the distributor leader's reconciliation counters and remote rule index.
   Readiness alone does not prove a successful backend write.
2. Inspect the Ruler's evaluation state and recent metrics. An empty query result
   can prevent an alert from firing even when its definition was copied.
3. Confirm the alert reaches that org's Alertmanager, then the intended receiver.
   Check notification failures and receiver/egress logs if it does not arrive.

For a controlled receiver test, apply
[alerting/smoke-rule.yaml]({{< relurl "examples/alerting/smoke-rule.yaml" >}}).
It deliberately fires after one minute without depending on a scrape target:

```sh
kubectl apply -f docs/examples/alerting/smoke-rule.yaml
```

Inspect `/prometheus/api/v1/rules` and `/prometheus/api/v1/alerts` through the
Mimir read proxy with the same identity/org headers, or view the Metrics
datasource in Grafana. Confirm the `ObservabilityDeliveryCheck` notification,
then remove its source so the distributor withdraws the test rule:

```sh
kubectl -n team-a-apps delete prometheusrule observability-delivery-check
```

## Operate the monitoring stack's own alerts

The infrastructure org should receive collection/delivery failures, missing or
failing targets, stale ingestion, Ruler evaluation errors, compaction/bucket-index
freshness problems, query failures, Alertmanager notification failures and
storage-capacity alerts. Include Kafka when Mimir uses ingest storage, object
storage, persistent volumes, Loki components, Grafana and every deployed tenancy
controller/proxy. Match these rules to your actual jobs and component metrics.

Keep an independent external availability/notification check so a complete
monitoring-stack outage remains detectable. The
[monitoring reference]({{< relref "/docs/guides/monitoring" >}}) lists the tenancy
components' health and delivery counters.
