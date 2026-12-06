#!/usr/bin/env bash
# Installs the Kind lab's Gateway stage (ADR 0015), each piece from its pinned,
# checksummed release (deploy/gateway/release.env): cert-manager, Envoy
# Gateway with the Gateway API CRDs it bundles, the platform Gateway and lab
# CA (config/gateway), and, when Argo Rollouts is installed (make
# delivery-up), its Gateway API traffic-router plugin. Then restarts the
# Aegis controller so it starts publishing exposed applications. Lab only:
# every call names the kind-aegis context.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PWD/bin:$PATH"
for tool in docker kind kubectl curl shasum; do command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }; done
k() { kubectl --context kind-aegis "$@"; }
k get deployment/aegis-controller -n aegis-system >/dev/null

# shellcheck source=../deploy/gateway/release.env
. deploy/gateway/release.env
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
fetch() { # url sha256 output
  curl --fail --silent --show-error --location --retry 3 "$1" -o "$3"
  [ "$(shasum -a 256 "$3" | awk '{print $1}')" = "$2" ] || { echo "checksum mismatch: $1" >&2; exit 1; }
}
images_in() { # manifest: every container image, quotes stripped; the CRD schemas' value-less "image:" keys skipped
  awk '($1 == "image:" && NF == 2) || ($1 == "-" && $2 == "image:" && NF == 3) {print $NF}' "$1" | tr -d '"' | sort -u
}
wait_established() {
  for crd in "$@"; do
    for _ in $(seq 60); do
      [ "$(k get "crd/$crd" -o jsonpath='{.status.conditions[?(@.type=="Established")].status}' 2>/dev/null)" = True ] && break
      sleep 1
    done
    [ "$(k get "crd/$crd" -o jsonpath='{.status.conditions[?(@.type=="Established")].status}')" = True ] || { echo "CRD $crd not Established" >&2; exit 1; }
  done
}

echo '--- cert-manager'
fetch "https://github.com/cert-manager/cert-manager/releases/download/$CERT_MANAGER_VERSION/cert-manager.yaml" "$CERT_MANAGER_SHA256" "$work/cert-manager.yaml"
# shellcheck disable=SC2046 # one image reference per word
./scripts/kind-preload.sh $(images_in "$work/cert-manager.yaml")
k apply --server-side --field-manager=aegis-gateway-bootstrap -f "$work/cert-manager.yaml"
k label namespace cert-manager pod-security.kubernetes.io/enforce=restricted --overwrite
wait_established certificates.cert-manager.io clusterissuers.cert-manager.io
for d in cert-manager cert-manager-cainjector cert-manager-webhook; do
  k -n cert-manager rollout status "deployment/$d" --timeout=300s
done

echo '--- Envoy Gateway'
fetch "https://github.com/envoyproxy/gateway/releases/download/$ENVOY_GATEWAY_VERSION/install.yaml" "$ENVOY_GATEWAY_SHA256" "$work/envoy-gateway.yaml"
# The proxy image is Envoy Gateway's built-in default, not in the manifest.
# shellcheck disable=SC2046
./scripts/kind-preload.sh $(images_in "$work/envoy-gateway.yaml") "$ENVOY_PROXY_IMAGE"
k apply --server-side --field-manager=aegis-gateway-bootstrap -f "$work/envoy-gateway.yaml"
k label namespace envoy-gateway-system pod-security.kubernetes.io/enforce=restricted --overwrite
wait_established gatewayclasses.gateway.networking.k8s.io gateways.gateway.networking.k8s.io httproutes.gateway.networking.k8s.io
k -n envoy-gateway-system wait --for=condition=complete job/eg-gateway-helm-certgen --timeout=300s
k -n envoy-gateway-system rollout status deployment/envoy-gateway --timeout=300s

echo '--- platform Gateway and lab CA'
# cert-manager's webhook can refuse connections for a few seconds after its
# rollout reports available, so retry.
for attempt in $(seq 30); do
  if out=$(k apply --server-side --field-manager=aegis-bootstrap -k config/gateway 2>&1); then echo "$out"; break; fi
  [ "$attempt" -lt 30 ] || { echo "$out" >&2; exit 1; }
  sleep 2
done
k -n cert-manager wait --for=condition=Ready certificate/aegis-lab-ca --timeout=180s
k -n aegis-gateway wait --for=condition=Ready certificate/aegis-gateway --timeout=180s
k -n aegis-gateway wait --for=condition=Programmed gateway/aegis --timeout=300s

if k get namespace argo-rollouts >/dev/null 2>&1; then
  echo '--- Argo Rollouts Gateway API plugin'
  arch=$(k get nodes -o jsonpath='{.items[0].status.nodeInfo.architecture}')
  case "$arch" in
    amd64) sha=$ROLLOUTS_GATEWAY_PLUGIN_SHA256_AMD64 ;;
    arm64) sha=$ROLLOUTS_GATEWAY_PLUGIN_SHA256_ARM64 ;;
    *) echo "no pinned plugin checksum for $arch" >&2; exit 1 ;;
  esac
  # The Rollouts controller downloads the plugin at startup and refuses it
  # unless it matches the checksum.
  url="https://github.com/argoproj-labs/rollouts-plugin-trafficrouter-gatewayapi/releases/download/$ROLLOUTS_GATEWAY_PLUGIN_VERSION/gatewayapi-plugin-linux-$arch"
  k apply -f deploy/gateway/rollouts-plugin-rbac.yaml
  k -n argo-rollouts create configmap argo-rollouts-config --dry-run=client -o yaml \
    --from-literal=trafficRouterPlugins="- name: argoproj-labs/gatewayAPI
  location: $url
  sha256: $sha" | k apply --server-side --force-conflicts --field-manager=aegis-gateway-bootstrap -f -
  k -n argo-rollouts rollout restart deployment/argo-rollouts
  k -n argo-rollouts rollout status deployment/argo-rollouts --timeout=300s
fi

# The controller checks for HTTPRoute at startup.
k -n aegis-system rollout restart deployment/aegis-controller
k -n aegis-system rollout status deployment/aegis-controller --timeout=120s
echo 'Ready. Exposed applications: docs/exposure.md'
