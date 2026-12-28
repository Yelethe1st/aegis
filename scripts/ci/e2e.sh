#!/usr/bin/env bash
# Runs one shard of the Kind e2e stages on a fresh lab cluster, in order.
#
#   scripts/ci/e2e.sh core|delivery|scaling|cost|scanning|full
#
# Each shard brings up only what its suites need (see the "Needs" comments on
# the test targets in the Makefile). "full" runs every stage on one cluster,
# the order the shards were split from, so add-ons that would interfere with
# each other are still caught; CI runs it nightly and on release tags.
set -euo pipefail

case "${1-}" in
  core)     stages="local-up test-lifecycle test-isolation secrets-up test-secrets gitops-up test-gitops" ;;
  delivery) stages="local-up monitoring-up test-observability delivery-up test-delivery gateway-up test-gateway" ;;
  scaling)  stages="local-up monitoring-up scaling-up test-scaling test-assistant models-up test-models" ;;
  cost)     stages="local-up monitoring-up cost-up test-cost scaling-up tenant-metrics-up test-tenant-metrics" ;;
  scanning) stages="local-up monitoring-up scanning-up test-scanning data-up test-data" ;;
  full)     stages="local-up test-lifecycle test-isolation monitoring-up test-observability delivery-up test-delivery
                    scaling-up test-scaling gateway-up test-gateway secrets-up test-secrets cost-up test-cost scanning-up test-scanning tenant-metrics-up test-tenant-metrics test-assistant
                    data-up test-data models-up test-models gitops-up test-gitops" ;;
  *) echo "usage: $0 core|delivery|scaling|cost|scanning|full" >&2; exit 2 ;;
esac

group() { if [ -n "${GITHUB_ACTIONS-}" ]; then echo "::group::$1"; else echo "== $1"; fi; }
endgroup() { if [ -n "${GITHUB_ACTIONS-}" ]; then echo "::endgroup::"; fi; }

for stage in $stages; do
  group "make $stage"
  start=$SECONDS
  if ! make "$stage"; then
    endgroup
    echo "make $stage failed after $(( SECONDS - start ))s" >&2
    exit 1
  fi
  endgroup
  echo "make $stage: $(( SECONDS - start ))s"
done
