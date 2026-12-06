---
title: "Contributing"
weight: 10
---

## Enter the locked Devbox environment

Install [Devbox](https://www.jetify.com/docs/devbox/installing_devbox) 0.18.4 or
newer, then run from the repository root:

```sh
devbox install
devbox shell
task --list
```

`devbox.json` declares the base tools and `devbox.lock` fixes their resolved
packages for Apple Silicon macOS and arm64/x86_64 Linux. It includes Go 1.27.4 (matching
`go.mod`), Task 3.45.5, prek 0.5.5, Node 24/npm, Python, Helm, kubectl, Git,
Bash, coreutils, curl, ShellCheck and Docker's CLI. Project-specific Go tools
remain pinned in `taskfiles/tools.yml` and are installed under `bin/` on demand.
That directory is added to the shell's path. `GOTOOLCHAIN=local` makes an
unexpected Go version fail rather than silently downloading another toolchain.

Devbox does not start a Kubernetes cluster, change your current context, install
Git hooks or run a Docker daemon. Start your Docker-compatible daemon before
using image, collector-example or cluster tasks. You can also run without an
interactive shell:

```sh
devbox run check           # task check
devbox run build           # task build
devbox run docs            # documentation preview
devbox run docs-check      # site/diagram/link checks
devbox run examples-check  # isolated Alloy/Vector configuration checks
```

For an intentional dependency update, edit the package constraints, run
`devbox update --no-install`, then `devbox install`. Review and commit both
`devbox.json` and `devbox.lock`. Keep Go and Task/prek versions aligned with
`go.mod` and the CI setup action. `.devbox/` is generated local state and is
ignored.

Without Devbox, install Go 1.27.4, Task 3.45.5 or newer, prek 0.5.5 or newer,
Helm, Python 3, Node 24–26/npm, and Docker for image/example/cluster tests.

## Local checks

```sh
task --list
task build
task test                  # unit tests, race detector and coverage.out
task lint                  # golangci-lint
task lint:fix              # intentional source formatting/fixes
task helm:lint             # chart CI values and template contract tests
task docs:check            # Hugo root/subpath builds and internal links
task docs:examples         # Alloy/Prometheus/Vector config and routing checks
task hooks:install         # opt-in: install prek pre-commit and commit-msg hooks
```

`prek.toml` defines native syntax/whitespace checks and Task-based project checks.
`task lint:files` uses the manual non-mutating stage; normal commit hooks may
format files or regenerate chart references. Run `task check` for CI's local
checks. Cluster e2e suites are separate because they start real dependencies.

## Build images

```sh
task image:build:cortex-rule-distributor KO_TAGS=local
task image:build            # all six images; Docker only, no registry push
```

Override `REGISTRY`, `REPOSITORY`, `VERSION`, `KO_TAGS` and `IMAGE_PLATFORM` as
needed. Manual publishing is explicit: authenticate with `task image:login`, then
run `task image:push:COMPONENT` or `task image:push`. Publishing uses `PLATFORMS`
(default `linux/amd64,linux/arm64`). No task that builds or tests publishes images.

Export an image and its native SPDX SBOMs without registry credentials:

```sh
task image:export COMPONENT=otlp-proxy VERSION=1.2.3 EXPORT_DIR=/tmp/otlp-export
```

Use a fresh `EXPORT_DIR` for each export. It contains an OCI layout in `image/`
and native ko SBOMs in `sbom/`. The export supports multi-platform images without
a local Docker daemon.

## Release provenance

CI calls the SHA-pinned `release-ko.yml` and `release-helm.yml` reusable workflows
in [the central actions repository](https://github.com/projectcapsule/github-actions).
The image workflow invokes `task image:export`; the chart workflow packages the
chart. These build jobs have read-only tokens and no signing or publishing
credentials. Each transfers its immutable artifact to a fresh publisher runner.

The publisher checks image platform/config agreement with `crane validate` and
reads chart metadata through Helm before signing and attesting releases. GitHub’s
official action generates standard SLSA v1 provenance from the source and workflow
identity. It executes only central code and does not restore build caches.
Native ko SBOM files and attachments are retained. This separation implements the
isolation and provenance controls for SLSA Build Level 3; the release path and
consumer policy must be validated with a GitHub-hosted release before claiming
that level for released artifacts.

Consumers verify the approved central workflow, its pinned commit, and the source
commit using `gh attestation verify`. See
[release artifact verification](https://github.com/projectcapsule/observability-tenancy/blob/main/SECURITY.md)
for the image and Helm commands, and the
[central builder trust model](https://github.com/projectcapsule/github-actions/blob/main/release-builder/README.md)
for the boundary and supported inputs.

## Cluster tests

```sh
task e2e:read-proxy
task e2e:grafana-org-sync
task e2e                   # full disposable development distribution
task helm:test             # disposable chart install tests
```

Tasks reject an existing owned-cluster name, use a private temporary kubeconfig,
and remove only clusters created by that invocation. For a persistent dev cluster,
use `task e2e:build`; select it with `KIND_CLUSTER`, and delete it explicitly with
`task e2e:destroy`. `KIND_NODE_IMAGE` chooses its Kubernetes version. The executable
names in `bin/` come from `cmd/`; for example,
`task run COMPONENT=cortex-proxy -- --config=/private/path/cortex-proxy.yaml`.
The rule distributor requires in-cluster credentials and cannot substitute a host
kubeconfig for that mode.

## Charts and documentation

```sh
task helm:docs
task helm:schema
task helm:verify
task docs:serve
task docs:build DOCS_BASE_URL=https://example.org/observability/
```

Edit chapter sources under `docs/content/docs/`; keep examples in `docs/examples/`.
Organize end-to-end guides under Metrics, Logging, Alerting and Grafana, with
component installation, architecture and usage pages nested in the relevant type.
The common read proxy and contracts live under Shared tenancy and access.
Mermaid diagrams
are bundled locally with the documentation assets. The documentation checker
validates generated HTML links and fragments at both root and subpath URLs.
`task docs:examples` runs pinned Alloy/Vector images with networking disabled.
It validates sender configuration and Vector's synthetic tenant-routing tests;
it does not prove live delivery. The type guides include live verification steps.

## Dependency constraints

Keep `k8s.io/kube-openapi` aligned with Kubernetes v0.37.1; newer revisions switch
to `structured-merge-diff/v7`. `github.com/google/cel-go` stays on v0.31.0 because
v0.32.0 moved module paths while Capsule still imports the former path.

The [workflow migration reference]({{< relref "/docs/development/task-workflows" >}})
maps the previous Makefile entry points to Task commands.
