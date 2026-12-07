#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="${LOCALBIN:-$PWD/bin}:$PATH"
: "${KIND_CLUSTER:=observability-addon}"
: "${KIND_NODE_IMAGE:=kindest/node:v1.37.0}"
: "${REGISTRY:=ghcr.io}"
: "${REPOSITORY:=peak-scale/observability-tenancy}"
: "${VERSION:=0.0.0}"
: "${GRAFANA_E2E_IMAGE:=grafana/grafana:13.3.0}"
: "${CAPSULE_CHART_VERSION:=0.15.2}"
export REGISTRY REPOSITORY
scratch=$(mktemp -d)
export KUBECONFIG="$scratch/kubeconfig"
owned=false
cleanup() {
  if [[ "$owned" == true ]]; then kind delete cluster --name "$KIND_CLUSTER"; fi
  rm -rf "$scratch"
}
trap cleanup EXIT
image() { printf '%s/%s/%s:%s' "$REGISTRY" "$REPOSITORY" "$1" "$VERSION"; }
create() {
  if kind get clusters | grep -Fxq "$KIND_CLUSTER"; then
    echo "Refusing to replace existing cluster $KIND_CLUSTER" >&2; exit 1
  fi
  owned=true
  kind create cluster --name "$KIND_CLUSTER" --kubeconfig "$KUBECONFIG" --image "$KIND_NODE_IMAGE" --wait 120s
}
select_cluster() { kind get kubeconfig --name "$KIND_CLUSTER" > "$KUBECONFIG"; }
distro() {
  kubectl apply -k e2e/manifests/flux
  kubectl -n flux-system wait --for=condition=Available deployment --all --timeout=180s
  kubectl apply -k e2e/manifests/distro
  wait_releases
  kubectl -n monitoring-system rollout status statefulset/mimir --timeout=300s
}
wait_releases() {
  # A missing HelmRelease is not a successful readiness check.
  deadline=$((SECONDS + 600))
  until [[ $(kubectl get helmrelease -A -o name | wc -l | tr -d ' ') -gt 0 ]]; do
    [[ $SECONDS -lt $deadline ]] || { echo 'No HelmReleases appeared' >&2; return 1; }; sleep 2
  done
  kubectl wait --for=condition=Ready helmrelease --all -A --timeout=600s
}
install_proxy() {
  local component=$1 backend
  case "$component" in
    cortex-proxy) backend=http://mimir.monitoring-system.svc:8080/api/v1/push ;;
    loki-proxy) backend=http://loki-gateway.monitoring-system.svc/loki/api/v1/push ;;
    *) echo "Unknown ingestion proxy: $component" >&2; return 1 ;;
  esac
  helm upgrade --install "$component" "charts/$component" --namespace monitoring-system --create-namespace \
    --set-string image.registry="$REGISTRY" --set-string image.repository="$REPOSITORY/$component" \
    --set-string image.tag="$VERSION" --set image.pullPolicy=Never \
    --set-string config.backend.url="$backend" --set-string 'config.tenant.labels[0]=namespace' \
    --set-string config.tenant.default=platform --wait --timeout=5m
}
install_tenants() {
  kubectl apply -k e2e/manifests/tenants
  kubectl -n flux-system wait helmrelease/podinfo-solar helmrelease/podinfo-wind helmrelease/podinfo-green \
    --for=condition=Ready --timeout=300s
}
build_and_load() {
  env VERSION="$VERSION" KO_TAGS="$VERSION" task image:build
  for component in cortex-proxy loki-proxy read-proxy grafana-org-sync cortex-rule-distributor otlp-proxy; do
    kind load docker-image --name "$KIND_CLUSTER" "$(image "$component")"
  done
}
install_all() {
  build_and_load
  install_capsule
  distro
  install_proxy cortex-proxy
  install_proxy loki-proxy
  install_tenants
}
execute() { go test -count=1 -v ./e2e -timeout=20m -ginkgo.vv; }
install_capsule() {
  # CRD-only mode supplies the Tenant API used by the authorization suites.
  helm upgrade --install capsule capsule --repo https://projectcapsule.github.io/charts \
    --version "$CAPSULE_CHART_VERSION" --namespace capsule-system --create-namespace \
    --set crds.exclusive=true --wait --timeout=5m
  kubectl wait --for=condition=Established crd/tenants.capsule.clastix.io --timeout=60s
}
case "${1:?specify an e2e action}" in
  run) VERSION=0.0.0; create; install_all; execute ;;
  build) VERSION=0.0.0; create; install_all; owned=false ;;
  exec) select_cluster; execute ;;
  destroy) kind delete cluster --name "$KIND_CLUSTER" ;;
  install) select_cluster; install_all ;;
  install:distro) select_cluster; distro ;;
  install:cortex) select_cluster; install_proxy cortex-proxy ;;
  install:loki) select_cluster; install_proxy loki-proxy ;;
  install:tenants) select_cluster; install_tenants ;;
  load:cortex) kind load docker-image --name "$KIND_CLUSTER" "$(image cortex-proxy)" ;;
  load:loki) kind load docker-image --name "$KIND_CLUSTER" "$(image loki-proxy)" ;;
  wait) select_cluster; wait_releases ;;
  otlp-proxy)
    KIND_CLUSTER="${OTLP_PROXY_KIND_NAME:-observability-write-auth-otlp-$(date +%s)}"
    [[ "$KIND_CLUSTER" == observability-write-auth-* ]] || { echo 'Use an owned observability-write-auth-* cluster name' >&2; exit 1; }
    create
    WRITE_PROXY_AUTH_TEST_KUBECONFIG="$KUBECONFIG" go test -race -count=1 -v -timeout=5m ./internal/writeauth ./internal/otlpproxy
    ;;
  read-proxy)
    KIND_CLUSTER="${READ_PROXY_KIND_NAME:-read-proxy-e2e-$(date +%s)}"; VERSION=e2e
    KO_TAGS=e2e task image:build:read-proxy
    create; kind load docker-image --name "$KIND_CLUSTER" "$(image read-proxy)"; install_capsule
    READ_PROXY_E2E_IMAGE_TAG=e2e go test ./e2e -count=1 -v -timeout=15m -ginkgo.label-filter=read-proxy
    ;;
  grafana-org-sync)
    KIND_CLUSTER="${GRAFANA_ORG_SYNC_KIND_NAME:-grafana-org-sync-e2e-$(date +%s)}"; VERSION=e2e
    KO_TAGS=e2e task image:build:grafana-org-sync image:build:read-proxy
    docker pull "$GRAFANA_E2E_IMAGE"; docker pull nginx:1.29-alpine
    create
    kind load docker-image --name "$KIND_CLUSTER" "$(image grafana-org-sync)" "$(image read-proxy)" "$GRAFANA_E2E_IMAGE" nginx:1.29-alpine
    install_capsule
    GRAFANA_E2E_IMAGE="$GRAFANA_E2E_IMAGE" GRAFANA_ORG_SYNC_E2E_IMAGE_TAG=e2e READ_PROXY_E2E_IMAGE_TAG=e2e \
      go test ./e2e -count=1 -v -timeout=20m -ginkgo.v '-ginkgo.label-filter=grafana-org-sync || read-proxy'
    ;;
  helm-test|helm-test-exec)
    task tools:ct
    VERSION=0.0.0
    if [[ "$1" == helm-test ]]; then create; install_all; else select_cluster; build_and_load; fi
    ct install --config .github/configs/ct.yaml --all --helm-extra-set-args "--set-string image.tag=$VERSION --set image.pullPolicy=Never"
    ;;
  *) echo "Unknown e2e action: $1" >&2; exit 1 ;;
esac
