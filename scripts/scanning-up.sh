#!/usr/bin/env bash
# Installs Trivy Operator into the Kind lab from the pinned, checksummed chart
# (deploy/trivy-operator/release.env), then Aegis's scanning alerts
# (config/scanning). Needs make monitoring-up: the chart's ServiceMonitor
# needs the Prometheus Operator's CRDs. Lab only: every call names the
# kind-aegis context. Prints no report contents. ADR 0019.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PWD/bin:$PATH"
for tool in docker kind kubectl curl shasum; do command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }; done
./scripts/monitoring/install-helm.sh >/dev/null
k() { kubectl --context kind-aegis "$@"; }
k -n monitoring get statefulset/prometheus-kube-prometheus-stack-prometheus >/dev/null

# shellcheck source=../deploy/trivy-operator/release.env
. deploy/trivy-operator/release.env
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl --fail --silent --show-error --location --retry 3 \
  "https://github.com/aquasecurity/helm-charts/releases/download/trivy-operator-$TRIVY_OPERATOR_CHART_VERSION/trivy-operator-$TRIVY_OPERATOR_CHART_VERSION.tgz" -o "$work/chart.tgz"
actual=$(shasum -a 256 "$work/chart.tgz" | awk '{print $1}')
[ "$actual" = "$TRIVY_OPERATOR_CHART_SHA256" ] || { echo 'trivy-operator chart checksum mismatch' >&2; exit 1; }

k apply -f deploy/trivy-operator/namespace.yaml
helm=(helm --kube-context kind-aegis --namespace trivy-system)
"${helm[@]}" template trivy-operator "$work/chart.tgz" -f deploy/trivy-operator/values.yaml > "$work/rendered.yaml"
# Every image the release runs: the operator's and the Trivy server's from
# the Pod specs, and the scan jobs' (named in the trivy-operator-trivy-config
# ConfigMap, not in a Pod spec). All must be pinned by digest.
scanner=$(awk '$1 == "trivy.repository:" {r=$2} $1 == "trivy.tag:" {t=$2} END {print r ":" t}' "$work/rendered.yaml" | tr -d '"')
images=$({ awk '($1 == "image:" && NF == 2) || ($1 == "-" && $2 == "image:" && NF == 3) {print $NF}' "$work/rendered.yaml" | tr -d '"'; echo "$scanner"; } | sort -u)
for image in $images; do
  [[ "$image" == *@sha256:* ]] || { echo "not pinned by digest: $image" >&2; exit 1; }
done
# shellcheck disable=SC2086 # one image reference per word
./scripts/kind-preload.sh $images
"${helm[@]}" upgrade --install trivy-operator "$work/chart.tgz" -f deploy/trivy-operator/values.yaml --wait --timeout 5m
k -n trivy-system rollout status deployment/trivy-operator --timeout=300s
k -n trivy-system rollout status statefulset/trivy-server --timeout=300s
k apply --server-side --field-manager=aegis-bootstrap -k config/scanning
echo 'Ready. Reports appear next to each workload within minutes:'
echo '  kubectl --context kind-aegis -n team-payments get vulnerabilityreports,configauditreports,exposedsecretreports'
