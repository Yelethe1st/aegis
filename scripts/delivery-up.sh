#!/usr/bin/env bash
# Installs Argo Rollouts into the Kind lab from the pinned, checksummed
# release manifest (deploy/argo-rollouts/release.env), then Aegis's canary
# analysis (config/delivery), and restarts the Aegis controller so it starts
# managing Rollouts. Needs make local-up and make monitoring-up: the analysis
# reads the lab Prometheus. Lab only: every call names the kind-aegis
# context. ADR 0013.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PWD/bin:$PATH"
for tool in docker kind kubectl curl shasum; do command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }; done
k() { kubectl --context kind-aegis "$@"; }
k get deployment/aegis-controller -n aegis-system >/dev/null
k get crd/podmonitors.monitoring.coreos.com >/dev/null || { echo 'Run make monitoring-up first' >&2; exit 1; }

# shellcheck source=../deploy/argo-rollouts/release.env
. deploy/argo-rollouts/release.env
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl --fail --silent --show-error --location --retry 3 \
  "https://github.com/argoproj/argo-rollouts/releases/download/$ARGO_ROLLOUTS_VERSION/install.yaml" -o "$work/upstream.yaml"
actual=$(shasum -a 256 "$work/upstream.yaml" | awk '{print $1}')
[ "$actual" = "$ARGO_ROLLOUTS_INSTALL_SHA256" ] || { echo 'Argo Rollouts manifest checksum mismatch' >&2; exit 1; }
cat > "$work/kustomization.yaml" <<'YAML'
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
namespace: argo-rollouts
resources: [upstream.yaml]
patches:
  # The image is preloaded into Kind (below), so the kubelet must not pull it
  # again. The test op fails the install if upstream's Always ever moves,
  # rather than patching the wrong field. The tag is fixed by the checksum.
  - target: {kind: Deployment, name: argo-rollouts}
    patch: |-
      - op: test
        path: /spec/template/spec/containers/0/imagePullPolicy
        value: Always
      - op: replace
        path: /spec/template/spec/containers/0/imagePullPolicy
        value: IfNotPresent
YAML
kubectl kustomize "$work" > "$work/rendered.yaml"
# The CRD schemas also have "image:" properties, with no value on the line.
images=$(awk '($1 == "image:" && NF == 2) || ($1 == "-" && $2 == "image:" && NF == 3) {print $NF}' "$work/rendered.yaml" | sort -u)
[ "$(echo "$images" | wc -l | tr -d ' ')" = 1 ] || { echo "expected one image in the Argo Rollouts manifest, got: $images" >&2; exit 1; }
# shellcheck disable=SC2086 # one image reference per word
./scripts/kind-preload.sh $images

# The controller runs as non-root with a read-only root filesystem, so the
# namespace enforces the restricted Pod Security profile.
k apply -f deploy/argo-rollouts/namespace.yaml
k apply --server-side --field-manager=aegis-rollouts-bootstrap -f "$work/rendered.yaml"
for crd in rollouts.argoproj.io analysisruns.argoproj.io clusteranalysistemplates.argoproj.io; do
  for _ in $(seq 60); do
    [ "$(k get "crd/$crd" -o jsonpath='{.status.conditions[?(@.type=="Established")].status}' 2>/dev/null)" = True ] && break
    sleep 1
  done
  [ "$(k get "crd/$crd" -o jsonpath='{.status.conditions[?(@.type=="Established")].status}')" = True ] || { echo "CRD $crd not Established" >&2; exit 1; }
done
k -n argo-rollouts rollout status deployment/argo-rollouts --timeout=300s
k apply --server-side --field-manager=aegis-bootstrap -k config/delivery

# The controller checks for the Rollout kind at startup.
k -n aegis-system rollout restart deployment/aegis-controller
k -n aegis-system rollout status deployment/aegis-controller --timeout=120s
echo 'Ready. Canary applications: docs/progressive-delivery.md'
