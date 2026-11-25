#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PWD/bin:$PATH"
for tool in docker kind kubectl git python3 curl shasum; do command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }; done
./scripts/install-argocd.sh
docker build -t aegis-git:dev -f examples/git-server/Dockerfile .
kind load docker-image --name aegis aegis-git:dev
kubectl --context kind-aegis apply -f deploy/argocd/git-fixture.yaml
kubectl --context kind-aegis -n argocd rollout status deployment/aegis-git --timeout=120s
python3 scripts/gitops.py seed
python3 scripts/gitops.py publish
kubectl --context kind-aegis apply -k gitops/argocd
python3 scripts/gitops.py wait
