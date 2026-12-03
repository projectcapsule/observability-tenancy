---
aliases: ["/docs/cortex-rule-distributor/installation/"]
title: "Installation"
weight: 10
---

Run commands from the repository root. Prerequisites are the Prometheus Operator
`monitoring.coreos.com/v1` PrometheusRule CRD, Kubernetes reader access, trusted
routing metadata, and a reachable Cortex or Mimir Ruler with `ruler.enable_api`
enabled and writable rule storage. A local read-only ruler backend cannot accept
API writes. The chart installs RBAC and a pre-created Lease; it does not install
these prerequisites or your tenant admission policy.

## Install for Cortex

Adapt the [Cortex values]({{< relurl "examples/cortex-rule-distributor.values.yaml" >}})
and choose an image tag built from this checkout:

```sh
helm upgrade --install cortex-rule-distributor ./charts/cortex-rule-distributor \
  --namespace monitoring --create-namespace \
  --values docs/examples/cortex-rule-distributor.values.yaml \
  --set-string image.tag="${IMAGE_TAG:?select the built image tag}"
```

The default API path is `/api/v1/rules`. The backend URL excludes that suffix.
The controller uses in-cluster Kubernetes credentials and two replicas share
one leader Lease. See the chart's values reference for resources, placement,
worker limits and optional ServiceMonitor configuration.

## Install for Mimir

Use the same chart and
[Mimir values]({{< relurl "examples/mimir-rule-distributor.values.yaml" >}}):

```sh
helm upgrade --install cortex-rule-distributor ./charts/cortex-rule-distributor \
  --namespace monitoring --create-namespace \
  --values docs/examples/mimir-rule-distributor.values.yaml \
  --set-string image.tag="${IMAGE_TAG:?select the built image tag}"
```

This sets `ruler.apiPath=/prometheus/config/v1/rules`. The binary equivalent is
`--ruler-url=http://MIMIR-RULER:8080 --ruler-api-path=/prometheus/config/v1/rules`.
The client sends the org header but has no configurable Basic/bearer credentials;
use a trusted internal route protected by your network policy.

## Register organisations and verify

Apply admitted namespace/rule metadata from the
[usage guide]({{< relref "/docs/alerting/cortex-rule-distributor/usage" >}}).
Watch the shared Lease and the `cortex_rule_distributor_*` metrics, then inspect
the destination Ruler's rule groups. Every object name must be unique among
sources targeting the same org. Readiness proves informer readiness, not backend
write success; verify successful reconciliations and actual remote groups.

## Upgrade from mimir-rule-sync

Build the renamed `cortex-rule-distributor` image. Replace `--mimir-ruler-url`
with `--ruler-url` and set the Mimir API path explicitly. Metrics now use the
`cortex_rule_distributor_` prefix; update alerting and dashboard consumers.

Keep the existing Lease namespace/name while old and new replicas overlap.
For an existing `mimir-rule-distributor` Lease, set
`leaderElection.leaseName=mimir-rule-distributor`, and transfer Helm ownership of
that Lease through your deployment owner before installing a replacement chart.
Do not create a second independent election group against the same remote rules.
Once the old writer is stopped, a coordinated move to the new Lease is possible.

The flat rule namespace and `mimir_org`/`rule_scope` ownership labels stay stable;
the rename does not require deleting or rewriting remote rule names.
