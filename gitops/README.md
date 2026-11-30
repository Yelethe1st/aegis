# Aegis GitOps workflow

Argo CD owns `PlatformApplication` desired state from Git. Aegis owns the generated
Deployments, Services, finalizers and application status. Kubernetes owns the
underlying Pods and rollout mechanics. Generated children never belong in Git.

## Local demonstration

Prerequisites: the normal Kind lab tools and Git. No hosted repository,
GitHub credentials, cloud account or Argo CLI is required.

```sh
export KUBECONFIG=/tmp/aegis-gitops.kubeconfig
make local-up
# Run imperative lifecycle/isolation tests before handing desired state to Argo.
make gitops-up
make test-gitops
kubectl --context kind-aegis -n argocd get applications
```

`gitops-up` installs checksum-verified Argo CD Core 3.5.7, a local read-only Git
fixture, two AppProjects and two Applications. Argo CD's images are pulled on the
host with retries and loaded into Kind first (`scripts/kind-preload.sh`), and
their pull policy is set to `IfNotPresent`, so a registry hiccup cannot leave a
Pod in `ImagePullBackOff`. Core runs the reconciliation engine
without exposing an Argo API/UI or configuring SSO. ApplicationSet is inactive.
The platform's Kubernetes administrator manages Argo resources through kubectl.

The fixture is a **real local Git repository** at `.local/gitops/repo`, initially
seeded from `gitops/environments`. Each tenant has a self-contained Kustomize root.
The bootstrap preserves existing fixture history on repeat runs. Committed content
is published to the internal Git daemon; only Argo's repo-server can reach it under
the installed NetworkPolicy. There is no network Git push endpoint. Publishing uses
administrator `kubectl exec`, not tenant credentials. This is a disposable lab
transport, not a replacement for an authenticated hosted Git service.

To make a reviewed local change:

```sh
# Edit .local/gitops/repo/environments/dev/team-payments/application.yaml
# Inspect the diff before committing.
git -C .local/gitops/repo diff
git -C .local/gitops/repo add environments/dev/team-payments/application.yaml
git -C .local/gitops/repo commit -m 'Scale payments to two replicas'
make gitops-publish
go run ./hack/gitops-fixture wait
```

Publishing requires the `main` branch and rejects uncommitted changes. Argo follows the `main` branch, polls Git,
and automatically syncs and corrects drift. Publishing also requests a hard refresh
so the lab need not wait for a polling cycle. Each tenant's project permits only
its own namespace, the exact fixture URL and `PlatformApplication` resources.
The controller's Kubernetes RBAC independently limits writes to those declarations
in the two tenants. It cannot create Deployments or Services. The default Argo
project is disabled.

The fixture's server storage is ephemeral. If its Pod is recreated, run
`make gitops-publish` to restore the current committed repository.
Older published commit directories remain for in-flight readers until the Pod or
cluster is removed. `make local-down` deletes the cluster; local Git history is
retained in the ignored `.local/` directory.

## Health, drift and recovery

The custom Lua health check reports Healthy only when Aegis's status **and** Ready
condition observe the current generation. Pending/stale/deleting applications are
Progressing. InvalidSpec, ReconcileFailed and RolloutFailed are Degraded.
Zero replicas is a valid Healthy state once reconciled. Unit tests execute the
actual Lua script, and the integration test exercises invalid-spec health live.

A Synced application can still be Degraded: Git describes the desired state, while
Aegis reports whether that state is valid and available. Fix or revert the Git
commit, then publish. `make test-gitops` demonstrates scaling by commit, declarative
drift correction, an invalid declaration, recovery through Git revert and restoration
of the original replica count. It also tests Git-driven pruning with Aegis cleanup,
unapproved repositories/destinations
and verifies that generated children are not in Argo's tracked resource set.

A declaration the [admission policy](../docs/security/admission-policy.md) denies
never reaches the cluster. The sync for that revision fails with the policy
message, the Application stays OutOfSync and the previous version keeps running.
`make test-gitops` exercises this with a tag-only image. A fixture seeded before the
policy existed declares `aegis-hello:dev`. Commit the move to `aegis.local/hello:dev`
(matching `gitops/environments`) and publish; do not reset its history.

Revert Git to roll back an automated Application. An imperative cluster edit is
self-healed, and an imperative Argo rollback would conflict with the declared Git
revision. A manifest revert does not roll back databases or external side effects.

Auto-pruning is enabled, with `allowEmpty: false`. Removing a managed declaration
from a nonempty desired set permits its deletion and Aegis finalization. Empty
applications are guarded. Applications deliberately have no cascading-deletion
finalizer: deleting an Argo Application detaches it without implicitly deleting
its tenant workloads. Delete workload declarations through reviewed Git changes.

Do not run `make test-lifecycle` after Argo adoption; it deliberately mutates the
sample directly and now refuses to compete with GitOps. `local-up` also skips direct
sample application when the corresponding Argo Application exists.

For diagnosis, follow the [GitOps runbook](../docs/runbooks/gitops-not-healthy.md).

## Connecting a hosted repository

1. Commit the self-contained `gitops/environments` declarations to the chosen repo,
   with images published to a reachable registry and pinned by digest.
2. Update each exact `sourceRepos` URL in `argocd/projects.json`, and the matching
   Application `repoURL`, `targetRevision` and `path` in `argocd/applications.json`.
   Paths in a repository containing this whole project start with `gitops/`;
   the local fixture exports only its contents, so its paths start with `environments/`.
3. For a private repository, provision a read-only repository credential through a
   secret-management workflow. Do not commit credentials. Configure TLS trust as
   required; do not disable verification to make it work.
4. Apply the reviewed projects and Applications as platform administrator. Configure
   protected branches/required PR reviews in the Git host. Argo Core does not enforce
   those host-side review controls itself.

Hosted Git authentication, promotion to staging/production, ECR publication/OIDC,
SSO and image admission remain separate roadmap milestones. This lab does not claim
those controls are configured or verified.

## Official references

- [Git daemon service controls](https://git-scm.com/docs/git-daemon)
- [Argo CD Core](https://argo-cd.readthedocs.io/en/stable/operator-manual/core/)
- [Projects](https://argo-cd.readthedocs.io/en/stable/user-guide/projects/)
- [Automated sync and pruning](https://argo-cd.readthedocs.io/en/stable/user-guide/auto_sync/)
- [Custom resource health](https://argo-cd.readthedocs.io/en/stable/operator-manual/health/)
- [Declarative setup](https://argo-cd.readthedocs.io/en/stable/operator-manual/declarative-setup/)
