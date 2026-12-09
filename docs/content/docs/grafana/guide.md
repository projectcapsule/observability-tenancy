---
title: "Organizations, datasources and dashboards"
weight: 10
---

This guide connects Grafana login, Kubernetes access grants and tenant-aware
Metrics/Logs/Alertmanager datasources. It assumes storage and ingestion are ready;
start with [Metrics]({{< relref "/docs/metrics/guide" >}}) and
[Logging]({{< relref "/docs/logging/guide" >}}) when needed.

## Architecture and prerequisites

```mermaid
flowchart LR
  Grants[Trusted Kubernetes grants] --> Sync[grafana-org-sync]
  Sync --> OAuth[Grafana Generic OAuth settings]
  IdP[Identity provider] --> OAuth
  OAuth --> User[Grafana user and org membership]
  User --> DS[Org-scoped datasources]
  DS -->|access token and storage org header| Read[read-proxy]
  Grants --> Read
  Read --> Backend[Metrics, logs and Alertmanager]
  Provisioner[Deployment tooling] --> Assets[Organizations, datasources, dashboards]
```

Provide Grafana, an OIDC/OAuth provider and separate read-proxy instances for
metrics and logs. If using `grafana-org-sync`, Grafana must expose the Generic
OAuth **SSO Settings API** and allow Basic authentication for a server-admin
identity. Check API availability for your Grafana edition/version before
choosing this controller; an org-scoped service-account token cannot replace
those credentials.

Org-sync reconciles OAuth mappings. Your Grafana/operator/GitOps tooling creates
orgs, datasources and dashboards. The read proxy independently authorizes each
backend request against current observed grants.

## 1. Provision matching organizations

Create Grafana organisations using your existing provisioning owner. The
**Grafana org name must equal the storage org ID**, for example `team-a`.
Grafana's numeric ID is a separate identifier; discover it from Grafana and use
it in datasource provisioning. The number is never the storage tenant header.

Create separate `infrastructure` and tenant orgs as required. Org-sync looks up
existing names and reports unresolved names; it does not create missing orgs.

## 2. Define access once in Kubernetes

Adapt [authorization.yaml]({{< relurl "examples/authorization.yaml" >}}) in a
platform-owned namespace. A typical selected RoleBinding grants a group this
virtual org permission:

```yaml
rules:
  - apiGroups: [observability.projectcapsule.dev]
    resources: [organizations]
    resourceNames: [team-a]
    verbs: [query, grafana-editor]
```

Apply the complete manifest, then configure both org-sync and read proxies to
watch the same trusted namespaces/bindings. Use finite `resourceNames`; wildcard
and empty org lists do not grant access. See the
[authorization contract]({{< relref "/docs/guides/authorization" >}}) for the
selectors and full example.

| Intended user | Verbs | Grafana role |
| --- | --- | --- |
| Reader | `query, grafana-viewer` | Viewer |
| Operator | `query, grafana-editor` | Editor |
| Org owner | `query, grafana-admin` | Org Admin |

Default identity matching uses the `sub` and `groups` claims with `oidc:`
prefixes. Match RoleBinding subjects to those exact values. Keep any custom
claim/prefix changes aligned across org-sync and read proxies.

## 3. Configure OAuth and install org-sync

Register the Grafana client with its actual `/login/generic_oauth` callback.
The access token forwarded to the read proxies must contain their issuer,
audience and identity claims. Grafana UI login success alone does not prove that
the forwarded token has the right audience for backend queries.

Prepare a private complete `provider.yaml` and server-admin `credentials.json`
using the [org-sync usage instructions]({{< relref "/docs/grafana/grafana-org-sync/usage#provide-the-two-configuration-files" >}}).
Create the mounted Secrets:

```sh
kubectl -n monitoring create secret generic grafana-org-sync-credentials \
  --from-file=credentials.json=/private/path/credentials.json \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl -n monitoring create secret generic grafana-org-sync-provider \
  --from-file=provider.yaml=/private/path/provider.yaml \
  --dry-run=client -o yaml | kubectl apply -f -
helm upgrade --install grafana-org-sync ./charts/grafana-org-sync \
  --namespace monitoring \
  --values docs/examples/grafana-org-sync.values.yaml \
  --set-string image.tag="${IMAGE_TAG:?set the built org-sync image tag}"
```

The default chart mode installs support RBAC and prints sidecar configuration in
Helm NOTES. **It does not create a Deployment.** Use the complete
[Grafana chart sidecar installation]({{< relref "/docs/grafana/grafana-org-sync/installation#install-as-a-sidecar-with-the-grafana-helm-chart" >}})
and [Grafana values overlay]({{< relurl "examples/grafana-with-org-sync.values.yaml" >}})
to add `extraContainers` and `extraContainerVolumes` to the Grafana chart itself.
The Pod runs both containers and uses the example's `grafana` ServiceAccount.
All writers for the same provider use one shared Lease. Alternatively, follow the component's
[standalone installation]({{< relref "/docs/grafana/grafana-org-sync/installation" >}}).

The provider file is authoritative. Include all desired provider settings and
secrets; manual UI changes will be reconciled. Use directory mounts without
`subPath` to allow rotation.

## 4. Install the read proxies and datasources

Deploy the metrics/logs instances from the
[read-proxy installation chapter]({{< relref "/docs/guides/read-proxy/installation" >}}).
Set the real issuer, audience, root backend URLs and trusted grant selectors.
For Mimir alerting, enable the management extension from the example values.

Adapt [grafana-datasources.yaml]({{< relurl "examples/grafana-datasources.yaml" >}})
and install it through your Grafana provisioning owner. It is a Grafana
provisioning file, not a Kubernetes resource. Replace every `orgId: 2` with the
actual numeric Grafana org ID, and every `team-a` header value with that org's
storage ID.

| Datasource | Example URL | Purpose |
| --- | --- | --- |
| Metrics | `http://mimir-read-proxy.monitoring.svc:8080/prometheus` | PromQL and Mimir data source-managed rules |
| Logs | `http://loki-read-proxy.monitoring.svc:8080` | LogQL |
| Alertmanager | `http://mimir-read-proxy.monitoring.svc:8080/alertmanager` | Org notifications and silences |

Each datasource uses `access: proxy`, `oauthPassThru: true`, and a server-side
org header in `secureJsonData`. Grafana forwards the interactive user's OAuth
access token; the read proxy verifies it and authorizes the selected org. A
datasource header cannot grant access to a different org on its own.

For Tempo and Pyroscope, merge the separate
[Traces/Profiles datasource file]({{< relurl "examples/grafana-traces-profiles-datasources.yaml" >}})
after following [Tracing]({{< relref "/docs/tracing/installation" >}}) and
[Profiling]({{< relref "/docs/profiling/installation" >}}). They use dedicated
read-proxy instances with query-only API allowlists and the same org grants.
No extra org-sync controller is required. Query permission across the selected
org's configured backends is shared unless you deliberately configure distinct
authorization verbs/policies for finer signal access.

Avoid repeating `/prometheus` in both the read proxy's upstream root and the
datasource URL. For Cortex, use datasource/backend query prefixes matching your
installation; the Mimir management extension is not a generic Cortex adapter.
Loki ruler/notification management is not exposed by these logging examples.

Grafana-managed background alert evaluation does not have an interactive user's
token. Configure a separately authorized machine identity and supported
non-interactive datasource path if you choose that model. A Kubernetes
ServiceAccount write token is not automatically a valid read-proxy OIDC token.
For the workflow here, use backend Ruler evaluation from the
[Alerting guide]({{< relref "/docs/alerting/guide" >}}).

## 5. Organize dashboards by audience

Provision dashboards per Grafana org through your dashboard controller or
deployment tooling. The tenancy repository does not run a dashboard distributor.
Keep stable datasource UIDs such as `metrics` and `logs` in the appropriate org.

| Org | Dashboard catalog |
| --- | --- |
| Infrastructure | Monitoring stack health, Kubernetes API, storage, collectors, gateways, Kafka and object storage operations |
| Every tenant | Tenant overview, workload/resource health, Ingress/Gateway traffic, certificates, storage and logs |
| Relevant tenants only | Harbor, PostgreSQL and other application-specific dashboards for services they run |

Use tenant-owned datasource scopes and namespace filters suitable for the data
that tenant receives. A dashboard variable is a usability filter, not an access
control; backend tenancy and read-proxy grants enforce access.

## 6. Verify login and data independently

1. Confirm org-sync reports a successful sync and no unresolved org names.
2. Sign out and log in through Generic OAuth as a granted user. Verify the org
   switcher and the expected Viewer/Editor/Admin role.
3. Query known recent metrics and a logging marker in Explore. Then inspect a
   Git-managed rule and the correct external Alertmanager in the Alerting UI.
4. Remove a test grant and verify read-proxy access is denied after its watch
   observes the change. A fresh OAuth login is needed to refresh Grafana's
   login-time org memberships.

| Symptom | Check |
| --- | --- |
| Login works, query gets 401 | Access-token audience, issuer, expiry and OAuth token forwarding |
| Query gets 403 | Trusted RoleBinding subject, `query` grant and org header |
| Org absent from switcher | Existing name, selected grants, unresolved sync metrics and fresh OAuth login |
| SSO settings API gets 401/403/404 | Server-admin Basic credentials, API availability and Grafana URL |
| UI changes revert | Edit the authoritative provider file through its owner |
| Empty dashboards | Correct org/datasource UID, ingestion freshness and matching namespace filters |
| Viewer can read but cannot edit alerts | Add the intended Editor/Admin grant; Git-owned definitions remain protected |

The [org-sync chapter]({{< relref "/docs/grafana/grafana-org-sync" >}}) and
[read-proxy chapter]({{< relref "/docs/guides/read-proxy" >}}) describe health,
caching, revocation and the full permission matrix.
