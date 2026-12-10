#!/usr/bin/env bash
# Installs cert-manager from its pinned, checksummed release
# (deploy/cert-manager/release.env) and the Kind lab's CA (config/lab-ca).
# Safe to rerun; make gateway-up (ADR 0015) and make tenant-metrics-up
# (ADR 0020) both call it. Lab only: every call names the kind-aegis context.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PWD/bin:$PATH"
for tool in kubectl curl shasum; do command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }; done
k() { kubectl --context kind-aegis "$@"; }

# shellcheck source=../deploy/cert-manager/release.env
. deploy/cert-manager/release.env
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl --fail --silent --show-error --location --retry 3 -o "$work/cert-manager.yaml" \
  "https://github.com/cert-manager/cert-manager/releases/download/$CERT_MANAGER_VERSION/cert-manager.yaml"
[ "$(shasum -a 256 "$work/cert-manager.yaml" | awk '{print $1}')" = "$CERT_MANAGER_SHA256" ] || { echo "checksum mismatch: cert-manager.yaml" >&2; exit 1; }

echo '--- cert-manager'
# Every container image, quotes stripped; the CRD schemas' value-less
# "image:" keys skipped.
# shellcheck disable=SC2046 # one image reference per word
./scripts/kind-preload.sh $(awk '($1 == "image:" && NF == 2) || ($1 == "-" && $2 == "image:" && NF == 3) {print $NF}' "$work/cert-manager.yaml" | tr -d '"' | sort -u)
k apply --server-side --field-manager=aegis-gateway-bootstrap -f "$work/cert-manager.yaml"
k label namespace cert-manager pod-security.kubernetes.io/enforce=restricted --overwrite
for crd in certificates.cert-manager.io clusterissuers.cert-manager.io; do
  k wait --for=condition=Established "crd/$crd" --timeout=60s
done
for d in cert-manager cert-manager-cainjector cert-manager-webhook; do
  k -n cert-manager rollout status "deployment/$d" --timeout=300s
done

echo '--- lab CA'
# cert-manager's webhook can refuse connections for a few seconds after its
# rollout reports available, so retry.
for attempt in $(seq 30); do
  if out=$(k apply --server-side --field-manager=aegis-bootstrap -k config/lab-ca 2>&1); then echo "$out"; break; fi
  [ "$attempt" -lt 30 ] || { echo "$out" >&2; exit 1; }
  sleep 2
done
k -n cert-manager wait --for=condition=Ready certificate/aegis-lab-ca --timeout=180s
