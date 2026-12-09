# Capsule ❤️ Observability


![Capsule Cortex](docs/static/images/logo.png)

<p align="center">
<a href="https://github.com/peak-scale/observability-tenancy/releases/latest">
  <img alt="GitHub release (latest SemVer)" src="https://img.shields.io/github/v/release/peak-scale/observability-tenancy?sort=semver">
</a>
<a href="https://codecov.io/gh/peak-scale/observability-tenancy" >
 <img src="https://codecov.io/gh/peak-scale/observability-tenancy/graph/badge.svg?token=UsROzc2Fod"/>
</a>
<a href="https://app.fossa.com/projects/git%2Bgithub.com%2Fpeak-scale%2Fobservability-tenancy?ref=badge_shield&issueType=security" alt="FOSSA Status"><img src="https://app.fossa.com/api/projects/git%2Bgithub.com%2Fpeak-scale%2Fobservability-tenancy.svg?type=shield&issueType=security"/></a>
</p>

## Overview

This repository holds different controllers and addons which help you to manage multi-tenancy in your Kubernetes cluster in combination with the [LGTM-Stack](https://grafana.com/go/webinar/getting-started-with-grafana-lgtm-stack/)

## Documentation

Start with the [overview](docs/content/docs/getting-started/overview.md), then
choose the type of observability you want to configure:

| Type | Guide |
| --- | --- |
| Metrics | [Prometheus/Alloy collection, routing and queries](docs/content/docs/metrics/guide.md) |
| Logging | [Alloy/Vector with namespace-label or proxy routing](docs/content/docs/logging/guide.md) |
| Tracing | [Tempo installation, OTLP collection and queries](docs/content/docs/tracing/_index.md) |
| Profiling | [Pyroscope installation, profile collection and queries](docs/content/docs/profiling/_index.md) |
| Alerting | [Rule distribution, evaluation and notifications](docs/content/docs/alerting/guide.md) |
| Grafana | [Organizations, datasources and dashboards](docs/content/docs/grafana/guide.md) |

Each type contains the relevant component's installation, architecture and usage
chapter. The read proxy and shared contracts live in
[Shared tenancy and access](docs/content/docs/guides/_index.md).
The [traces/profiles compatibility assessment](docs/content/docs/guides/tracing-profiling-compatibility.md)
covers the dedicated ServiceAccount OTLP gateway, HTTP query access and the
remaining native-profile ingestion requirements.
Org routing supports both forms of `observe.addons.projectcapsule.dev/org`:
annotations take precedence, with a same-key single-org label fallback. Rule
annotations can target multiple orgs; ingestion requires one. Other application
selector keys use `observability.addons.projectcapsule.dev/` and remain labels.
See the [metadata compatibility guide](docs/content/docs/guides/namespace-association.md).

Tenant-managed OTLP/HTTP and native gRPC ingestion uses the dedicated
[`otlp-proxy` chart](charts/otlp-proxy) and
[ServiceAccount installation guide](docs/content/docs/tracing/otlp-proxy/installation.md).

Run `task docs:serve` to preview the Hugo/Doks site, and `task --list` for build,
test and release workflows. See [Development](docs/content/docs/development/contributing.md)
for setup and [docs/README.md](docs/README.md) for site details.

## Development environment

```sh
devbox shell
task --list
task check
```

`devbox.json` and `devbox.lock` provide the locked base toolchain. Use
`devbox run check` or `devbox run docs` without entering a shell. Task installs
project-specific Go tools into `bin/`. Docker image/example/cluster tasks require
a running Docker-compatible daemon; Devbox supplies the client only. See the
[development guide](docs/content/docs/development/contributing.md) for setup.

If you notice any issues, please report them in the [GitHub issues](https://github.com/peak-scale/observability-tenancy/issues/new). We are happy for any contribution.


## Support

This addon is developed by the community. For enterprise support (production ready setup,tailor-made features) reach out to [Capsule Supporters](https://projectcapsule.dev/support/)
