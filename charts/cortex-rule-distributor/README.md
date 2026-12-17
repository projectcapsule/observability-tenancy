# cortex-rule-distributor

Distribute Kubernetes PrometheusRules to Cortex or Mimir tenants.

The chart installs one shared controller with leader election, a pre-created
Lease, read-only discovery RBAC, a health/metrics Service and an optional
ServiceMonitor. It requires the PrometheusRule CRD and an API-enabled Ruler with
writable rule storage. It does not install either backend or tenant admission policy.

Cortex uses `ruler.apiPath=/api/v1/rules` by default. For Mimir set
`ruler.apiPath=/prometheus/config/v1/rules` and the corresponding `ruler.url`.

Org destinations use `observe.addons.projectcapsule.dev/org` on Namespaces and
PrometheusRules. An annotation can contain comma-separated orgs; a same-key label
provides one fallback destination only when the annotation is absent. Rule scope
and source-namespace selection remain labels. See the
[metadata contract](../../docs/content/docs/guides/namespace-association.md).

Read the [installation and architecture chapters](../../docs/content/docs/alerting/cortex-rule-distributor/_index.md).
Images and OCI chart packages must be built/published from this checkout before
using the new name with a released tag.

## Values

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| affinity | object | `{}` |  |
| extraEnv | list | `[]` |  |
| extraVolumeMounts | list | `[]` |  |
| extraVolumes | list | `[]` |  |
| fullnameOverride | string | `""` |  |
| image.pullPolicy | string | `"IfNotPresent"` |  |
| image.registry | string | `"ghcr.io"` |  |
| image.repository | string | `"peak-scale/observability-tenancy/cortex-rule-distributor"` |  |
| image.tag | string | `""` |  |
| imagePullSecrets | list | `[]` |  |
| leaderElection.leaseName | string | `""` | Defaults to the release fullname. Preserve the previous Lease name during migration. |
| monitoring.serviceMonitor.additionalLabels | object | `{}` |  |
| monitoring.serviceMonitor.enabled | bool | `false` |  |
| monitoring.serviceMonitor.interval | string | `"30s"` |  |
| nameOverride | string | `""` |  |
| nodeSelector | object | `{}` |  |
| podAnnotations | object | `{}` |  |
| podDisruptionBudget.enabled | bool | `true` |  |
| podDisruptionBudget.minAvailable | int | `1` |  |
| podSecurityContext.seccompProfile.type | string | `"RuntimeDefault"` |  |
| rbac.create | bool | `true` |  |
| replicaCount | int | `2` | Two replicas share one Lease; only the elected leader reconciles rules. |
| resources.limits.memory | string | `"256Mi"` |  |
| resources.requests.cpu | string | `"50m"` |  |
| resources.requests.memory | string | `"128Mi"` |  |
| revisionHistoryLimit | int | `nil` | Number of old ReplicaSets to retain for rollbacks. If unset, the Kubernetes default (10) applies; 0 retains none. |
| ruler.apiPath | string | `"/api/v1/rules"` | Cortex default. Set /prometheus/config/v1/rules for Mimir. |
| ruler.url | string | `"http://cortex-ruler.monitoring.svc.cluster.local:8080"` | Required trusted backend root URL, excluding the rule API path. |
| securityContext.allowPrivilegeEscalation | bool | `false` |  |
| securityContext.capabilities.drop[0] | string | `"ALL"` |  |
| securityContext.readOnlyRootFilesystem | bool | `true` |  |
| securityContext.runAsNonRoot | bool | `true` |  |
| securityContext.runAsUser | int | `65532` |  |
| serviceAccount.annotations | object | `{}` |  |
| serviceAccount.create | bool | `true` |  |
| serviceAccount.name | string | `""` |  |
| tolerations | list | `[]` |  |
| watch.namespaceSelector | string | `""` | Source namespace label selector. Empty selects all; admission controls destinations. |
| watch.standaloneOrgs | list | `[]` |  |
| workers | int | `4` |  |
