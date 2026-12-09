---
aliases: ["/docs/grafana-org-sync/usage/"]
title: "Usage"
weight: 30
---

`grafana-org-sync` converts [selected Kubernetes grants]({{< relref "/docs/guides/authorization" >}}) into
Generic OAuth organisation mappings in Grafana. It resolves existing org names
to Grafana numeric IDs and writes the complete provider body through
`GET/PUT /api/v1/sso-settings/generic_oauth`.

Use it when Kubernetes RBAC is the source of truth for users' Grafana org access.
Provision the organisations, datasources and dashboards separately. The sync
process owns the OAuth provider configuration, not those resources.

## Prerequisites

- Grafana with the Generic OAuth SSO Settings API available and Basic auth
  enabled for a Grafana server-administrator identity. An organisation-scoped
  service-account token cannot replace these server-admin credentials.
- Existing Grafana organisations named exactly like the grant `resourceNames`.
- An OAuth client registered with Grafana's `/login/generic_oauth` callback.
  Align identity claims with the [authorization contract]({{< relref "/docs/guides/authorization" >}}).
  Access tokens passed to read proxies must contain the proxies' audience.
- Kubernetes reader access to Namespaces, Roles, RoleBindings and ClusterRoles,
  plus leader-election permissions in the chosen lease namespace.

## Provide the two configuration files

Create a private `credentials.json` outside Git, containing real server-admin
credentials:

```json
{"username":"grafana-sync","password":"REPLACE_WITH_SERVER_ADMIN_PASSWORD"}
```

Create a private `provider.yaml` containing the authoritative Generic OAuth API
body. This example uses Keycloak-style endpoint paths; adapt them for your IdP:

```yaml
settings:
  enabled: true
  name: Example SSO
  clientId: grafana
  clientSecret: REPLACE_WITH_OAUTH_CLIENT_SECRET
  authUrl: https://idp.example/realms/example/protocol/openid-connect/auth
  tokenUrl: https://idp.example/realms/example/protocol/openid-connect/token
  apiUrl: https://idp.example/realms/example/protocol/openid-connect/userinfo
  scopes: openid profile email groups
  allowSignUp: true
  usePkce: true
  useRefreshToken: true
  loginAttributePath: email
  emailAttributePath: email
  groupsAttributePath: groups
```

Supply real values before creating the Secrets. These files are not templates:
the application does not expand environment-variable placeholders. JSON is also
accepted for the provider body. Do not copy masked `****` secrets from a Grafana
GET response. The provider file is limited to 4 MiB; the credentials file to 1 MiB.

After preparing the trusted namespace from [authorization]({{< relref "/docs/guides/authorization" >}}):

```sh
kubectl -n monitoring create secret generic grafana-org-sync-credentials \
  --from-file=credentials.json=/private/path/credentials.json
kubectl -n monitoring create secret generic grafana-org-sync-provider \
  --from-file=provider.yaml=/private/path/provider.yaml
```

The sync process generates `orgMapping`, `orgAttributePath`, `skipOrgRoleSync`,
`roleAttributeStrict`, `roleAttributePath`, and `allowAssignGrafanaAdmin`. Omit
those fields from your provider file, including snake_case variants; startup or
reconciliation rejects user-supplied values for them. All other provider settings
must be present in the authoritative file when needed. Do not run another writer
for this provider or expect manual UI changes to persist.

## Install as a Grafana sidecar

Adapt [examples/grafana-org-sync.values.yaml]({{< relurl "examples/grafana-org-sync.values.yaml" >}})
and select a built image. The default chart mode installs supporting RBAC and
prints the container/volume configuration in its Helm NOTES; it does not create
a Deployment:

```sh
helm upgrade --install grafana-org-sync ./charts/grafana-org-sync \
  --namespace monitoring \
  -f docs/examples/grafana-org-sync.values.yaml \
  --set-string image.tag="${GRAFANA_ORG_SYNC_IMAGE_TAG:?set the built image tag}"
```

Merge the emitted container and volumes into the existing Grafana Pod template
through its Helm chart or other owner. The example names the existing Grafana
ServiceAccount `grafana`, so the Grafana Pod must use that account with API-token
mounting enabled. Do not replace the Grafana container with the sidecar.

The container's core arguments and mounts are:

```yaml
args:
  - --grafana-url=http://127.0.0.1:3000
  - --grafana-credentials-file=/etc/grafana-org-sync/credentials/credentials.json
  - --provider-config-file=/etc/grafana-org-sync/provider/provider.yaml
  - --watch-namespace=monitoring
  - --namespace-selector=observability.addons.projectcapsule.dev/authorization=true
  - --leader-election-namespace=monitoring
  - --leader-election-id=grafana-org-sync
volumeMounts:
  - name: grafana-org-sync-credentials
    mountPath: /etc/grafana-org-sync/credentials
    readOnly: true
  - name: grafana-org-sync-provider
    mountPath: /etc/grafana-org-sync/provider
    readOnly: true
```

Use Secret volumes named above with their corresponding Secrets. Mount whole
directories, without `subPath`, so rotation reaches the running process. Align
the username/group flags with the read proxy; the example uses default `sub`,
`groups`, and `oidc:` prefixes.

For a standalone controller, set `deployment.enabled: true`,
`serviceAccount.create: true`, choose its own ServiceAccount name, and set
`grafana.url` to a reachable HTTPS URL. Loopback only reaches Grafana when the
process shares Grafana's Pod/network namespace. Non-loopback HTTP requires the
explicit `grafana.allowInsecure`/`--grafana-allow-insecure` opt-in.

## Run and configure the binary

```sh
go build -o bin/grafana-org-sync ./cmd/grafana-org-sync
./bin/grafana-org-sync \
  --grafana-url=https://grafana.example \
  --grafana-credentials-file=/private/path/credentials.json \
  --provider-config-file=/private/path/provider.yaml \
  --watch-namespace=monitoring \
  --namespace-selector=observability.addons.projectcapsule.dev/authorization=true \
  --leader-election-namespace=monitoring \
  --leader-election-id=grafana-org-sync
```

Outside the cluster, the binary uses your kubeconfig and its Kubernetes RBAC.
Use the same lease namespace/ID for all writers sharing a Grafana database and
provider. Leader election defaults to enabled and requires a namespace. Disable
it only when you intentionally operate a single writer.

| Flag | Default / purpose |
| --- | --- |
| `--grafana-url` | `http://127.0.0.1:3000` |
| `--grafana-credentials-file`, `--provider-config-file` | Required file paths; reread for rotation |
| Binding, namespace and identity flags | Same contract as [read-proxy]({{< relref "/docs/guides/authorization" >}}) |
| `--sync-interval` | 30s; reload, retry and drift-check interval |
| `--provider-refresh-interval` | 5m; reassert complete settings, including masked secrets |
| `--organization-cache-ttl` | 1m; re-resolve renamed/deleted orgs |
| `--max-cached-organizations` | 10,000 |
| `--request-timeout` | 10s per Grafana request |
| `--leader-election-id` | `grafana-org-sync.observability.projectcapsule.dev` for the binary; the chart values example sets an explicit shared ID |

See [all application flags](https://github.com/peak-scale/observability-tenancy/blob/main/internal/grafanaorgsync/config.go) and
[chart values](https://github.com/peak-scale/observability-tenancy/blob/main/charts/grafana-org-sync/values.yaml), or run the binary with
`--help`.

## What users see

An owner/Admin, operator/Editor, or reader/Viewer grant produces an org mapping
for that user/group. Multiple grants use the highest role. Grafana applies the
mappings at OAuth login; sign out and sign in again after access changes.
ServiceAccount subjects are excluded from interactive membership.

Missing orgs are omitted and retried after cache expiry; they are never created
by this controller. A successful sync can therefore still have unresolved orgs.
Read-proxy authorization uses its current observed grants independently of
Grafana's login-time UI membership.

## Health and troubleshooting

Health endpoints are `/healthz` and `/readyz` on `:10081`. The active writer's
readiness requires cache synchronization and a successful Grafana sync; a
healthy standby requires its policy caches to synchronize. Metrics are on
`:8082/metrics`, including
`grafana_org_sync_reconciliations_total{result="updated|unchanged|unresolved|error"}`
(each result is a separate label value).

| Symptom | Check |
| --- | --- |
| Grafana API 401/403 | Basic auth, server-admin identity, mounted credentials and API permissions |
| Provider API 404 | Grafana's SSO Settings API availability and configured base URL |
| Org missing from the UI | Existing org name, `unresolved` counter, selected grants, identity prefixes, then a fresh OAuth login |
| Settings revert after a manual edit | Update the authoritative provider Secret; sync intentionally corrects drift |
| Secret rotation not observed | Whole-volume mounts without `subPath`, Secret keys and the sync interval |
| First OAuth login says user already exists | An old auth-proxy account may need a verified identity migration; avoid enabling global insecure email matching as a workaround |
