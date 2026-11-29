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
configMapGenerator:
  - name: argocd-cm
    behavior: merge
    files:
      - resource.customizations.health.platform.aegishq.dev_PlatformApplication=health.lua
YAML
k apply --server-side --field-manager=aegis-argocd-bootstrap -k "$work"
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
