# Documentation

The Hugo/Doks site lives under `content/docs/`, grouped by observability type:

| Chapter | End-to-end guide | Component reference |
| --- | --- | --- |
| Metrics | [Collection and queries](content/docs/metrics/guide.md) | `metrics/cortex-proxy/` |
| Logging | [Alloy/Vector and direct/proxy routing](content/docs/logging/guide.md) | `logging/loki-proxy/` |
| Tracing | [OTLP collection and queries](content/docs/tracing/guide.md) | [OTLP proxy](content/docs/tracing/otlp-proxy/_index.md), Tempo [installation](content/docs/tracing/installation.md) and [architecture](content/docs/tracing/architecture.md) |
| Profiling | [Continuous profiles and queries](content/docs/profiling/guide.md) | Pyroscope [installation](content/docs/profiling/installation.md) and [architecture](content/docs/profiling/architecture.md) |
| Alerting | [Rules and notification delivery](content/docs/alerting/guide.md) | `alerting/cortex-rule-distributor/` |
| Grafana | [Orgs, datasources and dashboards](content/docs/grafana/guide.md) | `grafana/grafana-org-sync/` |

Each component retains installation, architecture and usage pages. Shared
tenancy/authentication and the read proxy live under `guides/`. Old component
URLs redirect to the new chapters.

The [shared metadata contract](content/docs/guides/namespace-association.md)
describes annotation precedence, same-key label compatibility and multi-org rule
targets. The org key remains `observe.addons.projectcapsule.dev/org`; other
application-owned metadata uses `observability.addons.projectcapsule.dev/`.
Component guides distinguish org mapping from selector/opt-in labels and RBAC grants.

Run these commands from the repository root:

```sh
devbox shell     # locked development tools; Task commands also work directly
task docs:serve   # preview at http://localhost:1313
task docs:build   # generate dist/docs
task docs:check   # build and validate links at root and subpath URLs
task docs:examples # validate Alloy/Prometheus/Vector configs and Vector routing
```

Devbox supplies Go, Task, prek, Node/npm, Python, Helm, kubectl and Docker's CLI.
Task installs pinned extended Hugo under `bin/` and uses locked npm dependencies.
Without Devbox, Node 24–26/npm and Python 3 are required alongside the Go tools.
Docker must have a running daemon for `docs:examples`; containers run with no
network access and validate against synthetic routing events, not a live cluster.
Set `DOCS_BASE_URL` to change the
published host or path. Examples remain in `docs/examples/` and are served at
`examples/`; chart sources are served at `charts/`.

Start with [Overview](content/docs/getting-started/overview.md).

Keep runnable configurations under `examples/`. The `example` shortcode renders
those source files into guides so the displayed configuration matches the file
checked by `task docs:examples`. CI builds the site and checks these examples.

The Documentation workflow deploys successful builds from `main` to GitHub Pages.
It uses the base URL from the repository's Pages settings, including the project
path. Pull requests run the checks and upload a preview artifact without deploying.
To redeploy, run the Documentation workflow manually on `main` in GitHub Actions.
The site is available at <https://projectcapsule.github.io/observability-tenancy/>.

The [tracing/profiling assessment](content/docs/guides/tracing-profiling-compatibility.md)
covers the implemented OTLP gateway, existing HTTP query access and the remaining
native-profile write-policy integration. Backend values are version-pinned, use external storage,
and do not install those dependencies automatically. Installation examples were
rendered locally; live deployment/recovery checks are separate acceptance steps.
