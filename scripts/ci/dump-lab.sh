#!/usr/bin/env bash
# Prints the lab state after a failed e2e run. Each command may fail when its
# add-on is not part of the shard, so none of them stops the dump.
set -uo pipefail

kubectl --context kind-aegis get pods -A -o wide
# Warning events carry the reason behind ImagePullBackOff, FailedCreate
# and admission denials.
kubectl --context kind-aegis get events -A --field-selector type=Warning --sort-by=.lastTimestamp | tail -60
kubectl --context kind-aegis get validatingpolicies.policies.kyverno.io
kubectl --context kind-aegis get networkpolicy,resourcequota -A
kubectl --context kind-aegis -n argocd get applications -o yaml
kubectl --context kind-aegis -n argocd logs statefulset/argocd-application-controller --tail=100
kubectl --context kind-aegis -n kube-system logs -l k8s-app=calico-node --tail=50
kubectl --context kind-aegis -n aegis-system logs deployment/aegis-controller --tail=150
kubectl --context kind-aegis -n monitoring logs deployment/kube-prometheus-stack-operator --tail=50
kubectl --context kind-aegis -n monitoring logs statefulset/prometheus-kube-prometheus-stack-prometheus -c prometheus --tail=50
kubectl --context kind-aegis get rollouts.argoproj.io,analysisruns.argoproj.io -A -o yaml
kubectl --context kind-aegis -n argo-rollouts logs deployment/argo-rollouts --tail=100
kubectl --context kind-aegis get hpa -A -o wide
kubectl --context kind-aegis -n kube-system logs deployment/metrics-server --tail=50
kubectl --context kind-aegis get gateways.gateway.networking.k8s.io,httproutes.gateway.networking.k8s.io,certificates.cert-manager.io -A -o yaml
kubectl --context kind-aegis -n envoy-gateway-system logs deployment/envoy-gateway --tail=100
kubectl --context kind-aegis get externalsecrets.external-secrets.io,secretstores.external-secrets.io -A
kubectl --context kind-aegis -n external-secrets logs deployment/external-secrets --tail=100
kubectl --context kind-aegis -n opencost logs deployment/opencost --tail=100
# Report names and counts only: report contents can name a finding's file.
kubectl --context kind-aegis get vulnerabilityreports.aquasecurity.github.io,configauditreports.aquasecurity.github.io,exposedsecretreports.aquasecurity.github.io -A
kubectl --context kind-aegis -n trivy-system get jobs,pods
kubectl --context kind-aegis -n trivy-system logs deployment/trivy-operator --tail=100
