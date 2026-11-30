#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
k() { kubectl --context kind-aegis "$@"; }
k get crd platformapplications.platform.aegishq.dev >/dev/null
k create namespace argocd --dry-run=client -o yaml | k apply -f -
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl --fail --silent --show-error --location --retry 3 \
  https://raw.githubusercontent.com/argoproj/argo-cd/v3.5.7/manifests/core-install.yaml -o "$work/upstream.yaml"
actual=$(shasum -a 256 "$work/upstream.yaml" | awk '{print $1}')
[ "$actual" = a7ab521e55a511af9274294afafc87cddf9621a34ac255b4b20cd31989e1ecbc ] || { echo 'Argo CD manifest checksum mismatch' >&2; exit 1; }
cp deploy/argocd/patch.yaml deploy/argocd/health.lua "$work/"
cat > "$work/kustomization.yaml" <<'YAML'
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
namespace: argocd
resources: [upstream.yaml]
patches:
  - path: patch.yaml
  # The images are preloaded into Kind (below), so the kubelet must not pull
  # them again. Upstream sets Always on each workload's main container; the
  # test op fails the install if that ever moves rather than patching the
  # wrong field. Tags are fixed by the checksummed manifest.
  - target:
      kind: (Deployment|StatefulSet)
      name: argocd-(redis|repo-server|application-controller|applicationset-controller)
    patch: |-
      - op: test
        path: /spec/template/spec/containers/0/imagePullPolicy
        value: Always
      - op: replace
        path: /spec/template/spec/containers/0/imagePullPolicy
        value: IfNotPresent
configMapGenerator:
  - name: argocd-cm
    behavior: merge
    files:
      - resource.customizations.health.platform.aegishq.dev_PlatformApplication=health.lua
YAML
kubectl kustomize "$work" > "$work/rendered.yaml"
# Pull on the host with retries and load into Kind: a registry hiccup inside
# the cluster otherwise leaves a Pod in ImagePullBackOff past the rollout wait.
images=$(awk '$1 == "image:" || $1 == "-" && $2 == "image:" {print $NF}' "$work/rendered.yaml" | sort -u)
[ -n "$images" ] || { echo 'no images found in the Argo CD manifest' >&2; exit 1; }
# shellcheck disable=SC2086 # one image reference per word
./scripts/kind-preload.sh $images
k apply --server-side --field-manager=aegis-argocd-bootstrap -f "$work/rendered.yaml"
# Poll rather than `kubectl wait --for=condition`: some kubectl versions error,
# instead of waiting, while a new CRD's status.conditions is still empty.
for crd in applications.argoproj.io appprojects.argoproj.io; do
  for _ in $(seq 60); do
    [ "$(k get "crd/$crd" -o jsonpath='{.status.conditions[?(@.type=="Established")].status}' 2>/dev/null)" = True ] && break
    sleep 1
  done
  [ "$(k get "crd/$crd" -o jsonpath='{.status.conditions[?(@.type=="Established")].status}')" = True ] || { echo "CRD $crd not Established" >&2; exit 1; }
done
k apply -f deploy/argocd/tenant-rbac.yaml
# Disable the permissive default project. Each tenant has an explicit project.
k apply -f - <<'YAML'
apiVersion: argoproj.io/v1alpha1
kind: AppProject
metadata: {name: default, namespace: argocd}
spec:
  sourceRepos: []
  destinations: []
  clusterResourceWhitelist: []
  namespaceResourceWhitelist: []
YAML
k -n argocd rollout status deployment/argocd-redis --timeout=300s
k -n argocd rollout status deployment/argocd-repo-server --timeout=300s
k -n argocd rollout status statefulset/argocd-application-controller --timeout=300s
