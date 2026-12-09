---
title: "Alerting"
description: "Distribute tenant rules, evaluate them in Cortex or Mimir and deliver notifications."
weight: 60
---

Follow the [alerting guide]({{< relref "/docs/alerting/guide" >}}) to register rule
destinations, install the distributor, inspect evaluation, and configure each
org's notifications. It distinguishes shared tenant rules from infrastructure
stack alerts and explains Grafana editing permissions.

The [cortex-rule-distributor chapter]({{< relref "/docs/alerting/cortex-rule-distributor" >}})
contains the component's installation, architecture, routing rules and upgrade
instructions. Cortex is the default backend; Mimir uses a configurable Ruler API
path. The optional read-proxy alerting management extension currently targets
Mimir's APIs.
