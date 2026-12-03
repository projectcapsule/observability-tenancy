---
title: "Shared query and Grafana authorization"
weight: 30
---

`read-proxy` and `grafana-org-sync` consume the same selected Kubernetes
RoleBindings. A binding can reference a Role in its own namespace or a ClusterRole.
ClusterRoleBindings do not contribute user grants.

The rules describe a virtual `observability.projectcapsule.dev/organizations`
resource. No Organization CRD is needed for this contract. The components read
the rules themselves; a user's ordinary Kubernetes namespace access does not
automatically grant storage or Grafana access.

## Grant access to an org

As a platform administrator, adapt and apply
[examples/authorization.yaml]({{< relurl "examples/authorization.yaml" >}}):

```sh
kubectl apply -f docs/examples/authorization.yaml
```

The example creates a trusted `monitoring` namespace, an org-scoped Role, and a
selected RoleBinding for group `oidc:team-a-operators`. The Role contains:

```yaml
rules:
  - apiGroups: [observability.projectcapsule.dev]
    resources: [organizations]
    resourceNames: [team-a]
    verbs: [query, grafana-editor]
```

Configure both consumers to select this namespace and these bindings:

```text
--watch-namespace=monitoring
--namespace-selector=observability.addons.projectcapsule.dev/authorization=true
--rolebinding-selector=observability.addons.projectcapsule.dev/access=shared
```

Only bindings matching the binding selector, within both namespace restrictions,
contribute grants. An empty namespace selector selects all namespaces; omitting
`--watch-namespace` allows bindings in all selected namespaces. The binding
selector must remain nonempty.

Keep write access to the trusted namespace's Roles, RoleBindings, and selection
labels under platform administration. A tenant able to edit these grants could
authorize another storage org. The application ServiceAccounts separately need
read access to Namespaces, Roles, RoleBindings and ClusterRoles; the Helm charts
install those reader permissions.

## Permissions

| Verbs for an explicit org | Read proxy | Grafana sync |
| --- | --- | --- |
| `query` | Queries for that org | Viewer fallback |
| `query, grafana-viewer` | Queries and permitted alerting state reads | Viewer |
| `query, grafana-editor` | Queries; enabled alerting management operations | Editor |
| `query, grafana-admin` | Queries; enabled alerting management operations | Organisation Admin |

The read proxy requires `query` even when a Grafana role verb is present.
Grafana sync chooses the highest matching role: Admin, Editor, Viewer. Org Admin
does not grant Grafana server administration.

For the read proxy and Grafana sync, each grant must list finite organisation names in `resourceNames`. Empty lists
and `resourceNames: ["*"]` grant no organisations. Query requests use those same
strings as storage tenant IDs in `X-Scope-OrgID`; Grafana sync resolves the strings
as existing Grafana organisation names. Use names such as `team-a`, not Grafana's
numeric IDs, for this shared contract.

## Match the OIDC identity

Defaults are username claim `sub`, groups claim `groups`, and prefix `oidc:` for
both usernames and groups. For a token with:

```json
{"sub":"alice-id","groups":["team-a-operators"]}
```

use subject `User/oidc:alice-id` or `Group/oidc:team-a-operators`. Subject spelling
and case must match. The read proxy verifies the token's signature, issuer,
audience and time validity; it does not trust caller-supplied user/group headers.

To use unprefixed email addresses and group names instead, set these flags on
both consumers and update subjects accordingly:

```text
--oidc-username-claim=email
--oidc-username-prefix=
--oidc-groups-prefix=
```

Grafana needs the matching claims in its OAuth identity data, and the proxy needs
them in the access token Grafana forwards. A Kubernetes ServiceAccount binding
can contribute a query grant only when the verified token username maps exactly
to `system:serviceaccount:NAMESPACE:NAME`; ordinary Kubernetes tokens are not
automatically accepted by an unrelated OIDC verifier. Grafana sync ignores
ServiceAccount subjects.

## Changes and revocation

Edit or remove the selected binding, its subjects, or its org resource names.
The read proxy updates its grants when the watches observe the change. Grafana
sync regenerates provider mappings; Grafana applies organisation membership and
roles on the next OAuth login. Existing UI sessions can retain old memberships
until then, while the proxy uses its current observed query grants.

## ServiceAccount write authentication

The ingestion proxies can authenticate tenant-created ServiceAccounts using
TokenReview. They reuse their namespace selector, require a configurable account
label selector, and inherit the org from the account's namespace mapping. No
per-account organization RoleBinding is needed for writes.

See [ServiceAccount write authentication]({{< relref "/docs/guides/service-account-auth" >}}) for
selectors, tenant-created accounts, projected tokens and scope revocation. This
write mechanism grants no query or Grafana access.

See [read-proxy]({{< relref "/docs/guides/read-proxy/usage" >}}) for requests and
[Grafana sync]({{< relref "/docs/grafana/grafana-org-sync/usage" >}}) for provider configuration and diagnostics.
