# capsule-billing

Tenant cost estimates from Capsule and standard Kubernetes metrics using native
Prometheus recording rules. Optional private evaluator and tenant Grafana dashboard.
All prices default to zero.

See the [billing guide](../../docs/content/docs/metrics/billing.md) for inputs,
pricing periods, shared quota allocations, isolation and accounting limitations.
Adapt [example values](../../docs/examples/billing/values.yaml) to the installation.

## Values

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| cluster | string | `""` |  |
| dashboard.datasourceUID | string | `"metrics"` |  |
| dashboard.enabled | bool | `false` |  |
| dashboard.folderTitle | string | `"Billing"` |  |
| dashboard.folderUID | string | `"tenant-billing-folder"` |  |
| dashboard.instanceSelector.matchLabels.capsule-billing | string | `"enabled"` |  |
| dashboard.uid | string | `"tenant-billing"` |  |
| metrics.capsuleHealthSelector | string | `"billing_source=\"capsule\""` |  |
| metrics.containerSelector | string | `"namespace!=\"\",container!=\"\",container!=\"POD\""` |  |
| metrics.cpu | string | `"container_cpu_usage_seconds_total"` |  |
| metrics.egressBytesPerSecond | string | `""` |  |
| metrics.ingressBytesPerSecond | string | `""` |  |
| metrics.inventoryHealthSelector | string | `"billing_source=\"inventory\""` |  |
| metrics.memory | string | `"container_memory_working_set_bytes"` |  |
| metrics.networkHealthSelector | string | `"billing_source=\"network\""` |  |
| metrics.rateWindow | string | `"2m"` |  |
| metrics.usageHealthSelector | string | `"billing_source=\"usage\""` |  |
| pricing.cpuCoreHour | int | `0` |  |
| pricing.currency | string | `"USD"` |  |
| pricing.egressGiB | int | `0` |  |
| pricing.ingressGiB | int | `0` |  |
| pricing.memoryGiBHour | int | `0` |  |
| pricing.namespaceMonthly | int | `0` |  |
| pricing.resources."limits.cpu".monthly | int | `0` |  |
| pricing.resources."limits.cpu".unit | string | `"cores"` |  |
| pricing.resources."limits.cpu".unitSize | int | `1` |  |
| pricing.resources."limits.memory".monthly | int | `0` |  |
| pricing.resources."limits.memory".unit | string | `"GiB"` |  |
| pricing.resources."limits.memory".unitSize | int | `1073741824` |  |
| pricing.resources."requests.cpu".monthly | int | `0` |  |
| pricing.resources."requests.cpu".unit | string | `"cores"` |  |
| pricing.resources."requests.cpu".unitSize | int | `1` |  |
| pricing.resources."requests.memory".monthly | int | `0` |  |
| pricing.resources."requests.memory".unit | string | `"GiB"` |  |
| pricing.resources."requests.memory".unitSize | int | `1073741824` |  |
| pricing.resources."requests.storage".monthly | int | `0` |  |
| pricing.resources."requests.storage".unit | string | `"GiB"` |  |
| pricing.resources."requests.storage".unitSize | int | `1073741824` |  |
| pricing.tenantMonthly | int | `0` |  |
| prometheus.enabled | bool | `false` |  |
| prometheus.image | string | `"quay.io/prometheus/prometheus:v3.15.0-distroless"` |  |
| prometheus.remoteWriteURL | string | `""` |  |
| prometheus.resources.limits.memory | string | `"1Gi"` |  |
| prometheus.resources.requests.cpu | string | `"100m"` |  |
| prometheus.resources.requests.memory | string | `"256Mi"` |  |
| prometheus.scrapeConfigs | list | `[]` |  |
| prometheus.storage | string | `"2Gi"` |  |
| prometheus.storageClassName | string | `""` |  |
| prometheus.version | string | `"v3.15.0"` |  |
| quotaAssignments | list | `[]` |  |
| ruleLabels."observability.addons.projectcapsule.dev/rule-scope" | string | `"disabled"` |  |
