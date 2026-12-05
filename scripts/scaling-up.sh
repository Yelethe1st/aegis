#!/usr/bin/env bash
# Installs metrics-server into the Kind lab from the pinned, checksummed
# release manifest (deploy/metrics-server/release.env), so
# HorizontalPodAutoscalers have CPU metrics. Lab only: every call names the
# kind-aegis context. ADR 0014.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PWD/bin:$PATH"
for tool in docker kind kubectl curl shasum; do command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }; done
k() { kubectl --context kind-aegis "$@"; }
k get deployment/aegis-controller -n aegis-system >/dev/null

# shellcheck source=../deploy/metrics-server/release.env
. deploy/metrics-server/release.env
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl --fail --silent --show-error --location --retry 3 \
  "https://github.com/kubernetes-sigs/metrics-server/releases/download/$METRICS_SERVER_VERSION/components.yaml" -o "$work/upstream.yaml"
actual=$(shasum -a 256 "$work/upstream.yaml" | awk '{print $1}')
[ "$actual" = "$METRICS_SERVER_COMPONENTS_SHA256" ] || { echo 'metrics-server manifest checksum mismatch' >&2; exit 1; }
cat > "$work/kustomization.yaml" <<'YAML'
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources: [upstream.yaml]
patches:
  # Kind's kubelets serve self-signed certificates that no cluster CA signs,
  # so metrics-server cannot verify them. metrics-server documents this flag
  # for testing only; the lab accepts it (ADR 0014). EKS kubelets serve
  # certificates the cluster CA signs, so it is not needed there. The test
  # op fails the install if upstream's arguments move.
  - target: {kind: Deployment, name: metrics-server}
    patch: |-
      - op: test
        path: /spec/template/spec/containers/0/args/0
        value: --cert-dir=/tmp
      - op: add
        path: /spec/template/spec/containers/0/args/-
        value: --kubelet-insecure-tls
YAML
kubectl kustomize "$work" > "$work/rendered.yaml"
images=$(awk '($1 == "image:" && NF == 2) || ($1 == "-" && $2 == "image:" && NF == 3) {print $NF}' "$work/rendered.yaml" | sort -u)
[ "$(echo "$images" | wc -l | tr -d ' ')" = 1 ] || { echo "expected one image in the metrics-server manifest, got: $images" >&2; exit 1; }
# shellcheck disable=SC2086 # one image reference per word
./scripts/kind-preload.sh $images
k apply --server-side --field-manager=aegis-metrics-bootstrap -f "$work/rendered.yaml"
k -n kube-system rollout status deployment/metrics-server --timeout=300s
# The resource metrics API answers once metrics-server has scraped every node.
for _ in $(seq 60); do
  k get --raw /apis/metrics.k8s.io/v1beta1/nodes >/dev/null 2>&1 && break
  sleep 5
done
k top nodes
echo 'Ready. Applications with spec.autoscaling now scale on CPU: docs/autoscaling.md'
