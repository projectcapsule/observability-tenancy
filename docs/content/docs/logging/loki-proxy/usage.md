---
aliases: ["/docs/loki-proxy/usage/"]
title: "Usage"
weight: 30
---

For complete Alloy/Vector collection, routing and query examples, start with
the [logging guide]({{< relref "/docs/logging/guide" >}}).

Optional [ServiceAccount write authentication]({{< relref "/docs/guides/service-account-auth" >}}) verifies
collector tokens and scopes each selected writer to its namespace org.

`loki-proxy` splits a Loki push batch into storage orgs using namespace labels
on its streams. The label value identifies a Kubernetes namespace; the Namespace
annotation `observe.addons.projectcapsule.dev/org` supplies the org sent in
`X-Scope-OrgID`. Each destination receives its own protobuf batch.

A same-key Namespace label is a fallback when the annotation is absent. Ingestion
requires one resolved org; invalid/multi-org annotations and conflicting
label/annotation values are rejected. See the
[metadata contract]({{< relref "/docs/guides/namespace-association#label-and-annotation-compatibility" >}}).


Use it between trusted log collectors and Loki's write endpoint. It does not
authenticate OIDC users or authorize LogQL queries; use
[read-proxy]({{< relref "/docs/guides/read-proxy/usage" >}}) on the query path.

## Configure and run

Create the namespace mapping shown in
[logging setup]({{< relref "/docs/logging/guide#1-prepare-loki-and-namespace-metadata" >}}), and retain the namespace
label in outgoing log streams. Save `loki-proxy.yaml`:

```yaml
bind: 0.0.0.0:8080
backend:
  url: http://loki-gateway.monitoring.svc/loki/api/v1/push
tenant:
  labels: [namespace]
  setHeader: true
  header: X-Scope-OrgID
  labelRemove: false
  default: infrastructure
```

A stream labelled `namespace="team-a-apps"` is routed to `team-a` when that
namespace has the corresponding org annotation. Missing/unmapped namespace mappings fall
back to `infrastructure` in this example. Omit the default to reject them.

```sh
go build -o bin/loki-proxy ./cmd/loki-proxy
./bin/loki-proxy --config=loki-proxy.yaml
```

For a cluster deployment, put these settings under `config` in a values file and
install the local chart with an appropriate built image tag:

```sh
helm upgrade --install loki-proxy ./charts/loki-proxy \
  --namespace monitoring --create-namespace -f /path/to/loki-values.yaml
```

The process needs Kubernetes Namespace get/list/watch access and backend network
access. The chart installs reader RBAC. Full image and configuration settings
are in the [chart reference](https://github.com/peak-scale/observability-tenancy/blob/main/charts/loki-proxy/README.md) and
[shared ingestion configuration]({{< relref "/docs/guides/write-configuration" >}}).

## Send logs

Configure the collector to send **Snappy-compressed Loki protobuf PushRequest**
bodies to:

```text
http://loki-proxy.monitoring.svc:8080/push
```

Although Loki itself supports a JSON push API, this implementation decodes
protobuf after Snappy decompression. A plain JSON `curl` example is not a valid
test. Choose a collector/output mode that emits the supported wire format.
The configured backend URL controls the outgoing destination.

Protect the ingestion endpoint and routing metadata from untrusted writers.
The shared loader defaults `tenant.acceptAll` to true, so check outgoing-error
metrics as well as HTTP acknowledgements when verifying delivery.

## Verify and troubleshoot

The default listeners are HTTP ingestion on 8080, health/readiness on 10080,
and metrics on 8081. Inspect `loki_proxy_timeseries_requests_total` and
`loki_proxy_timeseries_request_errors_total` (these names are shared with the
metrics proxy, but count log-stream processing here). Query the resulting org
through the read proxy with a valid identity.

Decode failures usually mean an unsupported content encoding or body format.
Routing failures require checking stream namespace labels, the Namespace org
annotation or fallback label, selection and configured fallback. For upstream failures, verify the Loki push URL and
network/storage health. The input server accepts compressed bodies up to 8 MiB;
the decoded limit defaults to 32 MiB. More counters and limits are described in
[monitoring]({{< relref "/docs/guides/monitoring" >}}) and [configuration]({{< relref "/docs/guides/write-configuration" >}}).
