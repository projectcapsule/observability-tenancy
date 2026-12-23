---
title: "Organization association"
weight: 30
---

Organization routing uses the original annotation key on Namespaces and
PrometheusRules, including in the OTLP proxy and rule distributor:

```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: solar-test
  annotations:
    observe.addons.projectcapsule.dev/org: solar
```

The platform supplies the value through namespace provisioning or admission
policy. It is the storage org ID, not a Grafana numeric ID or a generated
Kubernetes UID. The shared constant is `internal/meta.AnnotationOrg`. The key
retains its original `observe` prefix for backward compatibility; other
application-owned metadata uses `observability.addons.projectcapsule.dev/`.

## Resolve one write org or several rule destinations

| Component | Org source | Label and annotation support | Destinations |
| --- | --- | --- | --- |
| `cortex-proxy` | CEL org/Tenant targets, otherwise configured namespace labels | Annotation first; same-key label fallback | One resolved org per series |
| `loki-proxy` | Namespace named by each stream's configured namespace label | Annotation first; same-key label fallback | One resolved org per namespace |
| `otlp-proxy` | Live Namespace of the verified ServiceAccount | Annotation first; same-key label fallback | One resolved org per request |
| ServiceAccount write authorization | Live Namespace of the verified account | Same resolution as the write proxies | One inherited org; account metadata cannot choose it |
| `cortex-rule-distributor` | Explicit PrometheusRule metadata, otherwise Namespace defaults | Annotation first; same-key label fallback on either resource | Multiple orgs in annotations; one org in labels |
| Direct Alloy/Vector examples | Namespace discovery metadata | Read the matching single-org label mirror | One org per outgoing request |
| `read-proxy` and `grafana-org-sync` | Selected RBAC grants and their named orgs | The namespace org key does not grant query access or membership | Determined by the grants |

The annotation is canonical. A same-key org label remains a single-org fallback
when the annotation is absent. Existing annotation-only namespaces continue to
work. An explicitly empty or invalid annotation never falls back to a label,
namespace name or default org.

This dual support is specific to `observe.addons.projectcapsule.dev/org`.
Namespace selection, ServiceAccount opt-in, RoleBinding selection and `rule-scope`
remain **labels**; placing those selector keys in annotations does not opt a
resource into the controller.


The rule distributor accepts comma-separated lists, trims whitespace, removes
duplicates and validates each destination. Both Namespace defaults and explicit
PrometheusRule annotations can contain `team-a,platform`. Explicit rule targets
must already be registered. Shared scope broadcasts to all registered orgs.
See [rule routing]({{< relref "/docs/alerting/cortex-rule-distributor/usage" >}}).

Ingestion and authenticated writers require exactly **one** resolved org. A
Namespace used only for rule distribution can have several targets, but that
mapping grants no write access. Multi-org annotations are rejected by write
proxies even when a single-org discovery label or fallback is configured.
Conflicting label/annotation values also deny writes.

Annotation IDs retain the existing backend ID limit of 150 characters and cannot
be empty, wildcard or federated IDs. A discovery label must also fit Kubernetes'
63-character label syntax; comma-separated lists cannot be put in labels. Direct
collectors need a matching single-org label. Use an ingestion proxy for
annotation-only mappings or IDs that do not fit a label.

These mappings route data and rules. User query access and Grafana membership
continue to use [authorization grants]({{< relref "/docs/guides/authorization" >}})
with matching storage org IDs. The virtual authorization API group
`observability.projectcapsule.dev` is separate from metadata key prefixes.

## Label and annotation compatibility

These are org-resolution outcomes, not permission grants. ServiceAccount writers
must still satisfy the namespace/account selectors and TokenReview checks.

| Org annotation | Same-key org label | Rule destinations | Ingestion |
| --- | --- | --- | --- |
| Absent | `team-a` | `team-a` | Resolves `team-a` |
| `team-a` | Absent | `team-a` | Resolves `team-a` |
| `team-a` | `team-a` | `team-a` | Resolves `team-a` |
| `team-a,platform` | Absent or a single-org mirror | Both annotated orgs | Rejected; no label/default fallback |
| `team-a` | `team-b` | Annotation selects `team-a` | Rejected because the metadata conflicts |
| Empty or malformed | Any | Rejected; retain last valid remote configuration | Rejected; no label/default fallback |

For a single-org Namespace serving both proxy and direct-collector paths, keep
the annotation and discovery label equal:

```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: team-a-apps
  annotations:
    observe.addons.projectcapsule.dev/org: team-a
  labels:
    observe.addons.projectcapsule.dev/org: team-a
    observability.addons.projectcapsule.dev/enabled: "true"
```

For a rule targeting selected orgs, use the annotation alone for destinations:

```yaml
apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata:
  name: selected-health
  namespace: monitoring
  annotations:
    observe.addons.projectcapsule.dev/org: "team-a,platform"
  labels:
    observability.addons.projectcapsule.dev/rule-scope: targeted
spec:
  groups:
    - name: selected-health
      rules:
        - alert: ExampleSelectedTargetDown
          expr: up{job="example-application"} == 0
          for: 5m
```

The destinations must already be registered and the source namespace selected.
The [complete rule examples]({{< relurl "examples/prometheus-rules.yaml" >}})
include the Namespace registration and shared/workload cases. Multi-org targets
stay in annotations; no duplicate rule object is needed per destination.

## Namespace discovery and fallback

The payload labels listed in `tenant.labels` identify Namespaces, not trusted
org IDs:

```yaml
tenant:
  labels: [namespace, target_namespace]
```

For example, `namespace="solar-test"` resolves the annotation above to `solar`.
Existing metrics/log deployments can choose `tenant.default` for unmatched
telemetry or `tenant.setNamespaceAsDefault` when no org metadata exists.
ServiceAccounts do not inherit the static fallback org. The OTLP proxy requires
an explicit mapping; it provides no default org or namespace-name fallback.

Cortex can also route by arbitrary metric labels using `metricRoutes` CEL
expressions. Direct `organization` targets return backend IDs; `capsuleTenant`
targets resolve watched Tenant org metadata. Matching routes supersede namespace
lookup, and invalid explicit destinations reject the batch. See
[CEL routing]({{< relref "/docs/metrics/cortex-proxy/usage#cel-metric-routing" >}}).

## Provisioning with Capsule

Capsule is optional. Platform provisioning can enforce the annotation through
metadata policy and use the tenant name as the org ID:

```yaml
apiVersion: capsule.clastix.io/v1beta2
kind: Tenant
metadata:
  name: solar
spec:
  owners:
    - kind: User
      name: alice
      clusterRoles: [admin]
  rules:
    - enforce:
        action: allow
        metadata:
          - apiGroups: [v1]
            kinds: [Namespace]
            annotations:
              observe.addons.projectcapsule.dev/org:
                managed: solar
                required: true
                values:
                  - exact: [solar]
```

Crossplane can substitute its tenant identifier into this policy. Where direct
collectors or NetworkPolicy need Namespace labels, also stamp a matching
`observe.addons.projectcapsule.dev/org` label for single-org namespaces.
Do not mirror comma-separated rule targets into labels. The controllers read the
resulting metadata and have no Capsule/Crossplane runtime dependency.

Keep org metadata and cross-org/shared rule targeting under platform control.
Tenant ServiceAccounts may opt into writing, but cannot choose another org by
changing their own labels or request headers.

## Metadata keys and upgrades

| Purpose | Current key |
| --- | --- |
| Org routing annotation; optional single-org label fallback/mirror | `observe.addons.projectcapsule.dev/org` |
| Namespace selection label | `observability.addons.projectcapsule.dev/enabled` |
| Writer ServiceAccount opt-in label | `observability.addons.projectcapsule.dev/write` |
| Authorization RoleBinding selection label | `observability.addons.projectcapsule.dev/access` |
| Rule scope label | `observability.addons.projectcapsule.dev/rule-scope` |
| Namespace annotations adding telemetry labels | `observability.addons.projectcapsule.dev/label-<name>` |

The former `label.observe.addons.projectcapsule.dev/<name>` enrichment annotations
remain readable; the new prefix takes precedence for the same telemetry label.
Org annotations under `observability.addons.projectcapsule.dev/org` or
`observability.addons.projectcapsule.dev/target-orgs` are not routing authorities.
Move their destinations to the original org annotation before deploying these
images; a missing canonical mapping cannot silently choose a fallback.

For other renamed selectors, add the current labels to namespaces, accounts and
RoleBindings before updating matching controller/collector configuration.
Explicit custom selector flags/values remain supported. Keep old selector labels
until old replicas stop; then remove them. Existing same-key org annotations and
multi-org rule lists do not need to be converted into labels or duplicated rules.
