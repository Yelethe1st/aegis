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
seeded from `gitops/environments`. Each tenant has one directory that Argo CD
reads as plain manifests (a Directory source, not a Kustomize root), one file per
declaration: adding an application is adding a file, with no index to edit, so a
reviewed pull request from a template is self-contained. A `kustomization.yaml` in
a fixture seeded before this layout is excluded, not applied.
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
`make test-gitops` exercises this with a tag-only image. A fixture seeded before
[ADR 0010](../docs/adr/0010-environments-and-promotion.md) still declares
`aegis.local/hello:dev` (or, older still, `aegis-hello:dev`). Copy the current
`gitops/environments` into `.local/gitops/repo/environments`, commit and publish;
do not reset its history.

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

## Environments and promotion

Each environment is a cluster with its own Argo CD, which syncs only its own
folder ([ADR 0010](../docs/adr/0010-environments-and-promotion.md)):

| Environment | Cluster | Declarations | Argo CD configuration and source |
| --- | --- | --- | --- |
| dev | the Kind lab | `environments/dev/<team>` | `argocd/dev`: the local Git fixture |
| prod | EKS (not yet created) | `environments/prod/<team>` | `argocd/prod`: this public GitHub repository, `main` |

Both environments run each team's signed release from GHCR, by digest. To
promote a release:

1. Release the team's app (its release workflow publishes and signs it), then
   put the published index digest in `environments/dev/<team>/application.yaml`.
2. Once it is healthy in dev, copy the same image line into
   `environments/prod/<team>/application.yaml` in a separate, reviewed commit.
   Roll back by reverting that commit.

`make test-promotion` runs in CI and fails unless every declaration in both
environments passes that cluster's admission policies, the team's signature
check included (the same Kyverno policy files the clusters enforce), and every
prod image was declared for the same team in dev first. It needs network access
to GHCR and Sigstore, and full Git history.

Prod's Argo CD reads a public repository, so it needs no repository credential.
A private repository would need a read-only credential provisioned through a
secret-management workflow; do not commit credentials or disable TLS
verification. Apply `argocd/prod` as the prod cluster's administrator. Argo CD
Core does not enforce host-side review controls: configure branch protection
and required reviews in GitHub once there is more than one maintainer.

Prod has not been synced yet: the EKS cluster is the AWS milestone. SSO and
ECR publication remain separate roadmap items.

## Official references

- [Git daemon service controls](https://git-scm.com/docs/git-daemon)
- [Argo CD Core](https://argo-cd.readthedocs.io/en/stable/operator-manual/core/)
- [Projects](https://argo-cd.readthedocs.io/en/stable/user-guide/projects/)
- [Automated sync and pruning](https://argo-cd.readthedocs.io/en/stable/user-guide/auto_sync/)
- [Custom resource health](https://argo-cd.readthedocs.io/en/stable/operator-manual/health/)
- [Declarative setup](https://argo-cd.readthedocs.io/en/stable/operator-manual/declarative-setup/)
- [Kyverno CLI apply](https://kyverno.io/docs/kyverno-cli/reference/kyverno_apply/)
