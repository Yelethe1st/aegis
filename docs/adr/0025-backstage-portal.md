# ADR 0025: Backstage as an optional portal over Git

Status: accepted.

## Context

[ADR 0004](0004-capability-inventory-and-priorities.md) puts Backstage under
developer experience, after the CLI. Aegis now has a CLI, an assistant
(ADR 0017) and two declaration kinds. Teams that already run Backstage want
to see and create Aegis applications there.

Several rules constrain how that can work:
- Git is the source of truth. Argo CD applies what is merged (ADR 0010), and
  no Aegis client writes to a cluster.
- Tenant isolation, least privilege and secret redaction apply to every new
  client.

The usual ways of connecting Backstage to Kubernetes break those rules.

| Usual approach | Why it does not fit |
| --- | --- |
| The Kubernetes plugin | Needs a cluster credential held by Backstage (a ServiceAccount token, OIDC or cloud identity). One Backstage identity reads every tenant unless the plugin's permissions are tuned per user. |
| Templates that apply manifests or call a cluster API | Bypass review and Argo CD. |
| A hand-written `catalog-info.yaml` per application | Drifts from the declaration it describes. |

Facts checked against the Backstage docs (release 1.57; 1.58.0 of
2026-12-15 is under two weeks old):
- Catalog entities are `backstage.io/v1alpha1`. Templates are
  `scaffolder.backstage.io/v1beta3`.
- The GitHub entity provider's `catalogPath` accepts minimatch globs.
- `fetch:template` renders file names as well as contents.
- `publish:github:pull-request`
  (`@backstage/plugin-scaffolder-backend-module-github`) places workspace
  files at the same paths in the target repository.
- The catalog's default rules admit only Component, API and Location.

## Decision

1. **Backstage is optional.** Nothing in Aegis needs it. The integration is
   files, in `gitops/catalog` and `deploy/backstage`, that an existing
   Backstage instance reads. Aegis does not ship or run Backstage, and the
   Kind lab does not install one.

2. **The catalog is generated from the declarations.**
   - `aegisctl catalog` (`make catalog`) writes one Component per
     `PlatformApplication` or `ModelDeployment` to
     `gitops/catalog/<namespace>/<name>.yaml`, and with `--groups` one Group
     per tenant namespace.
   - It applies the same two-layer check as `aegisctl validate`.
   - The Backstage entity namespace is the tenant namespace, so two tenants
     can use the same application name. The owner is
     `group:default/<tenant namespace>`.
   - An entity holds only identity, kind and ownership. Nothing in it
     changes with a release, a resize or a promotion, so ordinary changes
     never touch the catalog.
   - A unit test fails when the committed catalog is not current.
   - Backstage discovers the files with the GitHub entity provider and the
     glob `/gitops/catalog/**/*.yaml`. One file per entity means adding an
     application never edits a shared index.

3. **Each tenant's GitOps directory is an Argo CD Directory source, not a
   Kustomize root.**
   - A template's pull request can only add files. Kustomize lists its
     resources by name and has no globs. Argo CD's Directory source reads
     every manifest in the path, so a new file is a new declaration.
   - `kustomization.yaml` is excluded, so fixtures seeded before this change
     keep working.
   - The promotion gate and kubeconform read the same files Argo CD does.

4. **The template writes Git, nothing else.**
   - `deploy/backstage/templates/platform-application` has two steps:
     `fetch:template` and `publish:github:pull-request`.
   - The pull request adds two files: the `PlatformApplication` in
     `gitops/environments/dev/<tenant>/<name>.yaml`, and its catalog entity,
     byte-identical to what `aegisctl catalog` writes. A unit test renders
     the skeleton and checks both.
   - The form's patterns are a convenience. The gate is CI on the pull
     request: kubeconform against the CRD, the catalog check, and the
     promotion gate (the environment's Kyverno policies and the team's
     keyless image signature).
   - Argo CD applies the declaration only after review and merge.
     Promotion to prod stays a separate reviewed commit (ADR 0010).

5. **Backstage holds no Kubernetes credential.** Its only credential is a
   GitHub App installed on the GitOps repository, with:
   - Contents: read and write;
   - Pull requests: read and write;
   - Metadata: read.

   `deploy/backstage/app-config.aegis.yaml` has no `kubernetes:` section.
   Runtime status in a portal comes later, through the read-only Aegis API
   that the user interface defines (phase 3), scoped per tenant. It will not
   come through a shared cluster credential.

## Consequences

- A developer can find every Aegis application and its owning team in
  Backstage, and can ask for a new application without a cluster
  credential. A reviewer sees exactly the two files that will change.
- The catalog shows what is declared, not what runs. Readiness, replicas
  and alerts are not in Backstage until the phase 3 API exists.
- Tenant boundaries are enforced after the pull request, by review, CI,
  Argo CD AppProjects and Kubernetes RBAC. Backstage itself does not stop a
  user from proposing an application in another team's namespace.
  Branch protection with CODEOWNERS per tenant directory makes the owning
  team the required reviewer. This repository has no protected branch and no
  GitHub teams, so adopters must configure both.
- The GitHub App opens the pull request, not the person who asked for it.
  The pull request says so, and reviewers must confirm the requester.
  Opening it with the signed-in user's GitHub token (`RepoUrlPicker` with
  `requestUserCredentials`) is the follow-up. It needs Backstage sign-in
  with GitHub.
- Deleting an application by hand, without regenerating the catalog, fails
  CI with a message that names `aegisctl catalog`.
- There is no ModelDeployment template yet. Argo CD does not yet sync
  ModelDeployments (its AppProjects admit only `PlatformApplication`), so a
  merged model would not be applied.

## Not yet verified

- Discovery through the GitHub entity provider, and a real pull request from
  a running Backstage. These need a GitHub App installed on the repository.
  [Validation](../validation-backstage.md) records what was run against a
  local Backstage instead.

## References

- Backstage docs:
  - Descriptor Format of Catalog Entities;
  - Well-known Annotations;
  - Writing Templates;
  - Builtin actions;
  - GitHub Discovery;
  - GitHub Apps;
  - Catalog Configuration (rules);
  - Kubernetes plugin configuration.
- Argo CD docs: Directory (`directory.recurse`, `include`, `exclude`).
- ADR 0004, ADR 0010, ADR 0017.
