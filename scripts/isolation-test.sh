#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PWD/bin:$PATH"
for tool in docker kind kubectl python3; do command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }; done
kubectl --context kind-aegis -n kube-system rollout status daemonset/calico-node --timeout=60s
docker build -t aegis-probe:dev -f examples/probe/Dockerfile .
kind load docker-image --name aegis aegis-probe:dev
python3 scripts/isolation-test.py
