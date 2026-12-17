# grafana-org-sync

Reconcile Grafana OAuth organization mappings from selected Kubernetes RBAC grants

`cmd/grafana-org-sync` runs alongside Grafana and reconciles the complete Generic
OAuth provider configuration through the Grafana SSO Settings API. It combines an
authoritative provider file with mappings generated from Kubernetes RBAC.

## Authorization model

The sidecar uses the same RoleBinding label selector, namespace label selector,
optional fixed namespace restriction, subject validation, and Role/ClusterRole
references as the read proxy. ClusterRoleBindings do not contribute grants.

Use `resourceNames` for **existing Grafana organization names** and verbs for roles:

| Verb | Grafana organization role |
| --- | --- |
| `query` | Viewer, for compatibility with existing read grants |
| `grafana-viewer` | Viewer |
| `grafana-editor` | Editor |
| `grafana-admin` | Admin within the named organization |

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: observability-editor
  namespace: tenant-a
rules:
  - apiGroups: [observability.projectcapsule.dev]
    resources: [organizations]
    resourceNames: [tenant-a]
    verbs: [query, grafana-editor]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: observability-editors
  namespace: tenant-a
  labels:
    observability.addons.projectcapsule.dev/access: shared
subjects:
  - kind: Group
    apiGroup: rbac.authorization.k8s.io
    name: oidc:team-a
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: observability-editor
```

The namespace must match the configured namespace selector. Grants compose across
selected bindings, with the highest organization role winning. Wildcard API groups,
resources, and verbs follow RBAC matching semantics; wildcard verbs include Admin.
Every grant still needs explicit finite `resourceNames`: omitted names and the
literal name `*` grant nothing. `grafana-admin` never grants Grafana server-admin
privileges. The read proxy continues to require its `query` verb independently;
Editor/Admin UI permission alone does not authorize backend queries.

Only OIDC User and Group subjects are synchronized; ServiceAccount subjects are
excluded from interactive Grafana memberships. Username/group claims and prefixes
must match the read proxy. The generated `orgAttributePath` emits distinct user and
group keys, avoiding collisions between a username and group with the same text.
Ensure the configured claims are present in Grafana's OIDC ID token and agree with
the JWT forwarded to the read proxy. The default claims are `sub` and `groups`, and
both RBAC subject prefixes default to `oidc:`.

Selected bindings, their referenced roles, namespace selection labels, and the
provider file are trusted authorization policy. Restrict their writers accordingly.

## Organization ownership and resolution

There is no organization registry ConfigMap or new CRD. An external tool, including
Crossplane, can own organization lifecycle. The sidecar only resolves exact names
through `GET /api/orgs/name/:name`; it does not create, rename, or delete organizations.
Numeric-looking resource names are still resolved as names, never interpreted as IDs.

Successful lookups use a process-local cache, bounded by
`sync.maxCachedOrganizations` and `sync.organizationCacheTTL` (default one minute).
Inactive entries are pruned. Concurrent misses are coalesced without holding a
cache lock across API calls. Failed lookups are not cached. Rename, deletion, and
recreation are detected after cache expiry; a cached ID can remain in a generated
mapping until then. Use a shorter TTL when faster name-change detection is needed.
Missing organizations are omitted from the generated mapping and retried. Other API
failures preserve the last successfully applied configuration and retry later.

Backend org IDs and Grafana organization names may differ. Put backend IDs in rules
with `query` and Grafana names in rules with `grafana-*` verbs when necessary.
Unresolvable query-only organization names do not create Grafana organizations.

## Authoritative provider configuration

Mount a JSON or YAML file containing the complete non-generated SSO API body:

```yaml
settings:
  enabled: true
  name: Platform OIDC
  clientId: grafana
  clientSecret: REPLACE_WITH_REAL_SECRET
  authUrl: https://identity.example.com/realms/platform/protocol/openid-connect/auth
  tokenUrl: https://identity.example.com/realms/platform/protocol/openid-connect/token
  apiUrl: https://identity.example.com/realms/platform/protocol/openid-connect/userinfo
  scopes: openid profile email
  allowSignUp: true
  usePkce: true
  validateIdToken: true
  jwkSetUrl: https://identity.example.com/realms/platform/protocol/openid-connect/certs
```

Use API field names rather than grafana.ini section syntax. The sidecar generates
`orgMapping`, `orgAttributePath`, `skipOrgRoleSync`, `roleAttributeStrict`,
`roleAttributePath`, and `allowAssignGrafanaAdmin`. Supplying these keys in the base
file is rejected. Generated configuration enables role synchronization, uses strict
mapping, disables direct role mapping and automatic server-admin assignment, and
sets the complete mapping array, including an empty array when all grants disappear.

The complete provider record is written with `PUT`, so supply all other settings
and real secrets in the base file. Never populate the file from a masked API GET
response. Masked secret placeholders are rejected. The sidecar does not copy those
masked values back into Grafana.

The provider file and Grafana credentials are reread for rotation. Normal policy
changes are coalesced and synchronized after initial informer readiness; the
periodic loop also reloads files and detects API-visible configuration drift.
`sync.providerRefreshInterval` additionally reapplies the complete desired record
(default five minutes), correcting secret drift that masked GET responses cannot
reveal. Kubernetes Secret/ConfigMap volume updates also depend on kubelet projection.

Grafana admin credentials use a separate JSON file:

```json
{"username":"grafana-server-admin","password":"REPLACE_WITH_REAL_PASSWORD"}
```

A server-admin Basic-auth identity is required by Grafana's organization-name lookup
API. Mount credentials from a Secret; no credentials are passed through process
arguments or logged. The Kubernetes ServiceAccount needs read access to policy
objects and lease permissions for leader election; it does not need Secret API reads.

## Sidecar installation

By default, the chart installs supporting RBAC and a ServiceAccount for an existing
Grafana Pod. Install it in Grafana's namespace. Set `serviceAccount.name` to the
ServiceAccount used by that Pod, with `serviceAccount.create: false` if it exists.
Create the referenced credentials and provider Secrets first:

```yaml
grafana:
  url: http://127.0.0.1:3000
  credentialsSecret: grafana-org-sync-credentials
providerConfig:
  kind: Secret
  name: grafana-org-sync-provider
  key: provider.yaml
watch:
  roleBindingSelector: observability.addons.projectcapsule.dev/access=shared
  namespaceSelector: observability.addons.projectcapsule.dev/enabled=true
serviceAccount:
  create: false
  name: grafana
```

`helm get notes <release>` prints the configured container and volume definitions
to add to the Grafana workload through its chart or operator. When using this chart
as a dependency, the same definitions are available as the
`grafana-org-sync.container` and `grafana-org-sync.volumes` named templates. Mount
whole Secret/ConfigMap volumes, without `subPath`, so file updates are projected.
The sidecar uses ports 10081 for health and 8082 for metrics by default.

### Deploy with the Grafana Helm chart

The support chart does not inject a container into another Helm release. Configure
both releases with the same Grafana ServiceAccount and mount the two existing
Secrets (`provider.yaml` and `credentials.json`, as described above). For example,
install the support resources with:

```sh
helm upgrade --install grafana-org-sync ./charts/grafana-org-sync \
  --namespace observability-system \
  --set serviceAccount.create=false --set serviceAccount.name=grafana \
  --set watch.namespace=observability-system \
  --set leaderElection.id=grafana-org-sync
```

Add this to the values of your **Grafana** Helm release. Replace the image tag with
a published version. `extraContainers` is a templated YAML string and
`extraContainerVolumes` is a list in the Grafana chart; these are not values for the
org-sync support chart.

```yaml
serviceAccount:
  name: grafana
automountServiceAccountToken: true
grafana.ini:
  server:
    root_url: https://grafana.example.com/
  auth.proxy:
    enabled: false
  auth.generic_oauth:
    # The sidecar enables and owns this provider through the SSO API.
    enabled: false
  users:
    auto_assign_org_role: None
extraContainerVolumes:
  - name: grafana-org-sync-provider
    secret:
      secretName: grafana-org-sync-provider
  - name: grafana-org-sync-credentials
    secret:
      secretName: grafana-org-sync-credentials
extraContainers: |
  - name: grafana-org-sync
    image: ghcr.io/peak-scale/observability-tenancy/grafana-org-sync:REPLACE_WITH_VERSION
    args:
      - --grafana-url=http://127.0.0.1:3000
      - --grafana-credentials-file=/etc/grafana-org-sync/credentials/credentials.json
      - --provider-config-file=/etc/grafana-org-sync/provider/provider.yaml
      - --watch-namespace=observability-system
      - --rolebinding-selector=observability.addons.projectcapsule.dev/access=shared
      - --leader-elect=true
      - --leader-election-id=grafana-org-sync
      - --leader-election-namespace=observability-system
    securityContext:
      allowPrivilegeEscalation: false
      readOnlyRootFilesystem: true
      runAsNonRoot: true
      runAsUser: 65532
      capabilities:
        drop: [ALL]
    ports:
      - name: org-sync-health
        containerPort: 10081
    readinessProbe:
      httpGet:
        path: /readyz
        port: org-sync-health
    livenessProbe:
      httpGet:
        path: /healthz
        port: org-sync-health
    resources:
      requests:
        cpu: 100m
        memory: 128Mi
      limits:
        memory: 256Mi
    volumeMounts:
      - name: grafana-org-sync-provider
        mountPath: /etc/grafana-org-sync/provider
        readOnly: true
      - name: grafana-org-sync-credentials
        mountPath: /etc/grafana-org-sync/credentials
        readOnly: true
```

```sh
helm upgrade --install grafana grafana/grafana \
  --namespace observability-system --values grafana-values.yaml
kubectl -n observability-system rollout status deployment/grafana
kubectl -n observability-system logs deployment/grafana -c grafana-org-sync
```

Register `https://grafana.example.com/login/generic_oauth` as an allowed callback
in the identity provider. Grafana must perform its own Generic OAuth login;
gateway auth-proxy headers do not establish the OAuth session needed for mapping
or datasource token forwarding. Keep a separate server-admin recovery login.
Use a Grafana OSS version supporting the SSO Settings API (enable its feature flag
on versions that require one). The provider settings must be supported by that
Grafana version; `validateIdToken` and `jwkSetUrl` are newer settings.

For datasources behind the read proxy, configure `jsonData.oauthPassThru: true`,
`jsonData.httpHeaderName1: X-Scope-OrgID`, and
`secureJsonData.httpHeaderValue1: tenant-a`. Point the URL at the appropriate
read-proxy Service, retaining the backend API prefix (for example `/prometheus`).
The forwarded **access token** must contain the configured issuer, audience,
username and groups. Some providers require an explicit access-token audience
mapper; an ID-token audience or the `azp` claim is not a substitute. Match identity
claims and prefixes between the sidecar and read proxy; the example uses defaults.

Provision Grafana organizations and selected grants before allowing OAuth login.
Keep grants in a namespace whose RBAC writers are trusted. Grafana readiness will
include the sidecar's first successful synchronization. New OAuth sessions then
receive the generated organization mappings.

Grafana background alert evaluations do not carry an interactive user's OAuth
token. Use a separately authorized workload datasource for those jobs; do not add
query paths to the public-path allowlist to make background requests succeed.
Restrict direct backend connectivity so untrusted callers cannot bypass the proxy.

For multiple Grafana replicas sharing one database/provider, all sidecars must use
the same leader-election namespace and ID. One elected writer publishes settings;
standbys keep their policy watches ready. The chart defaults the lease namespace
to the release namespace and the lease ID to the release name. Use a distinct lease
for each independently managed Grafana database/provider.

A standalone deployment is also available with `deployment.enabled: true` and a
reachable `grafana.url`. HTTPS is required for non-loopback endpoints unless
`grafana.allowInsecure` is explicitly enabled. Custom CA bundles can be mounted
through extra volumes and the standard Go TLS environment settings.

## Membership timing and validation

Mapping updates reload Grafana's provider configuration at runtime. Existing user
memberships synchronize on a subsequent OAuth login; updating mapping configuration
does not immediately remove existing memberships. Empty-result and last-admin
behavior can also prevent membership cleanup. The read proxy remains the authority
for backend requests and processes RBAC revocation through its own watches.

`task e2e:grafana-org-sync` creates a disposable Kind cluster and runs the new
Grafana suite together with the affected read-proxy regression suite. The Grafana
scenario creates two real Tenant fixtures and a Pod containing Grafana, the sidecar,
and a local OIDC fixture. It exercises real OAuth login, role verbs, namespace and
binding selection, cross-tenant isolation, organization deletion/recreation, provider
drift, Secret volume reload, and membership removal on a new login.

## Values

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| affinity | object | `{}` |  |
| args.extraArgs | list | `[]` |  |
| deployment | object | `{"enabled":false}` | Install a standalone controller. The default installs support RBAC for a sidecar in an existing Grafana Pod. |
| extraEnv | list | `[]` |  |
| extraVolumeMounts | list | `[]` |  |
| extraVolumes | list | `[]` |  |
| fullnameOverride | string | `""` |  |
| grafana.allowInsecure | bool | `false` |  |
| grafana.credentialsSecret | string | `"grafana-org-sync-credentials"` | Existing Secret containing credentials.json with Grafana server-admin username and password. |
| grafana.url | string | `"http://127.0.0.1:3000"` |  |
| identity.groupsClaim | string | `"groups"` |  |
| identity.groupsPrefix | string | `"oidc:"` |  |
| identity.usernameClaim | string | `"sub"` |  |
| identity.usernamePrefix | string | `"oidc:"` |  |
| image.pullPolicy | string | `"IfNotPresent"` |  |
| image.registry | string | `"ghcr.io"` |  |
| image.repository | string | `"peak-scale/observability-tenancy/grafana-org-sync"` |  |
| image.tag | string | `""` |  |
| imagePullSecrets | list | `[]` |  |
| leaderElection.enabled | bool | `true` |  |
| leaderElection.id | string | `""` | Use the same lease ID and namespace for all sidecars sharing one Grafana database/provider. |
| leaderElection.namespace | string | `""` |  |
| monitoring.enabled | bool | `true` |  |
| nameOverride | string | `""` |  |
| nodeSelector | object | `{}` |  |
| podAnnotations | object | `{}` |  |
| podSecurityContext.seccompProfile.type | string | `"RuntimeDefault"` |  |
| providerConfig.key | string | `"provider.yaml"` |  |
| providerConfig.kind | string | `"Secret"` | Secret is recommended because the authoritative provider body contains OAuth client secrets. ConfigMap is also supported. |
| providerConfig.name | string | `"grafana-org-sync-provider"` |  |
| rbac.create | bool | `true` |  |
| replicaCount | int | `1` |  |
| resources.limits.memory | string | `"256Mi"` |  |
| resources.requests.cpu | string | `"100m"` |  |
| resources.requests.memory | string | `"128Mi"` |  |
| revisionHistoryLimit | int | `nil` | Number of old ReplicaSets to retain for rollbacks. If unset, the Kubernetes default (10) applies; 0 retains none. |
| securityContext.allowPrivilegeEscalation | bool | `false` |  |
| securityContext.capabilities.drop[0] | string | `"ALL"` |  |
| securityContext.readOnlyRootFilesystem | bool | `true` |  |
| securityContext.runAsNonRoot | bool | `true` |  |
| securityContext.runAsUser | int | `65532` |  |
| serviceAccount.annotations | object | `{}` |  |
| serviceAccount.create | bool | `true` |  |
| serviceAccount.name | string | `""` | For sidecars, set this to the ServiceAccount used by the Grafana Pod and disable create when it already exists. |
| sync.interval | string | `"30s"` |  |
| sync.maxCachedOrganizations | int | `10000` |  |
| sync.organizationCacheTTL | string | `"1m"` |  |
| sync.providerRefreshInterval | string | `"5m"` | Reassert the full configuration, including secrets masked by Grafana GET responses. |
| sync.requestTimeout | string | `"10s"` |  |
| tolerations | list | `[]` |  |
| watch.authorizationAPIGroup | string | `"observability.projectcapsule.dev"` |  |
| watch.authorizationResource | string | `"organizations"` |  |
| watch.namespace | string | `""` |  |
| watch.namespaceSelector | string | `""` |  |
| watch.roleBindingSelector | string | `"observability.addons.projectcapsule.dev/access=shared"` |  |
