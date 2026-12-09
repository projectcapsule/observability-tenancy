---
aliases: ["/docs/read-proxy/installation/"]
title: "Installation"
weight: 10
---

Run commands from the repository root. Configure a reachable fixed backend,
an HTTPS OIDC issuer, the intended access-token audience and selected
[authorization grants]({{< relref "/docs/guides/authorization" >}}).
The chart creates the Kubernetes reader RBAC; it does not create user grants.

## Deploy metrics and logs instances

Adapt the [Mimir values]({{< relurl "examples/mimir-read-proxy.values.yaml" >}})
and [Loki values]({{< relurl "examples/loki-read-proxy.values.yaml" >}}).
Set the issuer, audience, upstream and allowed paths. Keep `publicPaths` empty
for normal query and alert-management use.

```sh
helm upgrade --install mimir-read-proxy ./charts/read-proxy \
  --namespace monitoring --create-namespace \
  --values docs/examples/mimir-read-proxy.values.yaml \
  --set-string image.tag="${IMAGE_TAG:?select the built image tag}"
helm upgrade --install loki-read-proxy ./charts/read-proxy \
  --namespace monitoring \
  --values docs/examples/loki-read-proxy.values.yaml \
  --set-string image.tag="${IMAGE_TAG:?select the built image tag}"
```

For Cortex queries, choose the Cortex backend and its query allowlist. The
built-in alerting-management route matrix is currently Mimir-specific.

## Connect and verify

Terminate client TLS at your Gateway/Ingress and restrict direct backend access.
Query through the proxy with a valid bearer token and an authorised
`X-Scope-OrgID`; verify an unauthorised org is rejected. For Grafana, enable
Generic OAuth and `oauthPassThru` on datasources, and provision the org header
server-side. Follow the [usage guide]({{< relref "/docs/guides/read-proxy/usage" >}})
for working curl requests, datasources and alerting permissions.
