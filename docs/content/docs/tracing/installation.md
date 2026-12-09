---
title: "Installation"
weight: 10
---

This is a new distributed installation using `tempo-distributed` **3.27.0** and
Tempo **3.1.1**. Values and names below are tied to that pair and the release name
`tempo` in `monitoring`. Adapt them through your deployment owner before use.
The repository supplies configuration examples, not a Tempo controller/chart.

## Prepare dependencies and capacity

You need Kubernetes 1.33+ for the example's per-component anti-affinity, three
eligible nodes, an enforcing NetworkPolicy CNI, a default/selected StorageClass,
an S3-compatible trace bucket and an existing Kafka-compatible cluster.
Provision TLS trust, storage credentials and Kafka authentication separately.
[Tempo 3 requires Kafka](https://grafana.com/docs/tempo/latest/set-up-for-tracing/setup-tempo/deploy/).

The example uses:

| Dependency | Example |
| --- | --- |
| Kafka TLS bootstrap | `observability-kafka-kafka-bootstrap.kafka.svc:9093` |
| Dedicated topic | `tempo-traces`, 3 partitions, replication factor 3 |
| Object store | TLS endpoint `s3.storage.example:443`, bucket `tempo` |
| Kafka auth Secret in `monitoring` | `tempo-kafka-auth`, keys `username` and `password` |
| Broker CA Secret in `monitoring` | `tempo-kafka-ca`, key `ca.crt` |
| Bucket credentials Secret in `monitoring` | `tempo-object-store`, env keys below |

Grant the Kafka identity the necessary produce/consume/describe and consumer-group
permissions for this deployment. Secrets cannot be referenced across namespaces;
deliver the Kafka credentials/CA into `monitoring` through your secret manager.
Use least-privilege bucket credentials for Tempo's bucket. An existing shared
Kafka cluster still needs a dedicated topic and explicit capacity/quota planning.

For Strimzi with the current `kafka.strimzi.io/v1` API, adapt
[tracing/kafka-topic.yaml]({{< relurl "examples/tracing/kafka-topic.yaml" >}}):

{{< example file="tracing/kafka-topic.yaml" lang="yaml" >}}

```sh
kubectl apply -f docs/examples/tracing/kafka-topic.yaml
kubectl -n kafka wait kafkatopic/tempo-traces --for=condition=Ready --timeout=5m
```

Use the API version served by your installed Strimzi operator. Verify the real
broker topic partition count: the example's block-builder and live-store replica
counts must match its three partitions. Review these pinned chart constraints
again when upgrading or changing partitions.

The topic example caps retention at six hours or 10 GiB **per partition**,
whichever is reached first. Three partitions therefore allow approximately
30 GiB logical data, roughly 90 GiB across three Kafka replicas before overhead.
Replicated PV storage multiplies physical consumption again. These are example
limits, not a guarantee that unread data survives a six-hour outage: a byte limit
can expire it sooner. Size from measured ingest rate, recovery lag and disk headroom,
and alert before either consumer lag or broker storage reaches its limit.
The topic settings follow [Strimzi topic management](https://strimzi.io/docs/operators/1.3.0/deploying).

## Configure secrets and install Tempo

Create `monitoring` and the three Secrets above using your secret manager. A
private environment file for `tempo-object-store` contains `S3_ACCESS_KEY_ID`
and `S3_SECRET_ACCESS_KEY`; real values stay outside Git:

```sh
kubectl create namespace monitoring --dry-run=client -o yaml | kubectl apply -f -
kubectl -n monitoring create secret generic tempo-object-store \
  --from-env-file=/private/path/tempo-object-store.env \
  --dry-run=client -o yaml | kubectl apply -f -
```

Adapt [tracing/tempo.values.yaml]({{< relurl "examples/tracing/tempo.values.yaml" >}})
with real endpoints, bucket names, resources and storage settings. It enables
multi-tenancy and OTLP, disables the unauthenticated gateway, uses Secret-backed
credentials, and gives the live stores 20 GiB PVCs each.

{{< example file="tracing/tempo.values.yaml" lang="yaml" >}}

Apply backend isolation before making receivers available, then install:

```sh
kubectl apply -f docs/examples/tracing/backend.networkpolicy.yaml
helm upgrade --install tempo tempo-distributed \
  --repo https://grafana-community.github.io/helm-charts \
  --version 3.27.0 --namespace monitoring \
  --values docs/examples/tracing/tempo.values.yaml \
  --wait --timeout 20m
```

The policy trusts Pods in `monitoring`. Tenant users must not be able to create
or modify workloads there. If your collectors/proxies use other platform
namespaces, adapt the allowed sources explicitly. Check network reachability
from an untrusted tenant namespace as part of rollout acceptance.

The pinned chart has a **single-replica backend-scheduler**. Multiple replicas of
request-path components, Kafka replication and Kubernetes restarts do not make
every component continuously available. Test scheduler restart behavior,
partition-owner recovery and object-store outages against your availability
requirements. The sample is a distributed configuration, not a complete sizing
or disaster-recovery plan. Set resource budgets and backend retention explicitly.

Environment-backed bucket credentials require Pod rollout to refresh the process
environment after Secret rotation. Never disable TLS verification to conceal a
missing private CA; mount the intended trust configuration instead.

## Install authorized query access

Apply the shared [authorization grants]({{< relref "/docs/guides/authorization" >}})
and adapt [tempo-read-proxy.values.yaml]({{< relurl "examples/tracing/tempo-read-proxy.values.yaml" >}})
for your real OIDC issuer/audience. The upstream is the **query frontend**, not
the OTLP distributor. The example permits one org per request and only query
paths; backend admin, readiness and ingest APIs are not exposed.

```sh
helm upgrade --install tempo-read-proxy ./charts/read-proxy \
  --namespace monitoring \
  --values docs/examples/tracing/tempo-read-proxy.values.yaml \
  --set-string image.tag="${READ_PROXY_IMAGE_TAG:?set the built image tag}"
```

Use the [collection/query guide]({{< relref "/docs/tracing/guide" >}}) to send a
test trace and provision Grafana. If tenant writers must authenticate using the
existing ServiceAccount label policy, review the
[required gateway work]({{< relref "/docs/guides/tracing-profiling-compatibility" >}})
before exposing ingestion. Do not point OTLP senders at the metrics/logs proxies.

For tenant-managed SDKs or collectors, install the dedicated
[OTLP proxy]({{< relref "/docs/tracing/otlp-proxy/installation" >}}) before exposing
OTLP ingestion. It supports the namespace/ServiceAccount policy for both HTTP and
native gRPC; the platform-owned fixed-org collector remains a separate option.
