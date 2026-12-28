#!/usr/bin/env bash
# Installs the Kind lab's model stage (ADR 0024): preloads the pinned
# llama.cpp runtime image, downloads the pinned model file once (checking its
# SHA-256), builds it into aegis.local/models/... and loads that into Kind,
# then applies the model metrics (config/models) when the platform
# Prometheus is installed. The controller's --model-runtime-image comes from
# config/overlays/kind (make local-up). Safe to rerun. Lab only: every call
# names the kind-aegis context. Needs no account or credential.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PWD/bin:$PATH"
for tool in docker kind kubectl curl shasum; do command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }; done
k() { kubectl --context kind-aegis "$@"; }
k get deployment/aegis-controller -n aegis-system >/dev/null

# shellcheck source=../deploy/models/release.env
. deploy/models/release.env
grep -q -- "--model-runtime-image=$LLAMACPP_IMAGE\$" config/overlays/kind/controller-models.yaml ||
  { echo 'deploy/models/release.env and config/overlays/kind/controller-models.yaml pin different runtimes' >&2; exit 1; }

echo '--- Runtime'
./scripts/kind-preload.sh "$LLAMACPP_IMAGE"

echo '--- Model'
cache=.local/models
mkdir -p "$cache"
file="$cache/$MODEL_SHA256.gguf"
if [ ! -f "$file" ] || [ "$(shasum -a 256 "$file" | awk '{print $1}')" != "$MODEL_SHA256" ]; then
  curl --fail --silent --show-error --location --retry 3 "$MODEL_URL" -o "$file.part"
  [ "$(shasum -a 256 "$file.part" | awk '{print $1}')" = "$MODEL_SHA256" ] || { rm -f "$file.part"; echo "checksum mismatch: $MODEL_URL" >&2; exit 1; }
  mv "$file.part" "$file"
fi
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp deploy/models/Dockerfile "$work/Dockerfile"
ln "$file" "$work/model.gguf" 2>/dev/null || cp "$file" "$work/model.gguf"
docker build --quiet -t "$MODEL_IMAGE" "$work" >/dev/null
kind load docker-image --name aegis "$MODEL_IMAGE"

if k get crd podmonitors.monitoring.coreos.com >/dev/null 2>&1; then
  echo '--- Metrics'
  k apply -k config/models
else
  echo 'The Prometheus Operator is missing: skipping config/models (run make monitoring-up for model metrics).'
fi
echo "Ready. Deploy a model with spec.model.image: $MODEL_IMAGE and spec.model.file: model.gguf"
