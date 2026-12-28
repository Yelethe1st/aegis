# Backstage integration validation: 28 December 2026

## Environment

- macOS arm64, Docker 28.5.1, Kind 0.31.0, Kubernetes 1.35.0, Calico, two
  nodes; Argo CD Core 3.5.7 from `make gitops-up`.
- Backstage docs read for release 1.57 (1.58.0 of 2026-12-15 is under two
  weeks old).
- No Backstage instance, GitHub App, cloud account or credential was used.

Decisions: [ADR 0025](adr/0025-backstage-portal.md). Guide:
[Backstage](backstage.md).

## Passed

| Check | Result |
| --- | --- |
| `make generate manifests test` | Pass. kubeconform reads the tenant directories file by file: 158 resources, 154 valid, 4 skipped, 0 invalid |
| `TestCatalog`, `TestCatalogRejects` | One entity per declaration, and environments merged. `--check` reports a hand edit and a removed declaration. A hand-written file is never replaced. Rejects an invalid declaration, two documents in one file, the same name as two kinds, and an empty tree |
| `TestRepositoryCatalogIsCurrent` | `gitops/catalog` matches `gitops/environments` (4 entities) |
| `TestBackstageTemplate` | The template is `scaffolder.backstage.io/v1beta3` with exactly two steps (`fetch:template`, `publish:github:pull-request`). Every parameter it uses is declared. Rendering the skeleton gives exactly two files: a declaration that passes both `aegisctl validate` layers, and an entity byte-identical to `aegisctl catalog`'s. Changing the skeleton's lifecycle made the test fail |
| `make test-promotion` | The dev and prod directories, read as plain files, pass the Kyverno and signature gate. Every prod image was declared in dev first |
| `make gitops-up test-gitops` | 9 of 9 specs passed (111 s) with the Applications as Directory sources. The fixture in use predates this layout and still has `kustomization.yaml` files: Argo CD excluded them, and both Applications reached Synced/Healthy. The prune spec added a declaration by adding one file, with no index edit, then pruned it on revert |

## Not verified

- **A running Backstage.** The template and entities were not loaded into
  Backstage, and the scaffolder's real Nunjucks renderer did not run (the
  unit test substitutes plain `${{ values.x }}` expressions instead).
  - A Backstage 1.57.0 app was created with `@backstage/create-app@0.9.4` in
    a container.
  - Its `yarn install` failed when the Docker VM shared with the Kind lab ran
    out of disk.
  - The host's Node.js 26.0.0 is below the 26.13 minimum that version checks
    for.
- **GitHub discovery and a real pull request.** These need a GitHub App
  installed on the repository.
- **A GitOps fixture created fresh in the new layout.** CI's core shard
  seeds one from scratch on every run.
