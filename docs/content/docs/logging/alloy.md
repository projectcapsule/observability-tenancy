---
title: "Send logs with Alloy"
weight: 20
---

These examples use Alloy's Kubernetes API reader. They need no host log mount
and can run as a single Deployment. For large clusters, consider node-local
collection or deliberate Alloy clustering to control API and kubelet load.
Prepare the namespace metadata and backend from the
[logging guide]({{< relref "/docs/logging/guide" >}}) first.

## Through loki-proxy

[logging/alloy-proxy.alloy]({{< relurl "examples/logging/alloy-proxy.alloy" >}})
retains Kubernetes namespace, Pod and container identity, selects namespaces
opted into the example, and sends to `/push`. It does not set a tenant header;
the proxy resolves the namespace label and splits the batch.

{{< example file="logging/alloy-proxy.alloy" lang="hcl" >}}

This uses namespace metadata attachment for selection. Use the pinned Alloy
version in the deployment example or a compatible newer release; older Alloy
versions may not support `attach_metadata.namespace`.

## Directly to Loki from a namespace label

This direct collector reads the Namespace's single-org label mirror. If the org
mapping exists only as an annotation, add a matching label or use `loki-proxy`.
The proxy supports annotation-first resolution with label fallback; this direct
discovery example reads labels. Keep any mirror equal to the annotation.

[logging/alloy-direct.alloy]({{< relurl "examples/logging/alloy-direct.alloy" >}})
reads the namespace's `observe.addons.projectcapsule.dev/org` label using
`attach_metadata.namespace`. Relabeling copies it to a temporary stream label,
drops missing/invalid orgs, and `stage.tenant` assigns each entry's org. The
temporary org label is removed before writing; Alloy groups the outgoing
requests by tenant.

{{< example file="logging/alloy-direct.alloy" lang="hcl" >}}

The org comes from a Namespace object, not a Pod label or the log message. No
static `endpoint.tenant_id` or user-supplied org header is needed. Namespace
get/list/watch permission is required in addition to Pod discovery and log reads.

## Deploy Alloy

The [example manifest]({{< relurl "examples/logging/alloy.yaml" >}}) installs a
ServiceAccount, read-only discovery/log RBAC and a single Alloy Deployment in
`monitoring`. It uses `grafana/alloy:v1.21.2`. Keep one instance for these exact
configs; adding replicas without clustering starts duplicate API log readers.

Create the namespace and choose **one** configuration:

```sh
kubectl create namespace monitoring --dry-run=client -o yaml | kubectl apply -f -
kubectl -n monitoring create configmap alloy-logging \
  --from-file=config.alloy=docs/examples/logging/alloy-proxy.alloy \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f docs/examples/logging/alloy.yaml
kubectl -n monitoring rollout status deployment/alloy-logging
```

For direct mode, select `alloy-direct.alloy` in `--from-file` instead and ensure
Loki is reachable. After updating an existing ConfigMap, reload Alloy through
your normal configuration management or restart the example Deployment:

```sh
kubectl -n monitoring rollout restart deployment/alloy-logging
```

These are collection examples, not a highly available buffering topology. The
example storage is an `emptyDir`; Pod replacement clears it. Set durable storage
and an appropriate retry/buffering policy for your delivery requirements.

## Tenant ServiceAccount authentication

For a tenant-managed proxy sender, follow the
[writer authentication guide]({{< relref "/docs/guides/service-account-auth" >}}).
Run it under the selected, labelled ServiceAccount in that tenant's mapped
namespace; discover only that tenant's namespaces. Mount the projected token
directory from that guide, without `subPath`, and change the write endpoint to:

```hcl
loki.write "proxy" {
  endpoint {
    url = "http://loki-proxy.monitoring.svc:8080/push"
    authorization {
      type             = "Bearer"
      credentials_file = "/var/run/secrets/observability-write/token"
    }
  }
}
```

Keep the stream namespace label: authentication checks the resolved destination
and does not assign an org to unlabeled data. Alloy's HTTP client reads the
credentials file for requests, allowing projected-token rotation. A single
identity cannot submit streams for several orgs. The cluster-wide example RBAC
is intended for a platform-owned collector; grant tenant senders only their
required discovery/log reads through your platform's RBAC.

## Validate and verify

`task docs:examples` validates the downloadable Alloy configurations with the
pinned container image. This parses configuration without accessing Kubernetes
or Loki. For a live check, inspect `deployment/alloy-logging` logs and follow the
[end-to-end log query]({{< relref "/docs/logging/guide#5-verify-the-entire-path" >}}).
Monitor Alloy's write failures and dropped entries as well as Loki ingestion.

The upstream references describe
[Kubernetes discovery](https://grafana.com/docs/alloy/latest/reference/components/discovery/discovery.kubernetes/),
[API log collection](https://grafana.com/docs/alloy/latest/reference/components/loki/loki.source.kubernetes/),
and the [tenant stage](https://grafana.com/docs/alloy/latest/reference/components/loki/loki.process/#stagetenant).
