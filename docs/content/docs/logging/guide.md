---
title: "Collect and query logs"
weight: 10
---

This guide collects Kubernetes container logs with Alloy or Vector, routes them
to a Loki storage org, and queries them through authorized read access. All
examples use `team-a-apps` as a namespace and `team-a` as the org. Run commands
from the repository root against your intended cluster.

## Choose where routing happens

```mermaid
flowchart LR
  Pods[Kubernetes container logs] --> Sender[Alloy or Vector]
  Label[Namespace org label mirror] -->|direct mode| Sender
  Sender -->|org header, direct mode| Loki[Loki]
  Sender -->|namespace stream label, proxy mode| Proxy[loki-proxy /push]
  Annotation[Namespace org annotation] --> Proxy
  Proxy -->|one batch per org| Loki
  Grafana[Grafana or API client] --> Read[read-proxy]
  Read --> Loki
```

| Choice | Resolves the org | Namespace metadata | Write destination |
| --- | --- | --- | --- |
| Direct | Trusted Alloy or Vector collector | Label `observe.addons.projectcapsule.dev/org` | Loki's `/loki/api/v1/push` |
| Proxy | `loki-proxy` | Annotation `observe.addons.projectcapsule.dev/org` | Proxy's `/push`, then Loki |

Org routing uses the platform-controlled Namespace annotation
`observe.addons.projectcapsule.dev/org`. Direct Alloy/Vector collection reads a
matching single-org Namespace label as discovery metadata. The proxy reads the
annotation and can also accept an annotation-only mapping. Keep discovery mirrors
equal to the annotation; multi-org rule targets are not ingestion mappings.
Both paths support multiple namespaces per org and multiple orgs in a central
collector. Configure only one active path for each collected stream to avoid
duplicate ingestion.

Direct mode removes the write proxy from the path. The collector becomes the
trusted org router and must read real Namespace metadata from the API. Application
log contents and Pod labels must not override that mapping. Proxy mode centralizes
the mapping and can optionally authenticate tenant-managed ServiceAccounts.
An `X-Scope-OrgID` header alone is a routing header; protect direct Loki access
and the shared collector endpoint with your platform's network/authentication
controls.

## 1. Prepare Loki and namespace metadata

Provide Loki with multi-tenancy enabled, a writable push endpoint, and enough
storage and ingestion capacity. The examples assume the gateway root is
`http://loki-gateway.monitoring.svc`. These charts do not install Loki or agents.

Apply [logging/namespace.yaml]({{< relurl "examples/logging/namespace.yaml" >}}):

{{< example file="logging/namespace.yaml" lang="yaml" >}}

```sh
kubectl apply -f docs/examples/logging/namespace.yaml
```

The platform must control org routing metadata. The example direct configs
accept Kubernetes label-style org IDs for the single-org discovery mirror.
If your backend IDs use a different format, design and validate an explicit
mapping rather than copying arbitrary log fields into the org header.

## 2. Install the proxy when using proxy mode

Adapt [logging/proxy.values.yaml]({{< relurl "examples/logging/proxy.values.yaml" >}}):

{{< example file="logging/proxy.values.yaml" lang="yaml" >}}

```sh
helm upgrade --install loki-proxy ./charts/loki-proxy \
  --namespace monitoring --create-namespace \
  --values docs/examples/logging/proxy.values.yaml \
  --set-string image.tag="${IMAGE_TAG:?set the built loki-proxy image tag}"
kubectl -n monitoring rollout status deployment/loki-proxy
```

The sender connects to **`http://loki-proxy.monitoring.svc:8080/push`**.
`config.backend.url` points to Loki's native **`/loki/api/v1/push`**.
There is no path rewrite inside the proxy. Bodies must be Snappy-compressed
Loki protobuf; the examples select the supported sender encoding explicitly.
Vector's `encoding.codec: json` formats each log line inside that protobuf and
does not make the HTTP request a JSON push.

This strict example has no fallback org, and only namespaces labelled
`observability.addons.projectcapsule.dev/enabled=true` are mapped. Collectors must
select the intended namespaces and retain their `namespace` stream label.
Unmapped data fails instead of being silently placed in a default tenant.

## 3. Choose a sender

- [Alloy]({{< relref "/docs/logging/alloy" >}}): Kubernetes API log collection,
  a single example Deployment, direct namespace-label routing or proxy routing,
  plus rotating-token configuration for a tenant writer.
- [Vector]({{< relref "/docs/logging/vector" >}}): node-local file collection,
  a DaemonSet with checkpoints and a disk buffer, direct namespace-label routing
  or proxy routing, plus executable routing tests.

For a central collector, use the trusted collector path. Optional
[ServiceAccount write authentication]({{< relref "/docs/guides/service-account-auth" >}})
allows one inherited org per identity. It cannot authorize a central multi-org
batch with a single tenant token. Use per-org sender identities or a separately
restricted trusted collector endpoint for that design.

## 4. Install read access

Create [trusted grants]({{< relref "/docs/guides/authorization" >}}) for the
`team-a` org, then install a separate
[Loki read proxy]({{< relref "/docs/guides/read-proxy/installation" >}}) using
`docs/examples/loki-read-proxy.values.yaml`. Set the real issuer, access-token
audience and Loki gateway URL. Only query routes are exposed by that example.

To use Grafana, provision a Loki datasource with the read-proxy root URL, a
server-side `X-Scope-OrgID: team-a` header, and `oauthPassThru: true`. Follow the
[Grafana guide]({{< relref "/docs/grafana/guide" >}}) for the complete setup.

## 5. Verify the entire path

Start a recognizable log producer:

```sh
kubectl -n team-a-apps run logs-check --image=busybox:1.37.0 --restart=Never \
  -- sh -c 'while true; do echo observability-log-check; sleep 5; done'
kubectl -n monitoring port-forward service/loki-read-proxy 18080:8080
```

In another terminal, query with a valid OIDC access token whose subject has the
`team-a` query grant:

```sh
curl --fail-with-body --get http://127.0.0.1:18080/loki/api/v1/query_range \
  --header "Authorization: Bearer ${ACCESS_TOKEN:?set your OIDC access token}" \
  --header 'X-Scope-OrgID: team-a' \
  --data-urlencode 'query={namespace="team-a-apps"} |= "observability-log-check"' \
  --data-urlencode 'since=10m' --data-urlencode 'limit=20'
```

Confirm recent entries appear in `team-a`. An administrator can check that the
marker did not appear in another org; separately verify that an ungranted user
gets HTTP 403 when requesting that org. Remove the test producer afterward:

```sh
kubectl -n team-a-apps delete pod logs-check
```

Keep platform logs in a mapped infrastructure namespace/org or in a separate
explicit platform pipeline. The strict examples intentionally omit unlabeled
namespaces rather than mixing unknown logs into tenant orgs.

## Troubleshoot and operate

| Symptom | Check |
| --- | --- |
| Proxy 404 | Use `/push`; `/loki/api/v1/push` is the upstream path |
| Proxy decode failure | Snappy/protobuf on the wire; plain JSON pushes are unsupported |
| Direct mode drops logs | Matching Namespace org label mirror, metadata permissions and org-ID validation |
| Proxy routing fails | Namespace stream label, enabled namespace selector and org annotation |
| Alloy misses or duplicates logs | Pod/log permissions, API connectivity, and one reader or configured clustering |
| Vector misses logs | Node-name environment, `/var/log` mount, node scheduling and checkpoint directory |
| Backpressure or old timestamps | Sender queue/buffer, proxy failures, Loki limits and storage health |
| Requests acknowledge but data is absent | Keep `acceptAll: false`, inspect backend error counters and query the actual org |
| Query gets 401/403 | OIDC audience/expiry, selected grants and the requested org |

Monitor collector delivery/dropped-log counters, buffer usage, the write proxy
and Loki itself in the infrastructure org. Configure retention and disk limits
for sender buffers as well as Loki storage. Metadata changes affect subsequently
observed events; queued logs keep the org assigned when they were collected.
No path here moves or deletes historical logs on an org change.

See [loki-proxy architecture]({{< relref "/docs/logging/loki-proxy/architecture" >}})
and [monitoring]({{< relref "/docs/guides/monitoring" >}}) for component details.

## Native OTLP senders

The [OTLP proxy]({{< relref "/docs/tracing/otlp-proxy" >}}) supports this signal
when its matching HTTP/gRPC upstream is configured. It authenticates a tenant
ServiceAccount and derives one org from the namespace annotation. Verify the backend's
native OTLP endpoint and enable it explicitly; this gateway does not convert
OTLP into Prometheus remote-write or Loki PushRequest batches.
