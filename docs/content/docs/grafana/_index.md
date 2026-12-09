---
title: "Grafana"
description: "Connect identity, organizations, tenant datasources, dashboards and alerting."
weight: 70
---

Use the [Grafana guide]({{< relref "/docs/grafana/guide" >}}) to provision orgs,
configure OAuth, reconcile membership from Kubernetes grants, and connect
Metrics, Logs and Alertmanager datasources.

The [grafana-org-sync chapter]({{< relref "/docs/grafana/grafana-org-sync" >}})
explains the sync component's installation, architecture and operation. It owns
the Generic OAuth provider configuration; your deployment tooling owns orgs,
datasources and dashboards.
