---
title: "Logging"
description: "Ship Kubernetes logs with Alloy or Vector, resolve tenant routing and query Loki."
weight: 30
---

The [logging guide]({{< relref "/docs/logging/guide" >}}) takes you from namespace
metadata to a verified LogQL query. Choose between:

- **Sender routing:** a trusted Vector or Alloy collector reads an org from a
  namespace label and writes directly to Loki with that org header.
- **Proxy routing:** Alloy or Vector attaches the namespace name to each stream;
  `loki-proxy` resolves its namespace org annotation and splits the batch by org.

The guide includes complete downloadable configurations and deployment examples
for both senders. The [loki-proxy chapter]({{< relref "/docs/logging/loki-proxy" >}})
retains the component's installation, architecture and detailed configuration.
