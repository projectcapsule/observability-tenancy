---
aliases: ["/docs/grafana-org-sync/architecture/"]
title: "Architecture"
weight: 20
---

Org-sync watches trusted Kubernetes grants, resolves existing Grafana org names
to their numeric IDs, and reconciles the complete Generic OAuth provider through
the Grafana SSO Settings API.

```mermaid
flowchart LR
  Grants[Namespaces / Roles / RoleBindings / ClusterRoles] --> Cache[Shared grant cache]
  Provider[Provider config and admin credentials] --> Sync[Org-sync leader]
  Cache --> Sync
  Lease[Kubernetes Lease] --> Sync
  Sync --> API[Grafana Generic OAuth settings API]
```

All replicas sharing a Grafana database/provider use the same Lease. Only the
leader writes. The chart supports an existing Grafana Pod sidecar by default;
a standalone Deployment is opt-in and must use a reachable Grafana URL.

The controller owns the full OAuth provider configuration, including generated
org mappings and the role restrictions. Configure actual secrets in the
provider file; masked GET responses cannot serve as desired state. Existing
Grafana orgs are looked up, not created. Datasources, dashboards and storage
configuration remain managed by your Grafana/deployment tooling.

The API credential must identify a Grafana server administrator. An
organisation-scoped service-account token cannot replace it. Share the identity
claim/prefix contract with the read proxy so login and query permissions agree.
