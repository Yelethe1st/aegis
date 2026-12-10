#!/usr/bin/env bash
# Installs the Kind lab's tenant-scoped Prometheus API (ADR 0020):
# cert-manager and the lab CA (scripts/cert-manager-up.sh), then
# kube-rbac-proxy and prom-label-proxy in front of the platform Prometheus
# (config/tenant-metrics). Needs make monitoring-up. The tenants' Roles and
# egress rule for it come with config/tenants (make local-up). Lab only: every call
# names the kind-aegis context.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PWD/bin:$PATH"
k() { kubectl --context kind-aegis "$@"; }
k -n monitoring get statefulset/prometheus-kube-prometheus-stack-prometheus >/dev/null 2>&1 ||
  { echo 'The platform Prometheus is missing: run make monitoring-up first.' >&2; exit 1; }

./scripts/cert-manager-up.sh

echo '--- tenant-scoped Prometheus API'
rendered=$(k kustomize config/tenant-metrics)
images=$(printf '%s\n' "$rendered" | awk '$1 == "image:" {print $2}' | sort -u)
for image in $images; do
  case "$image" in *@sha256:*) ;; *) echo "not pinned by digest: $image" >&2; exit 1 ;; esac
done
# shellcheck disable=SC2086 # one image reference per word
./scripts/kind-preload.sh $images
printf '%s\n' "$rendered" | k apply --server-side --field-manager=aegis-bootstrap -f -
k -n monitoring wait --for=condition=Ready certificate/prometheus-tenancy --timeout=180s
k -n monitoring rollout status deployment/prometheus-tenancy --timeout=180s
echo 'Ready. Tenant metrics: docs/tenant-metrics.md'
