---
aliases: ["/docs/grafana-org-sync/installation/"]
title: "Installation"
weight: 10
---

You need existing Grafana organisations, the Generic OAuth SSO Settings API,
a Grafana server-admin identity with Basic auth enabled, an OAuth client and
trusted Kubernetes authorization grants. Run commands from the repository root.

## Provide configuration and credentials

Prepare the complete provider body and a server-admin `credentials.json`, then
create the two Secrets as described in the
[usage guide]({{< relref "/docs/grafana/grafana-org-sync/usage" >}}).
Do not commit real OAuth or Grafana credentials. Org-sync generates the org
mapping and role restriction fields; omit those from the provider body.

## Install as a sidecar with the Grafana Helm chart

Yes: in sidecar mode, the Grafana Pod contains both `grafana` and
`grafana-org-sync`. The sidecar reaches Grafana on `127.0.0.1:3000` and uses the
Pod's Kubernetes ServiceAccount to watch grants and participate in leader election.

There are two values files, consumed by different charts:

| Values file | Helm chart | Installs |
| --- | --- | --- |
| [grafana-org-sync.values.yaml]({{< relurl "examples/grafana-org-sync.values.yaml" >}}) | This repository's `grafana-org-sync` | Reader/election RBAC for the Grafana ServiceAccount; no Deployment |
| [grafana-with-org-sync.values.yaml]({{< relurl "examples/grafana-with-org-sync.values.yaml" >}}) | Upstream `grafana` | Adds the org-sync container and its Secret volumes to Grafana's Pod |

Create the two Secrets first using the usage guide above. The credentials must
identify an existing Grafana **server administrator** with Basic authentication;
the sidecar does not create that account. Keep the complete OAuth provider body
in the provider Secret, with generated org mapping fields omitted.

Install support RBAC in the same namespace as Grafana. The example disables
ServiceAccount creation because the Grafana chart creates the `grafana` account:

```sh
helm upgrade --install grafana-org-sync ./charts/grafana-org-sync \
  --namespace monitoring \
  --values docs/examples/grafana-org-sync.values.yaml \
  --set-string image.tag="${ORG_SYNC_IMAGE_TAG:?select the built org-sync image tag}"
```

The [Grafana overlay]({{< relurl "examples/grafana-with-org-sync.values.yaml" >}})
contains the full container configuration:

{{< example file="grafana-with-org-sync.values.yaml" lang="yaml" >}}

Merge this overlay with the authoritative values of your Grafana release.
`extraContainerVolumes` is a Helm list and `extraContainers` is a complete YAML
container-list string for compatibility with older Grafana charts. Both replace
their previous values, so retain any existing containers/volumes when combining
files. `orgSyncImage` is a local helper consumed by the templated string. The overlay
uses the upstream chart's `extraContainers` mechanism; `sidecar.dashboards` and
`sidecar.datasources` configure different helpers.

```sh
helm upgrade --install grafana grafana \
  --repo https://grafana-community.github.io/helm-charts \
  --version "${GRAFANA_CHART_VERSION:?select your Grafana chart version}" \
  --namespace monitoring --create-namespace \
  --values /private/path/current-grafana.values.yaml \
  --values docs/examples/grafana-with-org-sync.values.yaml \
  --set-string "orgSyncImage=ghcr.io/peak-scale/observability-tenancy/grafana-org-sync:${ORG_SYNC_IMAGE_TAG:?set the built image tag}"
```

For kube-prometheus-stack's Grafana subchart, place these Grafana values under
that chart's top-level `grafana:` key, preserving its existing values.
The support RBAC release still binds the actual Grafana Pod ServiceAccount.

If your namespace, ServiceAccount, grant selectors, identity claims or Lease
change, update **both** the support chart values and the sidecar arguments.
Set `automountServiceAccountToken: true` on the Grafana Pod. Mount whole Secret
directories without `subPath` for rotation. All sidecars sharing the same Grafana
database/provider must use the same Lease namespace/ID.

## Standalone alternative

Set `deployment.enabled=true` and `serviceAccount.create=true` on the org-sync
chart, choose its own ServiceAccount and configure `grafana.url` to a reachable
HTTPS endpoint. Loopback only reaches Grafana when they share a Pod. Non-loopback
HTTP requires an explicit insecure opt-in. See the
[usage reference]({{< relref "/docs/grafana/grafana-org-sync/usage" >}}).

## Verify

Inspect reconciliation metrics and log in as a user with selected grants. Verify
its org switcher and role, and query through a read proxy using the same claim
and prefix mapping. Manual OAuth UI edits are overwritten by reconciliation.
Org-sync does not create orgs, dashboards or datasources.

```sh
kubectl -n monitoring rollout status deployment/grafana
kubectl -n monitoring get pods -l app.kubernetes.io/instance=grafana \
  -o jsonpath='{range .items[*]}{.metadata.name}{": "}{.spec.containers[*].name}{"\n"}{end}'
kubectl -n monitoring logs deployment/grafana --container grafana-org-sync
```

Expect the Pod to contain both containers. A healthy leader must complete a
Grafana sync; a healthy standby synchronizes its grant caches. If readiness fails,
check the Secrets, Grafana API availability, Basic credentials, ServiceAccount
token mount and RBAC. The upstream
[Grafana chart values](https://github.com/grafana-community/helm-charts/blob/main/charts/grafana/values.yaml)
document the sidecar/volume extension points.
