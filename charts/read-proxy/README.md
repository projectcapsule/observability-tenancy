# read-proxy

OIDC-authenticated tenant-header authorization proxy

The dedicated `cmd/read-proxy` binary verifies OIDC JWTs and authorizes the tenant
IDs explicitly requested in a configurable header. It forwards requests to one
fixed upstream without interpreting queries or combining backend responses.

For a request with `X-Scope-OrgID: a|b`, both IDs must be authorized. An allowed
request for `a` stays scoped to `a`, even when the user also has access to `b`.
On protected paths, missing, malformed, duplicated, and partially unauthorized
tenant headers are rejected. Federation support remains a property of the upstream API.

## Configuration

For example, configure the upstream, trusted issuer/audience, binding selector,
namespace selector, and permitted read paths:

```yaml
proxy:
  upstreamURL: http://metrics-query.observability.svc:8080
  roleBindingSelector: observability.addons.projectcapsule.dev/access=shared
  namespaceSelector: observability.addons.projectcapsule.dev/enabled=true
  allowedPaths:
    - /prometheus/api/v1/query
    - /prometheus/api/v1/query_range
    - /prometheus/api/v1/labels
    - /prometheus/api/v1/label/[^/]+/values
    - /prometheus/api/v1/series
    - /prometheus/api/v1/metadata
  allowedMethods: [GET, POST]
  # Optional public backend endpoints; empty by default.
  publicPaths:
    - /ready
    - /version
oidc:
  issuerURL: https://identity.example.com/realms/platform
  audience: observability
```

The path examples must match your upstream's URL layout. Patterns match the entire
incoming decoded path; an upstream URL path prefix is appended afterward. No paths
are allowed by default. Keep management, deletion, ingestion, and other privileged
APIs outside the allowlist. Methods apply to every permitted path.

`proxy.publicPaths` is an optional string list of full-path regexes, exposed as the
repeatable `--public-path` flag (for example `--public-path=/ready
--public-path=/version`). It defaults to `[]`. A matching path is forwarded without
requiring a bearer token, tenant header, RBAC grant, or synchronized authorization
cache, and does not also need to appear in `allowedPaths`. Public matches take
precedence over protected matches. The proxy removes the configured tenant header,
Authorization header, cookies, and common identity headers from public requests,
even when `forwardAuthorization` is enabled. Method restrictions, path validation,
body limits, and request timeouts still apply. Only add endpoints intended for
anonymous use; a public regex also makes every matching subpath anonymous.

The corresponding binary flags include `--namespace-selector`,
`--rolebinding-selector`, and the repeatable `--allowed-path`.
`--watch-namespace` / `proxy.watchNamespace` adds a fixed namespace restriction;
its namespace must also match the namespace selector. The chart scopes Role and
RoleBinding read permissions to that namespace when configured. Namespace and
ClusterRole watches still require cluster-level read permissions.

Grafana should forward the logged-in user's OAuth token and configure the desired
tenant header in the datasource. The token must be a signed JWT with the configured
issuer and audience; opaque access tokens are unsupported. Username and group
claims default to `sub` and `groups`, with an `oidc:` prefix for both. Match these
prefixed values in RBAC subjects. No Kubernetes impersonation or TokenReview is
performed, and this component does not synchronize Grafana organizations.

## Grants

Only selected RoleBindings in selected namespaces contribute permissions. The
referenced Role or ClusterRole must contain an explicitly named organization:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: observability-reader
  namespace: tenant-a
rules:
  - apiGroups: [observability.projectcapsule.dev]
    resources: [organizations]
    resourceNames: [a]
    verbs: [query]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: observability-readers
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
  name: observability-reader
```

The namespace `tenant-a` must also carry the labels required by your namespace
selector. User and Group subjects are matched against verified claims. A
ServiceAccount subject uses its Kubernetes username, so the default OIDC username
prefix keeps ordinary OIDC subjects separate from service accounts. Kubernetes
service-account bearer tokens are not accepted by this OIDC authenticator unless
you deliberately configure a compatible trusted issuer and audience.

Grants compose across selected bindings. ClusterRoleBindings never grant access.
Rules without `resourceNames`, or with the literal resource name `*`, grant
nothing. Wildcard verbs, resources, or API groups still require finite explicit
organization names. These are application-specific RBAC attributes; no
`Organization` CRD or per-request Kubernetes authorization API call is needed.

Selected Roles, bindings, and namespace labels are trusted authorization policy.
A writer able to change those objects can grant backend access. Restrict these
writes to trusted administrators or a controller that validates each tenant's
allowed organization IDs. Namespace labels select policy sources; they do not
prove ownership of any backend organization.

Each replica watches policy changes and maintains indexed, reference-counted
grants. Protected requests fail closed until all initial handlers have synchronized.
Subsequent policy revocation follows watch-cache propagation; an API-server outage
can leave the last observed policy in use. In-flight queries retain their initial
authorization and end on cancellation, token expiry, or `requestTimeout`.

The listener serves HTTP for use behind a private service or TLS ingress. Keep the
backend inaccessible to untrusted callers that could bypass this proxy. By
default the proxy strips the bearer token, cookies, and common forwarded identity
headers before forwarding. Set `proxy.forwardAuthorization` only when the trusted
upstream requires the user's verified token. Use extra volumes and environment
variables for a private CA bundle when needed.

## Validation

`task e2e:read-proxy` builds the local image, creates a disposable Kind cluster with
a separate kubeconfig, installs the chart, and runs the `read-proxy` labeled suite.
It creates two real Tenant fixtures, selected and unselected namespaces, and tests
OIDC, scope preservation, isolation, and policy revocation. The proxy itself has no
Capsule API dependency; the test installs the Tenant CRD for these fixtures.

## Values

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| affinity | object | `{}` |  |
| args.extraArgs | list | `[]` |  |
| extraEnv | list | `[]` |  |
| extraVolumeMounts | list | `[]` |  |
| extraVolumes | list | `[]` | Additional volumes and mounts, for example a custom CA trust bundle. |
| fullnameOverride | string | `""` |  |
| image.pullPolicy | string | `"IfNotPresent"` |  |
| image.registry | string | `"ghcr.io"` |  |
| image.repository | string | `"peak-scale/observability-tenancy/read-proxy"` |  |
| image.tag | string | `""` |  |
| imagePullSecrets | list | `[]` |  |
| monitoring.enabled | bool | `true` |  |
| nameOverride | string | `""` |  |
| nodeSelector | object | `{}` |  |
| oidc.allowInsecureIssuer | bool | `false` | Allow HTTP issuer/JWKS endpoints only in isolated test environments. |
| oidc.audience | string | `""` |  |
| oidc.groupsClaim | string | `"groups"` |  |
| oidc.groupsPrefix | string | `"oidc:"` |  |
| oidc.issuerURL | string | `""` |  |
| oidc.jwksURL | string | `""` | Optional explicit JWKS URL. Otherwise discover the provider using issuerURL. |
| oidc.usernameClaim | string | `"sub"` |  |
| oidc.usernamePrefix | string | `"oidc:"` |  |
| podAnnotations | object | `{}` |  |
| podSecurityContext.seccompProfile.type | string | `"RuntimeDefault"` |  |
| proxy.allowedMethods[0] | string | `"GET"` |  |
| proxy.allowedMethods[1] | string | `"POST"` |  |
| proxy.allowedPaths | list | `[]` | Full-path regex allowlist. Empty denies all paths. Configure only the intended upstream read APIs. |
| proxy.authorizationAPIGroup | string | `"observability.projectcapsule.dev"` |  |
| proxy.authorizationResource | string | `"organizations"` |  |
| proxy.authorizationVerb | string | `"query"` |  |
| proxy.forwardAuthorization | bool | `false` | Forward the verified user bearer token to the fixed upstream. Otherwise remove it. |
| proxy.maxBodyBytes | int | `33554432` |  |
| proxy.maxHeaderBytes | int | `16384` |  |
| proxy.maxTenants | int | `32` |  |
| proxy.namespaceSelector | string | `""` | Only bindings in namespaces matching this selector grant access. Empty selects all namespaces. |
| proxy.publicPaths | list | `[]` | Full-path regex endpoints forwarded without authentication or a tenant header. Empty disables public endpoints. Method, size, and timeout limits still apply. |
| proxy.requestTimeout | string | `"5m"` |  |
| proxy.roleBindingSelector | string | `"observability.addons.projectcapsule.dev/access=shared"` | Only RoleBindings matching this nonempty Kubernetes label selector grant access. |
| proxy.tenantHeader | string | `"X-Scope-OrgID"` |  |
| proxy.tenantSeparator | string | `"|"` |  |
| proxy.upstreamURL | string | `""` | Required fixed upstream URL. The proxy appends the incoming path to any prefix. |
| proxy.watchNamespace | string | `""` | Optional fixed namespace restriction in addition to namespaceSelector. |
| rbac.create | bool | `true` |  |
| replicaCount | int | `1` | Number of independently authorizing proxy replicas. |
| resources.limits.memory | string | `"256Mi"` |  |
| resources.requests.cpu | string | `"100m"` |  |
| resources.requests.memory | string | `"128Mi"` |  |
| revisionHistoryLimit | int | `nil` | Number of old ReplicaSets to retain for rollbacks. If unset, the Kubernetes default (10) applies; 0 retains none. |
| securityContext.allowPrivilegeEscalation | bool | `false` |  |
| securityContext.capabilities.drop[0] | string | `"ALL"` |  |
| securityContext.readOnlyRootFilesystem | bool | `true` |  |
| securityContext.runAsNonRoot | bool | `true` |  |
| securityContext.runAsUser | int | `65532` |  |
| service.port | int | `8080` |  |
| service.type | string | `"ClusterIP"` |  |
| serviceAccount.annotations | object | `{}` |  |
| serviceAccount.create | bool | `true` |  |
| serviceAccount.name | string | `""` |  |
| tolerations | list | `[]` |  |
