---
title: "Send logs with Vector"
weight: 30
---

Vector's `kubernetes_logs` source reads node-local container log files and enriches
events with Kubernetes metadata. Use a DaemonSet, one agent per Linux node, with
a read-only `/var/log` mount and a writable checkpoint/buffer directory. Prepare
the namespace metadata and Loki backend from the
[logging guide]({{< relref "/docs/logging/guide" >}}) first.

## Directly to Loki from a namespace label

This source exposes Namespace labels as discovery metadata. Keep a single-org
label mirror equal to the canonical org annotation, or use `loki-proxy` for an
annotation-only mapping. The direct example does not perform the proxy's
annotation lookup or ServiceAccount authorization.

[logging/vector-direct.yaml]({{< relurl "examples/logging/vector-direct.yaml" >}})
reads `.kubernetes.namespace_labels."observe.addons.projectcapsule.dev/org"`.
The remap transform overwrites the routing field from that metadata, validates
it and drops missing/invalid mappings. The sink's templated `tenant_id` groups
requests by the resolved org and sets `X-Scope-OrgID`.

{{< example file="logging/vector-direct.yaml" lang="yaml" >}}

`encoding.codec: json` preserves each event as a JSON log line. The sink's
`compression: snappy` selects protobuf for the HTTP push body. Only the explicit
namespace/Pod/container labels become Loki index labels; the example does not
turn every Kubernetes or application field into an index label.

Vector 0.61 requires the explicit
`dangerously_allow_unconfined_template_resolution: true` setting for these
fully dynamic tenant/label templates. Their values are supplied by Kubernetes
metadata, with the org additionally restricted by the remap transform. Keep that
validation and metadata boundary when adapting the configuration.

The source's Namespace metadata must remain separate from parsed application
JSON. Do not merge untrusted message fields over `.kubernetes` or the derived
`.tenant_id` before delivery. Missing and invalid org mappings intentionally
drop logs; monitor those drops and provision namespace labels before rollout.

## Through loki-proxy

[logging/vector-proxy.yaml]({{< relurl "examples/logging/vector-proxy.yaml" >}})
retains the namespace name as a stream label and leaves org resolution to the
proxy. It sets the Loki sink's **`path: /push`** explicitly, while the endpoint
contains only the proxy root. It sends Snappy/protobuf and omits `tenant_id`.

{{< example file="logging/vector-proxy.yaml" lang="yaml" >}}

The normal Loki sink health probe is disabled for this route because the proxy
does not implement Loki's readiness endpoint. Monitor the proxy's dedicated
health listener and real write/error counters instead. Configuration validation
does not establish backend delivery.

These are platform-owned multi-org collector examples. For token-authenticated
tenant collectors, use per-org identities and rotating credentials as described
in the [Alloy example]({{< relref "/docs/logging/alloy#tenant-serviceaccount-authentication" >}}).
An environment variable containing a token does not automatically reload a
rotating projected token file in Vector.

## Deploy Vector

The [example manifest]({{< relurl "examples/logging/vector.yaml" >}}) creates the
discovery ServiceAccount/RBAC and a Linux DaemonSet using
`timberio/vector:0.61.0-debian`. It supplies `VECTOR_SELF_NODE_NAME`, mounts node
logs and persists checkpoints/buffers under `/var/lib/observability-vector` on
each node. It runs with the host-log access needed by the source; adapt that
access to your cluster's security policy.

Choose **one** configuration:

```sh
kubectl create namespace monitoring --dry-run=client -o yaml | kubectl apply -f -
kubectl -n monitoring create configmap vector-logging \
  --from-file=vector.yaml=docs/examples/logging/vector-direct.yaml \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f docs/examples/logging/vector.yaml
kubectl -n monitoring rollout status daemonset/vector-logging
```

For proxy mode, select `vector-proxy.yaml` instead. Update the ConfigMap through
your deployment owner and restart the example DaemonSet after a config change:

```sh
kubectl -n monitoring rollout restart daemonset/vector-logging
```

Each sink has a 512 MiB disk buffer and blocks when full. That bounds the
configured buffer, not all files on the node. Monitor disk usage and ingestion
lag, size storage for outages, and keep checkpoints across agent replacement.
An org change does not rewrite events already assigned to a tenant in a buffer.

## Validate routing and verify delivery

The downloadable configurations contain Vector transform tests. Direct mode
checks two different orgs, missing and invalid namespace labels, and a conflicting
message/routing field. Proxy mode checks the preserved namespace label and
rejects missing namespace metadata. Run them with the pinned image:

```sh
task docs:examples
```

The task also validates the complete configs without Kubernetes discovery or
backend health checks. To verify a deployment, inspect the agents' logs and
delivery/buffer counters, then follow the
[log query check]({{< relref "/docs/logging/guide#5-verify-the-entire-path" >}}).

See upstream [namespace metadata](https://vector.dev/docs/reference/configuration/sources/kubernetes_logs/)
and [Loki sink configuration](https://vector.dev/docs/reference/configuration/sinks/loki/)
for other source fields and sink options.
