# Local GitOps validation — 18 November 2026

Environment: macOS arm64, Kubernetes 1.35.0 in two-node Kind 0.31.0, Calico 3.32.0,
Argo CD Core 3.5.7. A dedicated temporary kubeconfig targeted only `kind-aegis`.
A real local Git repository was served through a read-only native Git daemon.
No hosted repository was created, pushed or configured, and no cloud resources
were provisioned.

## Passed checks

- Go race tests and vet, controller/CLI builds, and Kustomize rendering.
- Twelve Lua health cases executing the installed script's source: missing status
  or generation, stale status/condition, readiness, zero replicas, three failure
  reasons, progressing/unknown state and deletion.
- Checksum-verified Argo Core installation, restrictive tenant RBAC and AppProjects.
- Both Applications synchronized the exact local Git commit and became Healthy.
- Argo identity could create declarations in the two tenant namespaces, but could
  not create them in `default`, nor create tenant Deployments or Services.
- A Git commit changed payments from one to two replicas; the generated Deployment
  converged. A manual edit to three replicas was corrected by Argo self-heal.
- An invalid CPU request/limit declaration became Synced/Degraded. A Git revert
  restored Healthy; a second revert restored one replica. Orders remained Healthy.
- Adding a zero-replica application and reverting that commit pruned its declaration.
  Aegis finalization removed its Deployment and Service.
- A payments Application targeting orders was rejected by the AppProject. An
  unapproved repository was independently rejected before deployment.
- Argo's tracked resource sets contained only PlatformApplication declarations.
- Repeated GitOps bootstrap retained commit history and returned both Applications
  to Synced/Healthy. Re-running `local-up` skipped direct application of both
  Argo-owned declarations and completed readiness checks successfully.

Final integration result:

```text
PASS GitOps: commits, self-heal, Degraded health, Git revert, prune, project denials, ownership boundary
```

## Issues resolved

The initial static HTTP fixture did not support Argo's ref discovery. The final
fixture uses the native Git protocol with receive-pack disabled by default.
Publishing uses staging directories and an atomic switch, preserving previously
published snapshots for existing readers.

The first negative test assumed one rejection phrase for both source and destination
errors. Argo correctly rejected the destination with an `InvalidSpecError` about
allowed destinations. The assertion now distinguishes those errors, and the full
suite passed on rerun.

The bootstrap now waits for declaration creation as well as readiness, and skips
direct application when Argo owns the desired state. This avoids a second writer
or an immediate NotFound during initial Git reconciliation.

## Limits

The Git fixture is a lab transport, not hosted Git authentication, mandatory PR
review, promotion approvals or production artifact delivery. Hosted CI has not run
in this session. ECR/OIDC, immutable registry images, staging/production promotion,
SSO, canary delivery, data rollback and cloud deployment remain separate milestones.

The earlier [tenant-isolation evidence](validation.md) remains the evidence for
cross-node network enforcement and quota tests. This milestone adds GitOps tests;
it does not replace those boundaries with claims about hosted/cloud security.

Run `make local-up`, `make gitops-up`, then `make test-gitops` to reproduce. The
integration test leaves the fixture at a healthy one-replica state with its audit
history intact. The disposable cluster is removed after validation; local fixture
history stays under ignored `.local/gitops/repo`.
