# ADR 0010: Environments are clusters; promotion is a reviewed Git change

Status: accepted.

## Context

Tenant applications are declared in Git and synced by Argo CD
([ADR 0002](0002-gitops-ownership.md)). Until now there was one environment,
`dev`, synced in the Kind lab from a local Git fixture, with lab-built
`aegis.local/` images. The roadmap needs staging/production promotion, and
the platform already has an EKS overlay ([environments](../environments.md)).

There are two common ways to separate environments: a cluster per
environment, or a namespace per environment in a shared cluster. Argo CD
supports both. Namespaces per environment would duplicate every tenant's
quota, RBAC, network and signing policies per environment, and weaken the
isolation between a team's dev and prod. Clusters per environment match the
existing Kind and EKS overlays.

## Decision

1. **One cluster per environment.** `dev` is the Kind lab and `prod` is the
   EKS cluster (the AWS milestone). Each runs its own Argo CD, which syncs
   only its own folder: `gitops/environments/dev` or
   `gitops/environments/prod`. Each team has one folder per environment.
2. **Every environment runs signed releases.** Dev declarations name the
   team's signed GHCR release by digest (`tenant-release.yaml`,
   [ADR 0009](0009-tenant-signing-identity.md)), the same artifact prod will
   run. The lab-built `aegis.local/` images stay for the imperative samples in
   `config/samples` and the e2e probes.
3. **Promotion is a commit** that copies a digest from a team's dev
   declaration to its prod declaration, reviewed like any other change.
   Rollback is a revert.
4. **A CI gate (`make test-promotion`) enforces it** before anything syncs:
   - every declaration in each environment passes that cluster's admission
     policies: the image rules from `config/overlays/<kind|eks>/policies` and
     the tenant's `aegis-signed-applications` policy, run with the Kyverno
     CLI against the real GHCR signatures. These are the same policy files
     the clusters enforce, so the gate and admission cannot drift;
   - every prod image was declared for the same team in dev first, in the
     current tree or anywhere in dev's Git history.
5. **Argo CD sources.** Prod's Argo CD reads the public GitHub repository
   (`gitops/argocd/prod`), which needs no repository credential. Dev's Argo CD
   keeps reading the local Git fixture (`gitops/argocd/dev`).

## Why dev departs from the standard

The standard is for every environment's Argo CD to read the hosted
repository. The Kind lab keeps the local fixture because the GitOps e2e
suite drives Argo CD with commits (scale, invalid spec, denied image, revert,
prune). Pushing those commits to the public repository from CI or a
developer machine would be slower, need write credentials and pollute
`main`. The fixture is seeded from `gitops/environments`, and an existing
fixture is moved forward with commits, never reset.

## Consequences

- Dev Pods now pull the teams' releases from GHCR, so the lab needs network
  access to GHCR, which signed admission already required. The releases are
  multi-platform, so they run natively on amd64 and arm64 Kind nodes.
- Prod cannot sync until the EKS cluster exists. Until then, its evidence is
  the promotion gate, kubeconform, and the rendered Argo CD configuration.
- The "dev first" rule trusts dev's Git history. Rewriting `main` could
  forge it; that is outside this repository's trust model (single
  maintainer, pushes to `main`), and branch protection is the fix once there
  are more contributors.
- The gate needs network access to GHCR and Sigstore and full Git history
  (`fetch-depth: 0`). A registry or Sigstore outage fails it closed.
- A staging environment is another folder and cluster with the same rules,
  promoted from dev, with prod then promoted from staging.
