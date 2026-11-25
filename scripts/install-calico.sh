#!/usr/bin/env bash
# Only installs into the named disposable Kind cluster, never the current context.
set -euo pipefail
cd "$(dirname "$0")/.."
k() { kubectl --context kind-aegis "$@"; }
if k -n kube-system get daemonset kindnet >/dev/null 2>&1; then
  echo 'This cluster still uses kindnet. Recreate the disposable lab with make local-down && make local-up.' >&2
  exit 1
fi
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl --fail --silent --show-error --location --retry 3 \
  https://raw.githubusercontent.com/projectcalico/calico/v3.32.0/manifests/calico.yaml -o "$work/upstream.yaml"
expected=bccabc607685551db918f66da724893eca3e69a50c5a3e3077029b02dbab8d35
actual=$(shasum -a 256 "$work/upstream.yaml" | awk '{print $1}')
[ "$actual" = "$expected" ] || { echo 'Calico manifest checksum mismatch' >&2; exit 1; }
cp deploy/calico/patch.yaml "$work/patch.yaml"
cat > "$work/kustomization.yaml" <<'YAML'
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources: [upstream.yaml]
patches:
  - path: patch.yaml
YAML
# Server-side apply avoids the annotation size limit on upstream CRDs.
k apply --server-side --field-manager=aegis-bootstrap -k "$work"
k -n kube-system rollout status daemonset/calico-node --timeout=300s
k -n kube-system rollout status deployment/calico-kube-controllers --timeout=180s
k wait --for=condition=Ready nodes --all --timeout=120s
k -n kube-system rollout status deployment/coredns --timeout=120s
