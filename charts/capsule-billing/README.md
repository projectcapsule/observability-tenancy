# capsule-billing

Tenant cost estimates from Capsule quota allocations and optional measured usage using native
Prometheus recording rules. Optional private evaluator and tenant Grafana dashboard.
All prices default to zero.

See the [billing guide](../../docs/content/docs/metrics/billing.md) for inputs,
ordered pricing rules, label selectors, metric distribution and accounting limits.
Adapt [example values](../../docs/examples/billing/values.yaml) to the installation.

## Values

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| cluster | string | `""` |  |
| dashboard.datasourceUID | string | `"metrics"` |  |
| dashboard.enabled | bool | `false` |  |
| dashboard.folderTitle | string | `"Billing"` |  |
| dashboard.folderUID | string | `"tenant-billing-folder"` |  |
| dashboard.instanceSelector | object | `{}` |  |
| dashboard.uid | string | `"tenant-billing"` |  |
| metrics.capsuleHealthSelector | string | `"billing_source=\"capsule\""` |  |
| metrics.metadataHealthSelector | string | `"billing_source=\"metadata\""` |  |
| metrics.namespaceLabels | string | `"kube_namespace_labels"` |  |
| metrics.tenantLabels | string | `"kube_customresource_capsule_tenant_labels"` |  |
| pricing.currency | string | `"USD"` |  |
| pricing.rules[0].match | object | `{}` |  |
| pricing.rules[0].name | string | `"default"` |  |
| pricing.rules[0].namespace.period | string | `"month"` |  |
| pricing.rules[0].namespace.price | int | `0` |  |
| pricing.rules[0].quotaSystems[0] | string | `"TenantResourceQuota"` |  |
| pricing.rules[0].quotaSystems[1] | string | `"GlobalResourceQuota"` |  |
| pricing.rules[0].quotaSystems[2] | string | `"ResourcePool"` |  |
| pricing.rules[0].quotaSystems[3] | string | `"CustomQuota"` |  |
| pricing.rules[0].quotaSystems[4] | string | `"GlobalCustomQuota"` |  |
| pricing.rules[0].resources."limits.cpu".period | string | `"hour"` |  |
| pricing.rules[0].resources."limits.cpu".price | int | `0` |  |
| pricing.rules[0].resources."limits.cpu".unit | string | `"cores"` |  |
| pricing.rules[0].resources."limits.cpu".unitSize | int | `1` |  |
| pricing.rules[0].resources."limits.memory".period | string | `"hour"` |  |
| pricing.rules[0].resources."limits.memory".price | int | `0` |  |
| pricing.rules[0].resources."limits.memory".unit | string | `"GiB"` |  |
| pricing.rules[0].resources."limits.memory".unitSize | int | `1073741824` |  |
| pricing.rules[0].resources."requests.cpu".period | string | `"hour"` |  |
| pricing.rules[0].resources."requests.cpu".price | int | `0` |  |
| pricing.rules[0].resources."requests.cpu".unit | string | `"cores"` |  |
| pricing.rules[0].resources."requests.cpu".unitSize | int | `1` |  |
| pricing.rules[0].resources."requests.memory".period | string | `"hour"` |  |
| pricing.rules[0].resources."requests.memory".price | int | `0` |  |
| pricing.rules[0].resources."requests.memory".unit | string | `"GiB"` |  |
| pricing.rules[0].resources."requests.memory".unitSize | int | `1073741824` |  |
| pricing.rules[0].resources."requests.storage".period | string | `"month"` |  |
| pricing.rules[0].resources."requests.storage".price | int | `0` |  |
| pricing.rules[0].resources."requests.storage".unit | string | `"GiB"` |  |
| pricing.rules[0].resources."requests.storage".unitSize | int | `1073741824` |  |
| pricing.rules[0].tenant.period | string | `"month"` |  |
| pricing.rules[0].tenant.price | int | `0` |  |
| prometheus.enabled | bool | `false` |  |
| prometheus.image | string | `"quay.io/prometheus/prometheus:v3.15.0-distroless"` |  |
| prometheus.remoteWriteHeaders | object | `{}` |  |
| prometheus.remoteWriteURL | string | `""` |  |
| prometheus.resources.limits.memory | string | `"1Gi"` |  |
| prometheus.resources.requests.cpu | string | `"100m"` |  |
| prometheus.resources.requests.memory | string | `"256Mi"` |  |
| prometheus.scrapeConfigs | list | `[]` |  |
| prometheus.storage | string | `"2Gi"` |  |
| prometheus.storageClassName | string | `""` |  |
| prometheus.version | string | `"v3.15.0"` |  |
| ruleLabels."observability.addons.projectcapsule.dev/rule-scope" | string | `"disabled"` |  |
| usage.emptyNamespacesQuery | string | `"(max by(cluster,namespace) (kube_namespace_status_phase{phase=\"Active\"} == 1) unless on(cluster,namespace) max by(cluster,namespace) (kube_pod_status_phase{phase=~\"Pending|Running|Unknown\"} == 1)) and on(cluster) (count by(cluster) (kube_pod_status_phase) > 0)"` |  |
| usage.enabled | bool | `false` |  |
| usage.healthSelector | string | `"billing_source=\"usage\""` |  |
| usage.queries.cpu | string | `"sum by(cluster,namespace) (max by(cluster,namespace,pod,container,id) ( rate(container_cpu_usage_seconds_total{namespace!=\"\",pod!=\"\",container!=\"\",container!=\"POD\",cpu=~\"total|\"}[1m]))) or on(cluster,namespace) (capsule:billing:internal:empty_namespace:info * 0)"` |  |
| usage.queries.memory | string | `"sum by(cluster,namespace) (max by(cluster,namespace,pod,container,id) ( avg_over_time(container_memory_working_set_bytes{namespace!=\"\",pod!=\"\",container!=\"\",container!=\"POD\"}[1m]))) or on(cluster,namespace) (capsule:billing:internal:empty_namespace:info * 0)"` |  |
