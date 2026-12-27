#!/usr/bin/env bash
# Installs Prometheus (via the Prometheus Operator), Alertmanager and Grafana
# into the Kind lab with the pinned kube-prometheus-stack chart, then Aegis's
# ServiceMonitor, alert rules and dashboard (config/prometheus) and alert
# routing (config/alerting, ADR 0022). Lab only: every call names the
# kind-aegis context. ADR 0012 records why the lab uses Helm here.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PWD/bin:$PATH"
for tool in docker kind kubectl curl shasum; do command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }; done
./scripts/monitoring/install-helm.sh >/dev/null
k() { kubectl --context kind-aegis "$@"; }
k get deployment/aegis-controller -n aegis-system >/dev/null

chart=kube-prometheus-stack
version=93.3.1
# The digest the prometheus-community chart repository's index.yaml lists.
expected=a7fbf983aadc20548c167c40ba2e78fecbf03753830911130419a16064c91aff
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl --fail --silent --show-error --location --retry 3 \
  "https://github.com/prometheus-community/helm-charts/releases/download/$chart-$version/$chart-$version.tgz" -o "$work/chart.tgz"
actual=$(shasum -a 256 "$work/chart.tgz" | awk '{print $1}')
[ "$actual" = "$expected" ] || { echo "$chart chart checksum mismatch" >&2; exit 1; }

k apply -f deploy/monitoring/namespace.yaml
helm=(helm --kube-context kind-aegis --namespace monitoring)
"${helm[@]}" template "$chart" "$work/chart.tgz" -f deploy/monitoring/values.yaml > "$work/rendered.yaml"
# Pull on the host with retries and load into Kind, as for Argo CD. The
# operator starts each Prometheus with the config reloader named in its args.
images=$({
  awk '$1 == "image:" || $1 == "-" && $2 == "image:" {print $NF}' "$work/rendered.yaml"
  grep -o -- '--prometheus-config-reloader=[^ "]*' "$work/rendered.yaml" | cut -d= -f2
} | tr -d '"' | sort -u)
[ "$(echo "$images" | wc -l)" -ge 5 ] || { echo "expected at least 5 images in the $chart render, got: $images" >&2; exit 1; }
# shellcheck disable=SC2086 # one image reference per word
./scripts/kind-preload.sh $images
"${helm[@]}" upgrade --install "$chart" "$work/chart.tgz" -f deploy/monitoring/values.yaml --wait --timeout 10m

# The operator creates the Prometheus StatefulSet after the release is ready.
for _ in $(seq 60); do
  k -n monitoring get statefulset/prometheus-kube-prometheus-stack-prometheus >/dev/null 2>&1 && break
  sleep 2
done
k -n monitoring rollout status statefulset/prometheus-kube-prometheus-stack-prometheus --timeout=300s
for _ in $(seq 60); do
  k -n monitoring get statefulset/alertmanager-kube-prometheus-stack-alertmanager >/dev/null 2>&1 && break
  sleep 2
done
k -n monitoring rollout status statefulset/alertmanager-kube-prometheus-stack-alertmanager --timeout=300s
k apply --server-side --field-manager=aegis-bootstrap -k config/prometheus
# The lab's stand-in alert receiver runs the probe image.
docker build -q -t aegis.local/probe:dev -f examples/probe/Dockerfile . >/dev/null
kind load docker-image --name aegis aegis.local/probe:dev
k apply --server-side --field-manager=aegis-bootstrap -k config/alerting
k -n monitoring rollout status deployment/alert-receiver --timeout=120s
echo 'Ready. Grafana: kubectl --context kind-aegis -n monitoring port-forward service/kube-prometheus-stack-grafana 3000:80'
echo 'Prometheus: kubectl --context kind-aegis -n monitoring port-forward service/prometheus-operated 9090'
echo 'Alertmanager: kubectl --context kind-aegis -n monitoring port-forward service/alertmanager-operated 9093'
