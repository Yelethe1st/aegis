#!/usr/bin/env bash
# Installs pinned Kyverno into the disposable Kind lab only, never the current
# context. The admission policies come with config/overlays/kind (local-up.sh). Kyverno documents the release
# install.yaml for non-production clusters; production installs use its Helm
# chart (see docs/security/admission-policy.md).
set -euo pipefail
cd "$(dirname "$0")/.."
k() { kubectl --context kind-aegis "$@"; }
version=v1.20.0
expected=a93cbe980ce77142f6a5b2c0fdee72a2aaa7b1d0434116d2adbed1909dc9483e
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl --fail --silent --show-error --location --retry 3 \
  "https://github.com/kyverno/kyverno/releases/download/$version/install.yaml" -o "$work/install.yaml"
actual=$(shasum -a 256 "$work/install.yaml" | awk '{print $1}')
[ "$actual" = "$expected" ] || { echo 'Kyverno manifest checksum mismatch' >&2; exit 1; }
# Server-side apply: the upstream CRDs exceed the client-side annotation limit,
# and unlike `kubectl create` it can be rerun.
k apply --server-side --field-manager=aegis-bootstrap -f "$work/install.yaml" >/dev/null
for d in admission background cleanup reports; do
  k -n kyverno rollout status "deployment/kyverno-$d-controller" --timeout=300s
done
