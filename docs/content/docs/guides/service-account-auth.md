---
title: "ServiceAccount authentication for writes"
weight: 30
---

Both `cortex-proxy` and `loki-proxy` can authenticate tenant-managed Kubernetes
ServiceAccounts. The feature is off by default. When enabled, every `POST /push`
requires a valid bearer token and an eligible account.

Eligibility uses two selectors:

1. The account's namespace must match the proxy's existing `config.selector`.
2. The account must match `config.serviceAccountAuth.serviceAccountSelector`.

The account inherits the org mapped to its namespace. Tenant users can create
and label their own accounts without a per-account Role or RoleBinding for the
proxy. They still need their ordinary Kubernetes permissions to manage accounts
and request tokens in their own namespace.

## Configure the selectors

For either ingestion Helm chart, reuse the platform's namespace selection and
choose an opt-in label for accounts:

```yaml
config:
  selector:
    matchLabels:
      observability.addons.projectcapsule.dev/enabled: "true"
  serviceAccountAuth:
    enabled: true
    audience: observability-write
    serviceAccountSelector: observability.addons.projectcapsule.dev/write=true
  tenant:
    labels: [namespace]
    setHeader: true
    header: X-Scope-OrgID
```

`serviceAccountSelector` supports Kubernetes label selector expressions and must
be nonempty when authentication is enabled. An empty `config.selector` retains
its existing meaning of selecting all namespaces; the account selector and org
mapping checks still apply.

Equivalent authentication flags are:

```text
--service-account-auth=true
--service-account-audience=observability-write
--service-account-selector=observability.addons.projectcapsule.dev/write=true
```

Only explicitly supplied flags override YAML. Namespace selection continues to
use `config.selector`; it is shared with namespace-based routing rather than
configured a second time for authentication.

The Helm chart grants the proxy permission to create TokenReviews and get
ServiceAccounts, alongside its existing Namespace reader permissions. It does
not need SubjectAccessReview access. If `rbac.enabled` is false, provide the
proxy's API permissions separately.

## Platform namespace mapping

The platform controls namespace labels and org mapping, for example:

```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: team-a-workloads
  labels:
    observability.addons.projectcapsule.dev/enabled: "true"
  annotations:
    observe.addons.projectcapsule.dev/org: team-a
```

This is the existing namespace-to-org mapping used for ingestion. If
`tenant.setNamespaceAsDefault` is enabled, the namespace name can supply the org
when neither org annotation nor same-key fallback label is present. A static `tenant.prefix` is applied to the
inherited org too.

An unmapped namespace grants no write access. In particular, `tenant.default`
does not grant an account the fallback org. Account labels and annotations
cannot choose another org; inbound tenant headers cannot expand the inherited
scope. Namespace selection and mapping metadata must remain under platform
control.

The namespace's `observe.addons.projectcapsule.dev/org` annotation
must contain exactly one org. An explicitly empty or multi-org value denies
writer authorization even when namespace-name fallback is enabled. The same key
registers the default rule destination; a second org key is not required.

The same-key Namespace label is supported when the annotation is absent. When
both exist, ingestion requires their single-org values to agree. A multi-org
annotation cannot select the label as a write fallback. Account and namespace
selectors still inspect **labels**, so an annotation under the `write` or
`enabled` key does not opt a writer in.


## Tenant-managed accounts

In an eligible namespace, a tenant user creates an account with the opt-in label:

```yaml
apiVersion: v1
kind: ServiceAccount
metadata:
  name: tenant-writer
  namespace: team-a-workloads
  labels:
    observability.addons.projectcapsule.dev/write: "true"
```

Apply [the account example]({{< relurl "examples/write-serviceaccount-authorization.yaml" >}}):

```sh
kubectl apply -f docs/examples/write-serviceaccount-authorization.yaml
```

Every matching account can authenticate and write to `team-a`. Multiple
namespaces mapped to `team-a` can contribute to the same batch. A request
containing another org is rejected entirely before any backend request starts.
An account has one inherited org. Shared collectors sending several orgs need
per-org writer identities or a separate trusted collector endpoint.

Authentication checks the destinations produced by the existing payload routing;
it does not automatically route unlabelled data to the account's org. In the
example configuration, metric series or Loki streams must carry a `namespace`
label identifying a mapped namespace. Data without that label follows the
existing `tenant.default` behavior and is rejected if the resulting org is
outside the account's scope. The account's own namespace must still have an org
mapping; `tenant.default` never supplies its authorization scope.

## Audience-bound tokens

The proxy uses Kubernetes
[TokenReview](https://kubernetes.io/docs/reference/kubernetes-api/authentication-resources/token-review-v1/)
to validate the token, audience and ServiceAccount identity. It also checks the
live account UID, labels and namespace selection on every push.

For a short manual check:

```sh
kubectl -n team-a-workloads create token tenant-writer --audience=observability-write --duration=10m
```

For a collector Pod, project a rotating token:

```yaml
spec:
  serviceAccountName: tenant-writer
  containers:
    - name: collector
      volumeMounts:
        - name: observability-write-token
          mountPath: /var/run/secrets/observability-write
          readOnly: true
  volumes:
    - name: observability-write-token
      projected:
        sources:
          - serviceAccountToken:
              audience: observability-write
              expirationSeconds: 3600
              path: token
```

Configure the collector to read and reload that file for its
`Authorization: Bearer <token>` header. The existing Snappy/protobuf payload and
`/push` endpoint stay the same. Ordinary API-server-audience tokens do not
satisfy the dedicated audience. See Kubernetes'
[projected token guide](https://kubernetes.io/docs/tasks/configure-pod-container/configure-service-account/#serviceaccount-token-volume-projection).

The bearer token is never forwarded to Mimir or Loki. Upstream `backend.auth`
credentials remain separate. Health endpoints remain accessible without a
client token.

## Revocation and responses

Removing the account label or removing the namespace from selection revokes
access on subsequent checks. Namespace mapping changes update the permitted
org. Deleting/recreating the account invalidates the previous UID/token.
The proxy uses live API lookups, so a stale routing cache cannot keep a removed
account or namespace eligible.

| Response | Meaning |
| --- | --- |
| 401 with a Bearer challenge | Missing, invalid, expired, revoked, wrong-audience or non-ServiceAccount token; account UID no longer matches |
| 403 | Account or namespace does not match, namespace has no org, or a destination lies outside the inherited org |
| 503 | Kubernetes verification/lookup failed, timed out, or the proxy lacks API permissions |

Failures are returned even with `tenant.acceptAll: true`. Rejected batches do
not create org-labelled ingestion counters. Authentication outcomes are exposed
through `cortex_proxy_write_auth_decisions_total` and
`loki_proxy_write_auth_decisions_total` with `allowed`, `unauthenticated`,
`forbidden` and `unavailable` outcomes.

Each push performs one TokenReview and live ServiceAccount/Namespace reads
within the existing batch timeout. The proxy keeps no local token or eligibility
cache. Prepare tokens and account labels before enabling authentication on an
existing endpoint. Disabling the switch restores the trusted-collector mode.

## Validate changes

```sh
go test -race ./internal/... ./cmd/...
```

The integration test uses a separate local Kind cluster and proves that a tenant
user can create an account/token without org write grants. It covers label
revocation, cross-org denial, wrong audiences and account deletion:

```sh
task tools:kind
test_kubeconfig="$(mktemp)"
test_cluster_name="observability-write-auth-$(date +%s)"
cleanup_write_auth_test() {
  bin/kind delete cluster --name "$test_cluster_name" --kubeconfig "$test_kubeconfig"
  rm -f "$test_kubeconfig"
}
trap cleanup_write_auth_test EXIT
bin/kind create cluster --name "$test_cluster_name" --image kindest/node:v1.37.0 --kubeconfig "$test_kubeconfig"
WRITE_PROXY_AUTH_TEST_KUBECONFIG="$test_kubeconfig" go test ./internal/writeauth -run TestKubernetesServiceAccountAuthenticationAndNamespaceScope -count=1 -v
```

The test refuses an unrelated context or remote API and never falls back to the
user's default kubeconfig.

The dedicated [OTLP proxy]({{< relref "/docs/tracing/otlp-proxy/installation" >}})
uses this policy for HTTP/native gRPC exports, always requires authentication and
an explicit Namespace org mapping (annotation or same-key fallback label),
and exposes its own dedicated chart/flags.
