---
aliases: ["/docs/read-proxy/architecture/"]
title: "Architecture"
weight: 20
---

Each read-proxy instance has one fixed upstream and an explicit path/method
allowlist. Use separate instances for metrics and logs.

```mermaid
flowchart LR
  Client[User / Grafana bearer token] --> Verify[OIDC signature and claim checks]
  IdP[Issuer discovery / JWKS] --> Verify
  Bindings[Selected Kubernetes RBAC grants] --> Cache[Shared authorization cache]
  Verify --> Auth[Authorize every requested org]
  Cache --> Auth
  Auth --> Paths[Path and method policy]
  Paths --> Backend[Fixed backend]
```

The cache watches selected Namespaces, Roles, RoleBindings and ClusterRoles.
Every organisation in a federated query must be authorized. Upstream selection
never comes from the user, and the verified user bearer token is stripped unless
forwarding is explicitly enabled. Public paths are empty by default and must
not be used for query or management endpoints.

Optional Mimir alerting management has a separate permission matrix and protects
controller-owned rule groups. It does not turn Cortex's different rule-management
routes into Mimir routes. The rule distributor talks directly to its configured
Cortex or Mimir Ruler; it does not need this user-facing read proxy.

The process does not evaluate queries, provision orgs or dashboards, or terminate
external TLS. Protect direct backend access so callers cannot bypass authorization.
