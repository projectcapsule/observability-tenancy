---
aliases: ["/docs/cortex-rule-distributor/architecture/"]
title: "Architecture"
weight: 20
---

The distributor watches PrometheusRules and Namespace metadata, builds a rule
plan for each registered organisation, and reconciles tenant-scoped YAML through
the configured Ruler API.

```mermaid
flowchart LR
  Resources[PrometheusRules and Namespaces] --> Informers[Two shared informers]
  Informers --> Plan[Routing and validation]
  Plan --> Queue[Bounded per-org queue]
  Lease[Shared Kubernetes Lease] --> Leader[One elected writer]
  Queue --> Leader
  Leader --> Ruler[Cortex / Mimir rule API]
  Ruler --> Evaluate[Backend evaluates against its own tenant data]
```

The shared informer count does not grow with the number of tenants. The queue
limits parallel reconciliations and serializes each org's writes. Only the Lease
holder starts reconciliation; standby replicas remain ready for failover.

Cortex uses `/api/v1/rules`; Mimir uses `/prometheus/config/v1/rules`.
`--ruler-api-path` selects the path; both use `X-Scope-OrgID` and YAML rule groups.
The controller does not evaluate rules or rewrite PromQL. Shared rules become
independent copies evaluated against each destination's data, without federation.

A rule's flat Ruler namespace is its PrometheusRule object name. Ownership labels
`mimir_org` and `rule_scope` are deliberately retained across backend/name changes
so upgrades recognize their existing groups. Unowned collisions are rejected,
user-created groups are preserved, and failed writes do not trigger stale-group
deletion. Routing metadata is trusted admitted configuration, not an authorization
boundary; enforce allowed destinations before enabling the controller.
