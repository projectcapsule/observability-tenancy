---
title: "Collect and query profiles"
weight: 30
---

Complete [Pyroscope installation]({{< relref "/docs/profiling/installation" >}})
first. This example uses a platform-owned Alloy deployment to scrape Go pprof
endpoints in `team-a-apps` and write to storage org `team-a`. The collector lives
in `monitoring`; tenant users must not be able to change its routing configuration.

## Enable the application's profiling endpoint

Expose the runtime's supported pprof endpoints on a dedicated, protected listener.
For Go applications this normally uses `net/http/pprof`; production applications
should control the listener and any optional block/mutex profiling rates.
Do not expose the profiling listener on a public application ingress.

The example discovery contract is:

```yaml
metadata:
  labels:
    app.kubernetes.io/name: example-application
  annotations:
    pyroscope.io/scrape: "true"
spec:
  containers:
    - name: application
      # Retain your real application image and configuration.
      ports:
        - name: profiles
          containerPort: 6060
```

This is a Pod-template fragment, not a complete workload manifest. Add it to the
application's deployment owner. Allow the collector to reach that port through
the workload's existing NetworkPolicy. Keep its ordinary application ingress
rules intact when adding profiling access.

Other runtimes can use their supported Pyroscope SDK or another compatible
collection mechanism. An OTel trace exporter does not automatically emit
continuous profiles. See [Pyroscope instrumentation](https://grafana.com/docs/pyroscope/latest/configure-client/).

## Map the namespace and deploy Alloy

The namespace uses the same
`observe.addons.projectcapsule.dev/org: team-a` mapping as the other
signals. Reuse the [namespace example]({{< relurl "examples/tracing/namespace.yaml" >}})
through the platform's namespace owner. No additional profile-specific org key
is needed.

[profiling/alloy.alloy]({{< relurl "examples/profiling/alloy.alloy" >}}) discovers
only `team-a-apps`, keeps opted-in Pods with the named `profiles` port and sends
profiles with an explicit endpoint header:

{{< example file="profiling/alloy.alloy" lang="hcl" >}}

Install its [ServiceAccount/RBAC and Deployment]({{< relurl "examples/profiling/alloy.yaml" >}}):

```sh
kubectl -n monitoring create configmap alloy-profiles-team-a \
  --from-file=config.alloy=docs/examples/profiling/alloy.alloy \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f docs/examples/profiling/alloy.yaml
kubectl -n monitoring rollout status deployment/alloy-profiles-team-a
```

This collector has namespaced Pod read permissions and runs as non-root. Its
Kubernetes token is for discovery, not backend write authentication. The backend
trusts this platform-owned pipeline and its fixed org header. Namespace org metadata
does not automatically reconfigure the pipeline; update its target namespace/header
together when the mapping changes.

Keep one active scraper for these exact targets, or configure deliberate
sharding/clustering before scaling replicas. Duplicate scrapers can double-count
profiles. Inspect the Alloy component's target view for scrape failures and use
[the scrape reference](https://grafana.com/docs/alloy/latest/reference/components/pyroscope/pyroscope.scrape/)
to choose profile types/paths suitable for your runtime.

## SDK push and authenticated ingestion

For direct SDK push, use Pyroscope's supported ingestion API and a writer
authentication policy. The generic HTTP proxy can be deployed separately with
`write-profiles` OIDC grants for `/ingest` and `/push.v1.PusherService/Push`.
That is an optional explicit-machine-grant model, not the selected self-service
ServiceAccount-label policy.

The [assessment]({{< relref "/docs/guides/tracing-profiling-compatibility" >}})
documents the remaining profile-ingestion route work to reuse TokenReview plus
namespace/account selectors. Neither the metrics nor Loki proxy can decode profile ingestion.
Do not configure an SDK to use their `/push` paths.

## Configure Grafana and verify

Merge [grafana-traces-profiles-datasources.yaml]({{< relurl "examples/grafana-traces-profiles-datasources.yaml" >}})
through the Grafana provisioning owner. Replace the numeric Grafana org ID and
storage org together. The Profiles datasource uses
`http://pyroscope-read-proxy.monitoring.svc:8080`, a server-side org header and
OAuth identity forwarding. Existing `query` grants and org-sync membership apply.
See [Grafana's Pyroscope configuration](https://grafana.com/docs/grafana/latest/datasources/pyroscope/configure/).

Generate CPU or memory activity in the application and allow time for collection
and export. Then forward the read proxy:

```sh
kubectl -n monitoring port-forward service/pyroscope-read-proxy 18080:8080
```

From another terminal, create a recent-time query and inspect available profile
types with a valid access token granting `query` on `team-a`:

```sh
python3 - <<'PY'
import json, time
end = int(time.time() * 1000)
with open("/tmp/profile-query.json", "w") as stream:
    json.dump({"start": end - 900000, "end": end}, stream)
PY
curl --fail-with-body http://127.0.0.1:18080/querier.v1.QuerierService/ProfileTypes \
  --header "Authorization: Bearer ${ACCESS_TOKEN:?set your OIDC access token}" \
  --header 'X-Scope-OrgID: team-a' \
  --header 'Content-Type: application/json' \
  --data-binary @/tmp/profile-query.json
```

In Grafana, select the Profiles datasource and the application's `service_name`.
Verify recent CPU/memory data and the expected namespace labels. Request another
ungranted org and verify the proxy returns 403. Also test that a tenant Pod cannot
query or ingest directly through backend Services.

The HTTP contract tests preserve binary Connect bodies, but native gRPC clients
and backend failure recovery require separate integration validation. Profiles
can contain function/file names and application labels; org isolation must be
enforced by the backend header/access layer, not by a dashboard filter.

## Operate and extend

Monitor scrape errors, failed profile pushes, dropped data, distributor/segment
writer availability, metastore quorum and PV usage, compaction backlog, object-store
errors and query latency in `infrastructure`. The example collector has ephemeral
local storage and does not promise persistent buffering across Pod replacement.

For eBPF profiling, deploy an explicitly reviewed node-scoped Alloy configuration
with the required host/process/kernel access. The pprof/logging Deployments in
these docs do not have those privileges. Configure per-org target selection and
writers before sharing a host profiler across tenant workloads; node placement
alone is not an org assignment.

For trace/profile correlation, instrument supported runtimes with the appropriate
span-profile integration and keep service naming consistent. A trace ID label by
itself does not guarantee profiles are span-linked. Verify the feature in the
selected language SDK and Grafana version before enabling correlation links.
