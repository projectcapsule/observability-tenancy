# cortex-proxy

Route Prometheus remote-write metrics to Cortex or Mimir orgs using Kubernetes Namespace metadata.

Org routing supports the Namespace annotation
`observe.addons.projectcapsule.dev/org`, with a same-key single-org label fallback
when the annotation is absent. Ingestion requires one resolved org; conflicting
label/annotation values and multi-org annotations are rejected. Namespace/account
selectors remain labels under `observability.addons.projectcapsule.dev/`.

Optional `config.metricRoutes` CEL rules can inspect every metric label and
compute destination org IDs, or resolve Capsule Tenant metadata from any label.
All matching destinations receive one copy per series. Namespace routing is the
fallback when none matches. See [usage](../../docs/content/docs/metrics/cortex-proxy/usage.md)
and the [billing guide](../../docs/content/docs/metrics/billing.md).

## Installation

From the repository root, adapt the example backend and namespace selector,
then install the local chart with an image tag built/published from this checkout:

```sh
helm upgrade --install cortex-proxy ./charts/cortex-proxy \
  --namespace monitoring --create-namespace \
  --values docs/examples/metrics/proxy.values.yaml \
  --set-string image.tag="${PROXY_IMAGE_TAG:?set a built image tag}"
```

The example serves a platform-owned collector and has ServiceAccount
write authentication disabled. Restrict access to that trusted collector path.
For tenant-managed writers, enable `config.serviceAccountAuth.enabled` and
configure the namespace/account selectors and audience described in the guides.
The chart does not install the storage backend or protect namespace metadata
through admission policy.

- [Installation](../../docs/content/docs/metrics/cortex-proxy/installation.md)
- [Architecture](../../docs/content/docs/metrics/cortex-proxy/architecture.md)
- [Usage](../../docs/content/docs/metrics/cortex-proxy/usage.md)
- [Shared org metadata and compatibility](../../docs/content/docs/guides/namespace-association.md)

## Values

The following Values are available for this chart.

### Global Values

| Key | Type | Default | Description |
|-----|------|---------|-------------|

### General Parameters

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| affinity | object | `{}` | Set affinity rules |
| args.extraArgs | list | `[]` | A list of extra arguments to add to the capsule-argo-addon |
| args.logLevel | int | `4` | Log Level |
| args.pprof | bool | `false` | Enable Profiling |
| fullnameOverride | string | `""` |  |
| image.pullPolicy | string | `"IfNotPresent"` | Set the image pull policy. |
| image.registry | string | `"ghcr.io"` | Set the image registry |
| image.repository | string | `"peak-scale/observability-tenancy/cortex-proxy"` | Set the image repository |
| image.tag | string | `""` | Overrides the image tag whose default is the chart appVersion. |
| imagePullSecrets | list | `[]` | Configuration for `imagePullSecrets` so that you can use a private images registry. |
| livenessProbe | object | `{"httpGet":{"path":"/healthz","port":10080}}` | Configure the liveness probe using Deployment probe spec |
| nameOverride | string | `""` |  |
| nodeSelector | object | `{}` | Set the node selector |
| pdb.enabled | bool | `false` | Specifies whether an hpa should be created. |
| pdb.minAvailable | int | `1` | The number of pods from that set that must still be available after the eviction |
| podAnnotations | object | `{}` | Annotations to add |
| podSecurityContext | object | `{"seccompProfile":{"type":"RuntimeDefault"}}` | Set the securityContext |
| priorityClassName | string | `""` | Set the priority class name of the Capsule pod |
| rbac.enabled | bool | `true` | Enable bootstraping of RBAC resources |
| readinessProbe | object | `{"httpGet":{"path":"/readyz","port":10080}}` | Configure the readiness probe using Deployment probe spec |
| replicaCount | int | `1` | Amount of replicas |
| resources | object | `{"limits":{"cpu":"200m","memory":"128Mi"},"requests":{"cpu":"100m","memory":"128Mi"}}` | Set the resource requests/limits |
| revisionHistoryLimit | int | `nil` | Number of old ReplicaSets to retain for rollbacks. If unset, the Kubernetes default (10) applies; 0 retains none. |
| securityContext | object | `{"allowPrivilegeEscalation":false,"capabilities":{"drop":["ALL"]},"readOnlyRootFilesystem":true,"runAsNonRoot":true,"runAsUser":1000}` | Set the securityContext for the container |
| serviceAccount.annotations | object | `{}` | Annotations to add to the service account. |
| serviceAccount.create | bool | `true` | Specifies whether a service account should be created. |
| serviceAccount.name | string | `""` | The name of the service account to use. |
| tolerations | list | `[]` | Set list of tolerations |
| topologySpreadConstraints | list | `[]` | Set topology spread constraints |

### Config Parameters

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| config.backend | object | `{"auth":{"password":"","username":""},"url":"http://cortex-distributor.cortex.svc:8080/api/v1/push"}` | Configure the backend to redirect all the requests to |
| config.backend.auth.password | string | `""` | Password |
| config.backend.auth.username | string | `""` | Username |
| config.backend.url | string | `"http://cortex-distributor.cortex.svc:8080/api/v1/push"` | Where to send the modified requests (Cortex) |
| config.concurrency | int | `1000` | Maximum number of concurrent incoming HTTP connections |
| config.httpErrorCode | int | `429` | HTTP error code to return when the request is rejected (backend unavailable, no tenant found, etc.). 429 indicates for most clients that the request was rejected and that it should be retried later. |
| config.ipv6 | bool | `false` | Whether to enable querying for IPv6 records |
| config.maxConnectionDuration | string | `"0s"` | Maximum duration to keep outgoing connections alive (to Cortex/Mimir) Useful for resetting L4 load-balancer state Use 0 to keep them indefinitely |
| config.maxConnectionsPerHost | int | `64` | Maximum concurrent outgoing tenant requests per proxy, shared across all incoming batches. Serialization and compression wait for capacity within the batch timeout. |
| config.maxDecodedBodySize | int | `33554432` | Maximum uncompressed input or serialized tenant protobuf size in bytes (32 MiB). Oversized inputs return HTTP 413. |
| config.maxInFlightBytes | int | `67108864` | Admission budget for the sum of compressed and decoded input bytes held by active batches (64 MiB). Exhaustion returns httpErrorCode. This excludes Go object overhead and outgoing buffers; size pod memory accordingly. |
| config.metadata | bool | `false` | Whether to forward metrics metadata from Prometheus to Cortex Since metadata requests have no timeseries in them - we cannot divide them into tenants So the metadata requests will be sent to the default tenant only, if one is not defined - they will be dropped |
| config.metricRoutes | list | `[]` | Optional routing rules. metrics is an OR-list of exact names or * globs (omitted/empty means all), checked before the CEL match over metric (name) and labels (string map). Every matching rule selects an organization or Capsule Tenant; no matches preserve namespace/default routing. |
| config.selector | object | `{}` | Specify which tenants should be selected for this proxy. Tenants not matching the labels are not considered by the controller. |
| config.serviceAccountAuth.audience | string | `"observability-write"` | Required token audience. Clients must project or request tokens for this audience. |
| config.serviceAccountAuth.enabled | bool | `false` | Require a verified ServiceAccount in a selected namespace with matching account labels; scope writes to that namespace's org. False preserves existing trusted-collector behavior. |
| config.serviceAccountAuth.serviceAccountSelector | string | `"observability.addons.projectcapsule.dev/write=true"` | Nonempty ServiceAccount label selector for opt-in writers. Namespace selection reuses config.selector. |
| config.tenant.acceptAll | bool | `false` | Enable if you want all metrics from Prometheus to be accepted with a 204 HTTP code regardless of the response from Cortex. This can lose metrics if Cortex is throwing rejections. |
| config.tenant.default | string | `""` | Which tenant ID to use if the label is missing in any of the timeseries If this is not set or empty then the write request with missing tenant label will be rejected with HTTP code 400 |
| config.tenant.header | string | `"X-Scope-OrgID"` | To which header to add the tenant ID |
| config.tenant.labelRemove | bool | `false` | Whether to remove the tenant label from the request |
| config.tenant.labels | list | `[]` | Metric labels containing namespace names, used when no CEL routing rule matches. |
| config.tenant.prefix | string | `""` | Optional hard-coded prefix with delimeter for all tenant values. Delimeters allowed for use: https://grafana.com/docs/mimir/latest/configure/about-tenant-ids/ |
| config.tenant.prefixPreferSource | bool | `false` | If true will use the tenant ID of the inbound request as the prefix of the new tenant id. Will be automatically suffixed with a `-` character. Example:   Prometheus forwards metrics with `X-Scope-OrgID: Prom-A` set in the inbound request.   This would result in the tenant prefix being set to `Prom-A-`. |
| config.tenant.setCapsuleTenantAsDefault | bool | `false` | Explicitly allow the Capsule Tenant name as its org when no org metadata exists. Unknown Tenants still fail closed. |
| config.tenant.setHeader | bool | `true` | Whether to set the HTTP header (Header above) with the tenant ID. If false, no header will be set. Useful when you just want to aggregate the tenant as label to the data set. |
| config.tenant.setNamespaceAsDefault | bool | `false` | This has priority over the `default` tenant ID. |
| config.tenant.tenantLabel | string | `""` | Set this value to add the evaluated tenant as label on the data set. If empty, no label is added |
| config.timeout | string | `"10s"` | Timeout for processing and delivering an incoming batch, including waiting for backend capacity |
| config.timeoutShutdown | string | `"10s"` | Timeout to wait on shutdown to allow load balancers detect that we're going away. During this period after the shutdown command the /alive endpoint will reply with HTTP 503. Set to 0s to disable. |

### Autoscaling Parameters

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| autoscaling.annotations | object | `{}` | Annotations to add to the hpa. |
| autoscaling.behavior | object | `{}` | HPA [behavior](https://kubernetes.io/docs/tasks/run-application/horizontal-pod-autoscale/) |
| autoscaling.enabled | bool | `false` | Specifies whether an hpa should be created. |
| autoscaling.labels | object | `{}` | Labels to add to the hpa. |
| autoscaling.maxReplicas | int | `3` | Set the maxReplicas for hpa. |
| autoscaling.metrics | list | `[]` | Custom [metrics-objects](https://kubernetes.io/docs/tasks/run-application/horizontal-pod-autoscale-walkthrough/#autoscaling-on-multiple-metrics-and-custom-metrics) for capsule-proxy hpa |
| autoscaling.minReplicas | int | `1` | Set the minReplicas for hpa. |
| autoscaling.targetCPUUtilizationPercentage | int | `0` | Set the targetCPUUtilizationPercentage for hpa. |
| autoscaling.targetMemoryUtilizationPercentage | int | `0` | Set the targetMemoryUtilizationPercentage for hpa. |

### Monitoring Parameters

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| monitoring.enabled | bool | `false` | Enable Monitoring of the Operator |
| monitoring.rules.annotations | object | `{}` | Assign additional Annotations |
| monitoring.rules.enabled | bool | `true` | Enable deployment of PrometheusRules |
| monitoring.rules.groups | list | `[]` | Prometheus Groups for the rule |
| monitoring.rules.labels | object | `{}` | Assign additional labels |
| monitoring.rules.namespace | string | `""` | Install the rules into a different Namespace, as the monitoring stack one (default: the release one) |
| monitoring.serviceMonitor.annotations | object | `{}` | Assign additional Annotations |
| monitoring.serviceMonitor.enabled | bool | `true` | Enable ServiceMonitor |
| monitoring.serviceMonitor.endpoint.interval | string | `"15s"` | Set the scrape interval for the endpoint of the serviceMonitor |
| monitoring.serviceMonitor.endpoint.metricRelabelings | list | `[]` | Set metricRelabelings for the endpoint of the serviceMonitor |
| monitoring.serviceMonitor.endpoint.relabelings | list | `[]` | Set relabelings for the endpoint of the serviceMonitor |
| monitoring.serviceMonitor.endpoint.scrapeTimeout | string | `""` | Set the scrape timeout for the endpoint of the serviceMonitor |
| monitoring.serviceMonitor.jobLabel | string | `"app.kubernetes.io/name"` | Prometheus Joblabel |
| monitoring.serviceMonitor.labels | object | `{}` | Assign additional labels according to Prometheus' serviceMonitorSelector matching labels |
| monitoring.serviceMonitor.matchLabels | object | `{}` | Change matching labels |
| monitoring.serviceMonitor.namespace | string | `""` | Install the ServiceMonitor into a different Namespace, as the monitoring stack one (default: the release one) |
| monitoring.serviceMonitor.serviceAccount.name | string | `""` |  |
| monitoring.serviceMonitor.serviceAccount.namespace | string | `""` |  |
| monitoring.serviceMonitor.targetLabels | list | `[]` | Set targetLabels for the serviceMonitor |
