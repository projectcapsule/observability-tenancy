---
title: "Installation"
weight: 10
---

This new installation uses the upstream `pyroscope` Helm chart **2.4.3** and
Pyroscope **2.4.3**, with v2 storage and microservices enabled. It is not an
in-place migration recipe for a v1 storage deployment. Follow the upstream
migration procedure if data already exists in a different architecture.

## Prepare the backend

Provide Kubernetes 1.33+, three eligible nodes, sufficient CPU/memory, an enforcing
NetworkPolicy CNI, persistent volumes for three metastore members and an object-store bucket.
The example uses a TLS S3 endpoint and a `pyroscope` bucket. Configure access
credentials, CA trust, bucket lifecycle and backend retention through your
deployment owner. The pinned distributed v2 topology does not require the Kafka
topic used by Tempo.

Create the platform namespace and a Secret from a private environment file
containing `S3_ACCESS_KEY_ID` and `S3_SECRET_ACCESS_KEY`:

```sh
kubectl create namespace monitoring --dry-run=client -o yaml | kubectl apply -f -
kubectl -n monitoring create secret generic pyroscope-object-store \
  --from-env-file=/private/path/pyroscope-object-store.env \
  --dry-run=client -o yaml | kubectl apply -f -
```

Use bucket-specific credentials and keep the file outside Git. Environment-based
credentials require a process/Pod rollout after rotation; roll metastore members
without losing quorum. Add private CA trust explicitly when needed.

## Install distributed Pyroscope

Adapt [profiling/pyroscope.values.yaml]({{< relurl "examples/profiling/pyroscope.values.yaml" >}}):

{{< example file="profiling/pyroscope.values.yaml" lang="yaml" >}}

The values enable multi-tenancy, select v2 storage, use three persistent metastore
members and multiple request-path components, and disable bundled Alloy/Agent
collection. This avoids an automatically installed collector writing into an
unmapped/default org. The later per-org collector is configured separately.

Review resource requests/limits and storage class before installation. The three
20 GiB metastore PVCs represent 60 GiB logical storage; PV replication adds its own
physical-storage cost. Object storage holds the profiles separately. Pod placement
must spread quorum members across failure domains; replica count alone is not an
availability test. See [Pyroscope deployment modes](https://grafana.com/docs/pyroscope/latest/reference-pyroscope-v2-architecture/deployment-modes/).

Apply backend isolation before opening ingestion, then install:

```sh
kubectl apply -f docs/examples/profiling/backend.networkpolicy.yaml
helm upgrade --install pyroscope pyroscope \
  --repo https://grafana.github.io/helm-charts \
  --version 2.4.3 --namespace monitoring \
  --values docs/examples/profiling/pyroscope.values.yaml \
  --wait --timeout 20m
```

The policy selects the `pyroscope` release's Pods and trusts only `monitoring`.
Keep tenant users out of that namespace. Adapt allowed sources if platform
collectors/proxies live elsewhere, and verify enforcement from tenant Pods.
The example does not expose the backend's own ingress publicly.

The relevant Services are:

| Service | Purpose |
| --- | --- |
| `pyroscope-distributor:4040` | Profile ingestion from trusted writers or an ingest gateway |
| `pyroscope-query-frontend:4040` | HTTP/Connect queries through the read proxy |
| Metastore/memberlist/internal Services | Backend component communication; not tenant-facing APIs |

Check [upstream chart values](https://github.com/grafana/pyroscope/tree/main/operations/pyroscope/helm/pyroscope)
when upgrading. Fresh-install values, component names and persistence behavior
must be rechecked against the selected chart version.

## Install authorized profile queries

Use the existing [authorization contract]({{< relref "/docs/guides/authorization" >}})
and adapt [pyroscope-read-proxy.values.yaml]({{< relurl "examples/profiling/pyroscope-read-proxy.values.yaml" >}})
for the real issuer/audience. The query frontend is the upstream, and one org per
request is permitted.

```sh
helm upgrade --install pyroscope-read-proxy ./charts/read-proxy \
  --namespace monitoring \
  --values docs/examples/profiling/pyroscope-read-proxy.values.yaml \
  --set-string image.tag="${READ_PROXY_IMAGE_TAG:?set the built image tag}"
```

The explicit RPC allowlist supports the documented HTTP query surface. It does
not turn the proxy into a native gRPC server or expose arbitrary backend APIs.
If a future datasource version needs another query method, review that method's
scope and extend the allowlist explicitly.

Continue with [profile collection and verification]({{< relref "/docs/profiling/guide" >}}).
For tenant-managed SDK pushes, read the
[write-policy assessment]({{< relref "/docs/guides/tracing-profiling-compatibility" >}})
before exposing ingestion. Direct backend access with a caller-chosen org header
does not authenticate a writer.
