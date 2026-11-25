#!/usr/bin/env bash
# Mutates only the disposable Kind sample namespace.
set -euo pipefail
if kubectl --context kind-aegis -n argocd get application aegis-payments-dev >/dev/null 2>&1; then
  echo 'Run the imperative lifecycle smoke test before enabling GitOps; use make test-gitops after adoption.' >&2
  exit 1
fi
k() { kubectl --context kind-aegis -n team-payments "$@"; }
k wait --for=condition=Ready platformapplication/hello --timeout=120s
k patch platformapplication hello --type=merge -p '{"spec":{"replicas":2}}'
for i in $(seq 1 60); do
  if [ "$(k get deployment hello -o jsonpath='{.spec.replicas}')" = 2 ]; then break; fi
  sleep 1
done
[ "$(k get deployment hello -o jsonpath='{.spec.replicas}')" = 2 ]
k rollout status deployment/hello --timeout=120s
# Losing an owned Service must converge without a duplicate application.
k delete service hello
for i in $(seq 1 60); do
  if k get service hello >/dev/null 2>&1; then break; fi
  sleep 1
done
k get service hello >/dev/null
# Restart the controller; desired state remains in Kubernetes.
kubectl --context kind-aegis -n aegis-system rollout restart deployment/aegis-controller
kubectl --context kind-aegis -n aegis-system rollout status deployment/aegis-controller --timeout=120s
k wait --for=condition=Ready platformapplication/hello --timeout=120s
# Finalizer cleanup must finish.
k delete platformapplication hello --timeout=90s
k wait --for=delete deployment/hello --timeout=90s
k wait --for=delete service/hello --timeout=90s
kubectl --context kind-aegis apply -f config/samples/application.yaml
k wait --for=condition=Ready platformapplication/hello --timeout=120s
echo 'PASS: scale, service recovery, controller restart, deletion and recreation'
