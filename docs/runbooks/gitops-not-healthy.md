# GitOps application not healthy

Start with the Argo Application and the Aegis declaration, because sync and workload
health describe different failures:

```sh
kubectl --context kind-aegis -n argocd get applications
kubectl --context kind-aegis -n argocd get application aegis-payments-dev -o yaml
kubectl --context kind-aegis -n team-payments get papp hello -o yaml
```

- **Unknown / ComparisonError:** inspect repository URL, revision, path and repo-server
  logs. In the lab, the Git fixture uses native `git://` transport. Its emptyDir is
  lost when its Pod is recreated; republish committed history with
  `make gitops-publish`. Ensure the repo-server is allowed by the
  fixture's NetworkPolicy. Do not grant tenant Pods access to the Git transport.
- **InvalidSpecError:** inspect AppProject source and destination restrictions.
  Correct the reviewed Application or repository configuration. Do not widen the
  project to wildcard repositories/namespaces as a troubleshooting shortcut.
- **OutOfSync / SyncFailed:** inspect `status.operationState` and conditions. Check
  CRD availability, quota accounting and Argo controller RBAC. It intentionally
  cannot deploy Services, Deployments or cluster-scoped resources from the tenant
  repository; only PlatformApplication declarations are supported.
  `admission webhook "vpol.validate.kyverno.svc-fail" denied the request` means the
  image broke the [admission policy](../security/admission-policy.md). Pin a digest
  from the approved registry in Git, or revert the commit; the previous version
  keeps running. `READY` false in `kubectl get validatingpolicies` means Kyverno
  is not enforcing, and tenant Pod creation fails closed.
- **Synced / Progressing:** Aegis has not observed the current generation, or the
  desired Deployment revision is still rolling out. Inspect Deployment/Pod events.
  Do not interpret Synced as proof of readiness.
- **Synced / Degraded:** inspect Aegis's Ready reason/message. InvalidSpec indicates
  a bad declaration; ReconcileFailed indicates an API/ownership problem; RolloutFailed
  indicates the native Deployment progress deadline was exceeded. Use the
  [application runbook](application-not-ready.md) for workload diagnostics.

Recover by committing a correction or reverting the failing Git commit, then
publishing. The local commands are:

```sh
git -C .local/gitops/repo log --oneline -n 5
git -C .local/gitops/repo revert <failing-commit>
make gitops-publish
go run ./hack/gitops-fixture wait
```

An imperative application edit is overwritten by Argo self-heal. Rollback is not
a database restore. Avoid removing finalizers to bypass cleanup; investigate
controller logs and owned objects first.

Argo Core exposes no public UI/API in this lab. Use kubectl as platform administrator.
These commands target only the disposable Kind context; hosted/cloud operations
need their own context, repository credentials and operational procedure.
