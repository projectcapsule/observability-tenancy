---
title: "Installation"
weight: 10
---

Install an OTLP-capable backend first, for example the
[Tempo installation]({{< relref "/docs/tracing/installation" >}}). This chart installs
only the authenticated gateway. Build/publish `cmd/otlp-proxy` from this checkout
and choose that image tag; the new component is not available in older releases.

## Install the shared gateway

Adapt [otlp-proxy.values.yaml]({{< relurl "examples/otlp/otlp-proxy.values.yaml" >}}):

{{< example file="otlp/otlp-proxy.values.yaml" lang="yaml" >}}

```sh
helm upgrade --install otlp-proxy ./charts/otlp-proxy \
  --namespace monitoring --create-namespace \
  --values docs/examples/otlp/otlp-proxy.values.yaml \
  --set-string image.tag="${OTLP_PROXY_IMAGE_TAG:?set the built image tag}" \
  --wait --timeout 5m
kubectl apply -f docs/examples/otlp/gateway.networkpolicy.yaml
```

The example enables traces over HTTP and gRPC. Other signal/transport pairs are
disabled until their upstream URLs are supplied. For metrics or logs, configure
the actual backend's native OTLP endpoint and verify its version's support.
The chart rejects an installation with no upstreams.

Each replica needs permission to create TokenReviews and get Namespaces and
ServiceAccounts. The chart grants exactly those operations. With `rbac.create=false`,
provide them separately; no Secret reads, SubjectAccessReviews or account writes
are needed. The proxy's mounted Kubernetes API token is independent of the
`observability-write` audience required from senders.

The namespace selector and account selector use Kubernetes label expressions.
The account selector must be nonempty and authentication is always required.
An empty namespace selector permits all explicitly mapped namespaces; it does
not permit unlabelled accounts or unmapped namespaces.

## Protect the backend and credentials

The gateway belongs in the trusted platform namespace. Keep the backend isolation
policies from its installation guide: tenant Pods may reach the gateway, while
only trusted platform components may reach backend ingestion/query Services.
The example gateway policy allows OTLP from selected namespaces and metrics from
`monitoring`; adapt it with the release name and real collector namespaces.
Verify these policies with an enforcing CNI before exposing the service.

For TLS on the gateway, set `tls.secretName` to a Secret in `monitoring` containing
`tls.crt` and `tls.key`; configure sender CA trust and the matching service DNS name.
Both Service ports then use TLS. Alternatively, terminate TLS at an ingress/Gateway
that preserves native gRPC HTTP/2 to this listener. Configure that route's backend
protocol explicitly. The minimal example uses cleartext cluster-local endpoints.

For a private upstream CA, set `upstreams.caSecretName` to a Secret with `ca.crt`.
HTTPS upstreams always verify certificates; no insecure verification flag is
provided. Secret files are mounted read-only without subPath, but process startup
loads certificates and CA pools, so rotation requires a rolling restart.

## Register a namespace and sender

The platform chooses the namespace's org. Tenant users may create the labelled
account in that namespace:

{{< example file="otlp/sender-identity.yaml" lang="yaml" >}}

```sh
kubectl apply -f docs/examples/otlp/sender-identity.yaml
```

Set `observe.addons.projectcapsule.dev/org` on the Namespace annotation, or retain
the same-key single-org label for compatibility. The annotation takes precedence;
empty, invalid or multi-org values cannot fall back to a label. Matching label and
annotation values are accepted, while conflicting values deny ingestion.

In Capsule installations, enforce the org metadata through platform policy. The
[association guide]({{< relref "/docs/guides/namespace-association" >}}) documents both
supported forms and the upgrade steps. Namespace/account selection still uses
labels under `observability.addons.projectcapsule.dev/`; an annotation on the
account does not satisfy its opt-in label selector. Account/Pod org metadata does
not choose the destination.

Continue with [Alloy and SDK usage]({{< relref "/docs/tracing/otlp-proxy/usage" >}}).
