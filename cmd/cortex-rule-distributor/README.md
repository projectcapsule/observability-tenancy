# Cortex rule distributor

The [component chapter](../../docs/content/docs/alerting/cortex-rule-distributor/_index.md)
contains installation, architecture and usage instructions.

The command watches admitted Namespace and PrometheusRule metadata and writes
its managed rule groups to Cortex or Mimir. Cortex defaults to `/api/v1/rules`;
for Mimir set `--ruler-api-path=/prometheus/config/v1/rules`. Pass the backend
root URL with `--ruler-url`. It uses in-cluster credentials and one shared leader
Lease, with no dependency on Capsule APIs.
