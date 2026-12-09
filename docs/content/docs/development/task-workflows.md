---
title: "Task workflows"
weight: 20
---

The Makefile has been replaced by `Taskfile.yml` with scoped includes under
`taskfiles/`. CI and local hooks use these same commands.
Enter the locked toolchain with `devbox shell`, or use `devbox run check` to run
`task check`. The [development setup]({{< relref "/docs/development/contributing" >}})
explains installation and lockfile updates.

| Previous target | Replacement command |
| --- | --- |
| `all / manager` | `task build` |
| `golint` | `task lint` |
| `golint-fix` | `task lint:fix` |
| `test` | `task test` |
| `test-clean` | `task test:clean` |
| `run` | `task run COMPONENT=cortex-proxy -- ARGS` |
| `ko-login` | `task image:login` |
| `ko-build-all` | `task image:build` |
| `ko-publish-all` | `task image:push` |
| `helm-docs` | `task helm:docs` |
| `helm-doc` | `task tools:helm-docs` |
| `helm-schema` | `task helm:schema` |
| `helm-plugin-schema` | `task tools:helm-schema` |
| `helm-lint` | `task helm:lint:ct` |
| `helm-test` | `task helm:test` |
| `helm-test-exec` | `task helm:test:exec` |
| `docker` | `task tools:docker` |
| `e2e` | `task e2e` |
| `e2e-build` | `task e2e:build` |
| `e2e-exec` | `task e2e:exec` |
| `e2e-destroy` | `task e2e:destroy` |
| `e2e-install` | `task e2e:install` |
| `e2e-install-distro` | `task e2e:install:distro` |
| `e2e-install-cortex` | `task e2e:install:cortex` |
| `e2e-install-loki` | `task e2e:install:loki` |
| `e2e-load-image-cortex` | `task e2e:load:cortex` |
| `e2e-load-image-loki` | `task e2e:load:loki` |
| `wait-for-helmreleases` | `task e2e:wait` |
| `e2e-read-proxy` | `task e2e:read-proxy` |
| `e2e-grafana-org-sync` | `task e2e:grafana-org-sync` |
| `ko-build-cortex` | `task image:build:cortex-proxy` |
| `ko-publish-cortex` | `task image:push:cortex-proxy` |
| `ko-build-loki` | `task image:build:loki-proxy` |
| `ko-publish-loki` | `task image:push:loki-proxy` |
| `ko-build-read-proxy` | `task image:build:read-proxy` |
| `ko-publish-read-proxy` | `task image:push:read-proxy` |
| `ko-build-grafana-org-sync` | `task image:build:grafana-org-sync` |
| `ko-publish-grafana-org-sync` | `task image:push:grafana-org-sync` |
| `ko-build-mimir-rule-sync` | `task image:build:cortex-rule-distributor` |
| `ko-publish-mimir-rule-sync` | `task image:push:cortex-rule-distributor` |
| `ko` | `task tools:ko` |
| `kind` | `task tools:kind` |
| `ginkgo` | `task tools:ginkgo` |
| `ct` | `task tools:ct` |
| `nwa` | `task tools:nwa` |
| `golangci-lint` | `task tools:golangci-lint` |

`LOCALBIN` directory creation is handled by the build/tool tasks. Use
`IMAGE_PLATFORM` in place of `KO_PLATFORM`, `KIND_CLUSTER` in place of
`KIND_K8S_NAME`, and `KIND_NODE_IMAGE` in place of `KIND_K8S_VERSION`.
Image repository overrides use `REGISTRY` and `REPOSITORY`; component image
names are fixed to the six command names. All publish and cluster-deletion
actions remain explicit tasks.
