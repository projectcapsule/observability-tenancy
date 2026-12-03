#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# renovate: datasource=docker depName=grafana/alloy
alloy_image="${ALLOY_IMAGE:-grafana/alloy:v1.21.2}"
# renovate: datasource=docker depName=timberio/vector
vector_image="${VECTOR_IMAGE:-timberio/vector:0.61.0-debian}"
example_mount="$repo_root/docs/examples:/examples:ro"
validation_token=$(mktemp)
trap 'rm -f "$validation_token"' EXIT
printf '%s' 'validation-only-not-a-real-token' > "$validation_token"

for config in logging/alloy-direct.alloy logging/alloy-proxy.alloy metrics/alloy.alloy metrics/alloy-servicemonitors.alloy tracing/alloy.alloy profiling/alloy.alloy otlp/alloy.alloy; do
  printf 'Validate Alloy: %s\n' "$config"
  docker run --rm --network=none --read-only --tmpfs /tmp \
    --volume "$example_mount" --volume "$validation_token:/var/run/secrets/observability/token:ro" "$alloy_image" validate "/examples/$config"
done

printf 'Validate Prometheus sender configuration\n'
docker run --rm --network=none --read-only --tmpfs /tmp \
  --volume "$example_mount" --volume "$validation_token:/var/run/secrets/observability/token:ro" "$alloy_image" validate --config.format=prometheus \
  /examples/metrics/prometheus.yaml

for config in logging/vector-direct.yaml logging/vector-proxy.yaml; do
  printf 'Validate and test Vector: %s\n' "$config"
  docker run --rm --network=none --read-only --tmpfs /tmp \
    --env VECTOR_SELF_NODE_NAME=example-node --volume "$example_mount" \
    "$vector_image" validate --no-environment --skip-healthchecks "/examples/$config"
  docker run --rm --network=none --read-only --tmpfs /tmp \
    --env VECTOR_SELF_NODE_NAME=example-node --volume "$example_mount" \
    "$vector_image" test "/examples/$config"
done
