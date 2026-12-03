---
aliases: ["/docs/read-proxy/usage/"]
title: "Usage"
weight: 30
---

`read-proxy` verifies an OIDC bearer token, authorizes every org requested in the
tenant header against [selected RBAC grants]({{< relref "/docs/guides/authorization" >}}), and forwards the
request to one fixed backend. Run separate instances for Mimir and Loki.

The proxy serves HTTP. Put TLS termination in front of it for remote clients.
It needs Kubernetes reader permissions, access to OIDC discovery/JWKS over HTTPS,
and access to its backend. Restrict direct backend access to trusted components
so users cannot bypass this authorization step by setting their own tenant header.

## Deploy with Helm

1. Configure your OIDC client and obtain an access token with the intended
   issuer and audience. Set up [authorization grants]({{< relref "/docs/guides/authorization" >}}).
2. Edit [Mimir values]({{< relurl "examples/mimir-read-proxy.values.yaml" >}}) and
   [Loki values]({{< relurl "examples/loki-read-proxy.values.yaml" >}}) for your backend and IdP.
3. Choose an image containing `cmd/read-proxy`, then install the two releases:

```sh
# Set READ_PROXY_IMAGE_TAG to the built tag available to your cluster.
helm upgrade --install mimir-read-proxy ./charts/read-proxy \
  --namespace monitoring --create-namespace \
  -f docs/examples/mimir-read-proxy.values.yaml \
  --set-string image.tag="${READ_PROXY_IMAGE_TAG:?set the built image tag}"

helm upgrade --install loki-read-proxy ./charts/read-proxy \
  --namespace monitoring \
  -f docs/examples/loki-read-proxy.values.yaml \
  --set-string image.tag="${READ_PROXY_IMAGE_TAG:?set the built image tag}"
```

For imported local images, also set `image.registry`, `image.repository` and
`image.pullPolicy: Never` to match the node-cache image name. See the
[image notes]({{< relref "/docs/getting-started/overview#images-and-charts" >}}). The charts install ServiceAccounts,
reader RBAC, Deployments and Services; they do not install Mimir, Loki, Grafana,
an IdP, or user authorization grants.

The Mimir example enables alerting management. The Loki example only exposes log
query endpoints. Backend URLs point at the root of the relevant gateway; incoming
paths are appended to any configured upstream path prefix.

## Run the binary

The binary can also use your current kubeconfig outside Kubernetes, with the same
reader permissions. For a minimal Mimir query proxy:

```sh
go build -o bin/read-proxy ./cmd/read-proxy
./bin/read-proxy \
  --upstream-url=http://mimir-distributed-gateway.monitoring.svc \
  --oidc-issuer-url=https://idp.example/realms/example \
  --oidc-audience=grafana \
  --watch-namespace=monitoring \
  --namespace-selector=observability.addons.projectcapsule.dev/authorization=true \
  --allowed-path='/prometheus/api/v1/(query|query_range|query_exemplars|labels|series|metadata|status/buildinfo)' \
  --allowed-path='/prometheus/api/v1/label/[^/]+/values'
```

Use a backend address reachable from the machine running the binary. Run
`./bin/read-proxy --help` for all flags. See the
[configuration implementation](https://github.com/peak-scale/observability-tenancy/blob/main/internal/readproxy/config.go) and
[chart values](https://github.com/peak-scale/observability-tenancy/blob/main/charts/read-proxy/values.yaml) for the complete reference.

| Configuration | Default / meaning |
| --- | --- |
| `--upstream-url`, `--oidc-issuer-url`, `--oidc-audience` | Required |
| `--allowed-path` | Repeatable full-path regular expression; no paths allowed by default |
| `--allowed-methods` | `GET,POST` for ordinary allowlisted routes |
| `--authorization-verb` | `query`; separate HTTP ingest instances can require explicit signal-write verbs |
| `--public-path` | No public routes by default; matching routes skip authentication and have credentials/scope stripped |
| `--tenant-header`, `--tenant-separator` | `X-Scope-OrgID`, `\|` |
| `--oidc-jwks-url` | Optional explicit key endpoint; otherwise use discovery |
| Identity and binding selectors | See [authorization]({{< relref "/docs/guides/authorization" >}}); username/groups default to `sub`/`groups` with `oidc:` prefixes |
| `--forward-authorization` | `false`; removes the verified bearer token before backend forwarding |
| `--enable-alerting-management` | `false`; enables the built-in Mimir route/permission matrix below |
| `--max-tenants` | 32 requested IDs before deduplication |
| `--max-header-bytes`, `--max-body-bytes` | 16 KiB, 32 MiB |
| `--request-timeout` | 5 minutes; additionally bounded by token expiry, including streams |

Health checks have their own listener. Leave `publicPaths` empty for the normal
setup; exposing a query or management path there would make it public.

## Query directly

Forward the Mimir Service to a local port, then use a valid access token for a
subject with a `team-a` query grant:

```sh
kubectl -n monitoring port-forward service/mimir-read-proxy 18080:8080
# In another terminal, with ACCESS_TOKEN set to the user's valid OIDC access token:
curl --fail-with-body --get http://127.0.0.1:18080/prometheus/api/v1/query \
  --header "Authorization: Bearer ${ACCESS_TOKEN}" \
  --header 'X-Scope-OrgID: team-a' \
  --data-urlencode 'query=up'
```

For Loki, forward `service/loki-read-proxy` instead and request
`/loki/api/v1/query_range` with `--data-urlencode 'query={namespace="team-a-apps"}'`.
Do not send Grafana cookies, trusted user headers, an ID token in `X-ID-Token`, or
only an org header in place of the bearer token.

An ordinary query may request `X-Scope-OrgID: team-a|team-b` if the subject has
both grants and the backend supports federation. Missing, malformed, or
unauthorized requested scopes are rejected; a request never means "all my orgs".

## Use Grafana datasources

Enable native Generic OAuth in Grafana and set `oauthPassThru: true` on the
datasources. Set the org header server-side with `httpHeaderName1` and
`secureJsonData.httpHeaderValue1`. Keep the org header equal to the storage ID.

[examples/grafana-datasources.yaml]({{< relurl "examples/grafana-datasources.yaml" >}}) provisions
Metrics, Logs and Alertmanager for the existing Grafana org with example ID 2.
Change that numeric ID to the correct Grafana org and `team-a` to its storage ID
before use. Datasource URLs are:

| Datasource | URL suffix after the appropriate proxy Service |
| --- | --- |
| Metrics / Prometheus | `:8080/prometheus` |
| Logs / Loki | `:8080` |
| Alertmanager | `:8080/alertmanager` on the Mimir proxy |

Configure one set per Grafana org, or let your organisation controller provision
it. Avoid adding `/prometheus` to both the upstream URL and the Metrics datasource
URL. OAuth forwarding serves interactive requests; Grafana-managed background
evaluations need a separately authorized non-interactive identity.

## Manage Mimir rules and notifications

Add `--enable-alerting-management=true` (chart: `args.extraArgs`) to expose the
built-in API routes. They have their own method checks, including POST/DELETE;
`--allowed-methods` alone does not disable these management operations.

| API operation | Required grants for the requested org |
| --- | --- |
| GET `/prometheus/api/v1/rules`, `/prometheus/api/v1/alerts`, `/prometheus/config/v1/rules[/NAMESPACE[/GROUP]]` | `query` |
| POST a custom rule group, or DELETE a custom rule group/namespace | `query` and `grafana-editor` or `grafana-admin` |
| Read alert status, receivers, silences and sanitized Alertmanager status | `query` |
| Read/write notification configuration via `/api/v1/alerts` and its supported Alertmanager aliases | `query` and `grafana-editor` or `grafana-admin` |
| Create/update/delete silences | `query` and `grafana-editor` or `grafana-admin` |

All these operations require exactly one org. Flat controller-owned namespaces,
such as `kube-prometheus-stack-kubernetes-apps`, are readable but reject UI
writes. Before a rule write, the proxy checks the selected org's current rule
index for its `mimir_org` and `rule_scope` ownership labels. A failed ownership
lookup stops the write. UI payloads cannot set that controller-label combination.
Previous source-qualified namespaces containing an encoded `/`, legacy `git-*`
namespaces and infrastructure/tenant writer namespaces also remain protected.
Create UI rules in a separate custom namespace such as `applications`. The proxy
rejects federated rule groups and server-side file references in notification
configuration; configuration POST bodies are limited to 2 MiB. It redacts
notification configuration and cluster peer addresses from Alertmanager status.
Backend admin APIs and direct alert injection are not enabled by this extension.

In Grafana, select **Data source-managed** rules and the Metrics datasource. For
contacts, policies, templates and silences, select the organisation's external
Alertmanager datasource. Mimir must have its Ruler/Alertmanager APIs enabled,
ruler federation disabled, and an appropriate receiver egress firewall. This
proxy does not configure those backend settings or notification destinations.

## Health and troubleshooting

| Endpoint | Default listener | What it proves |
| --- | --- | --- |
| `/healthz` | `:10080` | Process health |
| `/readyz` | `:10080` | Initial authorization caches synchronized |
| `/metrics` | `:8081` | `read_proxy_requests_total{outcome=...}` and runtime metrics |

Readiness does not test upstream reachability. Check a real authorized query too.

| Response | Check |
| --- | --- |
| 401 | Missing/invalid bearer token, signature, issuer, audience, expiry or claims |
| 403 | Selected subject/org grant, required Editor/Admin grant, or a controller-owned/reserved rule namespace |
| 400 | Missing/duplicate tenant header, invalid scope, federated alerting request, ambiguous path or invalid management body |
| 404 / 405 | Path allowlist and supported HTTP method |
| 502 on a rule write | Mimir reachability or an invalid/oversized rule ownership index; the write was not forwarded |
| 413 | Request body limit |
| 503 | Initial policy cache synchronization and Kubernetes reader RBAC |
| 502 | Fixed upstream Service, DNS, network policy, path prefix and backend readiness |

For Loki tail/other long requests, reconnect with a fresh token when the token
expires or the configured request timeout ends.

## Tempo, Pyroscope and HTTP write gateways

The generic HTTP handler can also serve the scoped API surfaces documented under
[Tracing]({{< relref "/docs/tracing" >}}) and
[Profiling]({{< relref "/docs/profiling" >}}). Their examples preserve explicit
single-org limits and named query paths.

Separate instances can proxy opaque HTTP ingestion with different write verbs;
query grants must not become write grants by exposing ingestion routes on a
query-authorized deployment. The
[compatibility assessment]({{< relref "/docs/guides/tracing-profiling-compatibility" >}})
includes those optional values and the dedicated
[ServiceAccount OTLP gateway]({{< relref "/docs/tracing/otlp-proxy" >}}). The current metrics/logs TokenReview feature is not a read-proxy
authentication switch.
