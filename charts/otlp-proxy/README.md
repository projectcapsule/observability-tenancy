# otlp-proxy

Authenticate Kubernetes ServiceAccounts and forward OTLP/HTTP and native OTLP/gRPC
to explicitly configured backends. Every request uses TokenReview and live
Namespace/ServiceAccount checks. The trusted namespace annotation
`observe.addons.projectcapsule.dev/org` supplies the single storage org;
caller headers, resource attributes and account labels cannot select another org.
A same-key single-org Namespace label is supported when the annotation is absent.
A multi-org annotation or conflicting pair is rejected, with no label/default
fallback. Namespace and ServiceAccount selectors continue to use labels.

Configure at least one signal/transport upstream. Unconfigured signals and
non-export APIs are unavailable. HTTP and gRPC have separate upstream URLs;
the proxy does not convert either transport or signal format.

The chart installs two stateless replicas, a dual-port Service, minimal Kubernetes
API permissions, a disruption budget and optional ServiceMonitor. Backend
NetworkPolicies must prevent direct tenant access. Install backends separately.

Read [installation](../../docs/content/docs/tracing/otlp-proxy/installation.md),
[architecture](../../docs/content/docs/tracing/otlp-proxy/architecture.md) and
[usage](../../docs/content/docs/tracing/otlp-proxy/usage.md) for sender token mounts,
Alloy examples, TLS, resource limits and acceptance checks. Build/publish the image
and OCI chart from this checkout before using a new release tag.

## Values

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| affinity | object | `{}` |  |
| fullnameOverride | string | `""` |  |
| image.pullPolicy | string | `"IfNotPresent"` |  |
| image.registry | string | `"ghcr.io"` |  |
| image.repository | string | `"peak-scale/observability-tenancy/otlp-proxy"` |  |
| image.tag | string | `""` |  |
| imagePullSecrets | list | `[]` |  |
| monitoring.enabled | bool | `true` |  |
| monitoring.serviceMonitor.additionalLabels | object | `{}` |  |
| monitoring.serviceMonitor.enabled | bool | `false` |  |
| monitoring.serviceMonitor.interval | string | `"30s"` |  |
| nameOverride | string | `""` |  |
| nodeSelector | object | `{}` |  |
| podAnnotations | object | `{}` |  |
| podDisruptionBudget.enabled | bool | `true` |  |
| podDisruptionBudget.minAvailable | int | `1` |  |
| podSecurityContext.fsGroup | int | `65532` |  |
| podSecurityContext.runAsGroup | int | `65532` |  |
| podSecurityContext.runAsNonRoot | bool | `true` |  |
| podSecurityContext.runAsUser | int | `65532` |  |
| podSecurityContext.seccompProfile.type | string | `"RuntimeDefault"` |  |
| proxy.audience | string | `"observability-write"` | Required audience of tenant ServiceAccount tokens; authentication cannot be disabled. |
| proxy.maxBodyBytes | int | `8388608` | Maximum wire body bytes, including compressed bodies and gRPC framing. |
| proxy.maxConcurrentRequests | int | `8` | Bounds active authentication, buffered requests and upstream requests per replica. |
| proxy.namespaceSelector | string | `"observability.addons.projectcapsule.dev/enabled=true"` | Kubernetes label selector for eligible sender namespaces. Empty selects all mapped namespaces. |
| proxy.requestTimeout | string | `"30s"` |  |
| proxy.serviceAccountSelector | string | `"observability.addons.projectcapsule.dev/write=true"` | Required nonempty opt-in ServiceAccount label selector. |
| proxy.shutdownTimeout | string | `"30s"` |  |
| rbac.create | bool | `true` |  |
| replicaCount | int | `2` | Stateless gateway replicas; every replica authenticates requests independently. |
| resources.limits.memory | string | `"512Mi"` |  |
| resources.requests.cpu | string | `"100m"` |  |
| resources.requests.memory | string | `"128Mi"` |  |
| revisionHistoryLimit | int | `nil` | Number of old ReplicaSets to retain for rollbacks. If unset, the Kubernetes default (10) applies; 0 retains none. |
| securityContext.allowPrivilegeEscalation | bool | `false` |  |
| securityContext.capabilities.drop[0] | string | `"ALL"` |  |
| securityContext.readOnlyRootFilesystem | bool | `true` |  |
| service.grpcPort | int | `4317` |  |
| service.httpPort | int | `4318` |  |
| service.type | string | `"ClusterIP"` |  |
| serviceAccount.annotations | object | `{}` |  |
| serviceAccount.create | bool | `true` |  |
| serviceAccount.name | string | `""` |  |
| tls.secretName | string | `""` | Optional inbound TLS Secret with tls.crt and tls.key. Mounts are read-only without subPath. |
| tolerations | list | `[]` |  |
| topologySpreadConstraints | list | `[]` |  |
| upstreams.caSecretName | string | `""` | Optional Secret in the release namespace, with ca.crt for additional backend TLS trust. |
| upstreams.logs.grpcURL | string | `""` |  |
| upstreams.logs.httpURL | string | `""` |  |
| upstreams.metrics.grpcURL | string | `""` |  |
| upstreams.metrics.httpURL | string | `""` |  |
| upstreams.traces.grpcURL | string | `""` | Native OTLP/gRPC URL. Use http for h2c or https for verified TLS; no path prefix. |
| upstreams.traces.httpURL | string | `""` | OTLP/HTTP root. Empty disables /v1/traces; path prefixes are preserved. |
