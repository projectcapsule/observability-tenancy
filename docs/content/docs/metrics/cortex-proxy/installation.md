---
aliases: ["/docs/cortex-proxy/installation/"]
title: "Installation"
weight: 10
---

Run commands from the repository root. You need a Kubernetes cluster, Helm,
a reachable Cortex or Mimir write endpoint, and a built image tag.

## Configure routing

Annotate each source namespace with its storage organisation and preserve the
namespace label in collector output:

```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: team-a-apps
  annotations:
    observe.addons.projectcapsule.dev/org: team-a
```

Create a values file containing the proxy `config`, including its fixed backend
URL. Use the complete [usage example]({{< relref "/docs/metrics/cortex-proxy/usage" >}})
and [configuration reference]({{< relref "/docs/guides/write-configuration" >}}).
Select fallback behaviour deliberately; protect routing metadata and the endpoint.
Optional [ServiceAccount authentication]({{< relref "/docs/guides/service-account-auth" >}})
requires TokenReview RBAC provided by the chart when enabled.

## Install with Helm

```sh
helm upgrade --install cortex-proxy ./charts/cortex-proxy \
  --namespace monitoring --create-namespace \
  --values /private/path/cortex-values.yaml \
  --set-string image.tag="${IMAGE_TAG:?select the built image tag}"
```

The chart installs the Deployment, ServiceAccount, Namespace reader RBAC and
Service. For local test images, load the selected image onto the test nodes and
set `image.pullPolicy=Never`. It does not install the backend or collectors.

## Verify

Wait for the Deployment to become Available, point the collector at the proxy
Service, and query the destination organisation through the read proxy. The
metrics payload must use the wire format described in the usage chapter.
Inspect outgoing error counters as well as HTTP acknowledgements: process
readiness alone does not verify backend delivery.
