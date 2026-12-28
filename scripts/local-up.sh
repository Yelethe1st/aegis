#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PWD/bin:$PATH"
for tool in docker kind kubectl curl shasum; do command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }; done
kind_version=$(kind version | awk '{print $2}')
case "$kind_version" in
  v0.[0-9].*|v0.1[0-9].*|v0.2[0-9].*|v0.30.*)
    echo 'Kind v0.31.0+ is required. Run make tools.' >&2; exit 1 ;;
esac
if ! kind get clusters | grep -qx aegis; then
  kind create cluster --name aegis --config deploy/kind/cluster.yaml --image kindest/node:v1.35.0@sha256:452d707d4862f52530247495d180205e029056831160e22870e37e3f6c1ac31f
fi
kind export kubeconfig --name aegis
./scripts/install-calico.sh
# Tenant images are built under aegis.local/, the lab-only registry host the
# admission policies allow; see docs/security/admission-policy.md.
docker build -t aegis-controller:dev .
docker build -t aegis.local/hello:dev -f examples/hello/Dockerfile .
kind load docker-image --name aegis aegis-controller:dev aegis.local/hello:dev
./scripts/install-kyverno.sh
# The whole Kind environment in one apply: CRD, controller, admission policies
# and sample tenants. Kyverno validates its policies through its own webhook,
# which can refuse connections for a few seconds after its rollout reports
# available (the Service endpoint and Calico routing lag the Pod), so retry.
for attempt in $(seq 60); do
  if out=$(kubectl --context kind-aegis apply --server-side --field-manager=aegis-bootstrap -k config/overlays/kind 2>&1); then
    echo "$out"
    break
  fi
  [ "$attempt" -lt 60 ] || { echo "$out" >&2; exit 1; }
  sleep 2
done
# Poll: some kubectl versions error while a new CRD has no status.conditions yet.
crd=crd/platformapplications.platform.aegishq.dev
for _ in $(seq 60); do
  [ "$(kubectl --context kind-aegis get "$crd" -o jsonpath='{.status.conditions[?(@.type=="Established")].status}' 2>/dev/null)" = True ] && break
  sleep 1
done
[ "$(kubectl --context kind-aegis get "$crd" -o jsonpath='{.status.conditions[?(@.type=="Established")].status}')" = True ] || { echo "$crd not Established" >&2; exit 1; }
kubectl --context kind-aegis rollout restart deployment/aegis-controller -n aegis-system
kubectl --context kind-aegis rollout status deployment/aegis-controller -n aegis-system --timeout=120s
# A policy only enforces once Kyverno has registered its webhook.
for p in aegis-application-images aegis-pod-images; do
  kubectl --context kind-aegis wait --for=jsonpath='{.status.conditionStatus.ready}'=true "validatingpolicy.policies.kyverno.io/$p" --timeout=120s
done
for tenant in team-payments team-orders; do
  kubectl --context kind-aegis -n "$tenant" wait --for=jsonpath='{.status.conditionStatus.ready}'=true \
    namespacedimagevalidatingpolicy.policies.kyverno.io/aegis-signed-images --timeout=120s
done
# Wait for each tenant's custom-resource quota accounting before admission.
for tenant in team-payments team-orders; do
  kubectl --context kind-aegis -n "$tenant" wait --for=jsonpath='{.status.used.count/platformapplications\.platform\.aegishq\.dev}' resourcequota/tenant-budget --timeout=360s
  kubectl --context kind-aegis -n "$tenant" wait --for=jsonpath='{.status.used.count/modeldeployments\.platform\.aegishq\.dev}' resourcequota/tenant-budget --timeout=360s
done
# Once Argo owns an application, Git is the only desired-state writer.
for tenant in payments orders; do
  if kubectl --context kind-aegis -n argocd get application "aegis-$tenant-dev" >/dev/null 2>&1; then
    echo "Argo CD manages team-$tenant/hello; skipping direct sample apply"
  else
    sample=config/samples/application.yaml
    [ "$tenant" = payments ] || sample=config/samples/orders.yaml
    kubectl --context kind-aegis apply --validate=strict -f "$sample"
  fi
done
for tenant in team-payments team-orders; do
  kubectl --context kind-aegis -n "$tenant" wait --for=create platformapplication/hello --timeout=180s
  kubectl --context kind-aegis -n "$tenant" wait --for=condition=Ready platformapplication/hello --timeout=180s
done
echo 'Ready. Run: kubectl --context kind-aegis -n team-payments port-forward service/hello 8080:8080'
