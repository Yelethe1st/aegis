#!/usr/bin/env bash
# Installs OpenCost into the Kind lab from the pinned, checksummed chart
# (deploy/opencost/release.env), reading the lab Prometheus, then Aegis's
# cost recording rules and dashboard (config/prometheus). Needs make
# monitoring-up. Lab only: every call names the kind-aegis context. ADR 0018.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PWD/bin:$PATH"
for tool in docker kind kubectl curl shasum; do command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }; done
./scripts/monitoring/install-helm.sh >/dev/null
k() { kubectl --context kind-aegis "$@"; }
k -n monitoring get statefulset/prometheus-kube-prometheus-stack-prometheus >/dev/null

# shellcheck source=../deploy/opencost/release.env
. deploy/opencost/release.env
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl --fail --silent --show-error --location --retry 3 \
  "https://github.com/opencost/opencost-helm-chart/releases/download/opencost-$OPENCOST_CHART_VERSION/opencost-$OPENCOST_CHART_VERSION.tgz" -o "$work/chart.tgz"
actual=$(shasum -a 256 "$work/chart.tgz" | awk '{print $1}')
[ "$actual" = "$OPENCOST_CHART_SHA256" ] || { echo 'opencost chart checksum mismatch' >&2; exit 1; }

k apply -f deploy/opencost/namespace.yaml
helm=(helm --kube-context kind-aegis --namespace opencost)
"${helm[@]}" template opencost "$work/chart.tgz" -f deploy/opencost/values.yaml > "$work/rendered.yaml"
images=$(awk '($1 == "image:" && NF == 2) || ($1 == "-" && $2 == "image:" && NF == 3) {print $NF}' "$work/rendered.yaml" | tr -d '"' | sort -u)
[ "$(echo "$images" | wc -l | tr -d ' ')" = 1 ] || { echo "expected one image in the opencost render, got: $images" >&2; exit 1; }
# shellcheck disable=SC2086 # one image reference per word
./scripts/kind-preload.sh $images
"${helm[@]}" upgrade --install opencost "$work/chart.tgz" -f deploy/opencost/values.yaml --wait --timeout 5m
k -n opencost rollout status deployment/opencost --timeout=300s
k apply --server-side --field-manager=aegis-bootstrap -k config/cost
echo 'Ready. Allocation API: kubectl --context kind-aegis -n opencost port-forward service/opencost 9003'
echo 'Cost per tenant: curl -sG localhost:9003/allocation -d window=1h -d aggregate=namespace'
