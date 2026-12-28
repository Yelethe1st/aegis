# Backstage

Aegis works with an existing Backstage instance if your organisation runs one.
Nothing in Aegis needs Backstage ([ADR 0025](adr/0025-backstage-portal.md)).

Backstage does two things for Aegis:
- the **catalog** lists every Aegis application and model and the team that
  owns it;
- a **template** asks for a new application by opening a pull request on the
  GitOps repository.

Backstage gets no Kubernetes credential. It reads Git and opens pull requests.
Argo CD applies what a reviewer merges.

```
Backstage template → pull request (two files) → CI + review → merge → Argo CD → Aegis
Git declarations → aegisctl catalog → gitops/catalog → Backstage catalog
```

## The catalog

Each `PlatformApplication` and `ModelDeployment` in `gitops/environments` has
one Component in `gitops/catalog/<namespace>/<name>.yaml`:

| Declaration | Component `spec.type` | `spec.lifecycle` |
| --- | --- | --- |
| `PlatformApplication` | `service` | `production` |
| `ModelDeployment` | `model-service` | `experimental` (ADR 0024) |

The Backstage entity namespace is the tenant namespace, so
`component:team-payments/hello` and `component:team-orders/hello` are
different entities. The owner is the group named after the tenant namespace,
`group:default/team-payments`.

An entity holds no image, replica count or environment. Releases, resizing and
promotion therefore never change the catalog. Only adding or removing a
declaration changes it.

Regenerate the catalog after adding or removing a declaration by hand:

```sh
make catalog    # aegisctl catalog --groups --out gitops/catalog gitops/environments/dev gitops/environments/prod
```

`make test` fails when `gitops/catalog` is out of date. `aegisctl catalog`
runs the same checks as `aegisctl validate` on every file it reads. It
overwrites and deletes only files it generated. A file you wrote by hand
stops it with an error.

`--groups` also writes a Group per tenant to `gitops/catalog/groups/`. Leave it
off if your groups come from your identity provider (for example GitHub org
data), and name those groups after your tenant namespaces.

## The template

`deploy/backstage/templates/platform-application/template.yaml` asks for:
- a name;
- a tenant namespace;
- an image pinned by digest;
- a port;
- a replica count.

It then opens a pull request that adds exactly two files:

- `gitops/environments/dev/<namespace>/<name>.yaml`, the `PlatformApplication`;
- `gitops/catalog/<namespace>/<name>.yaml`, its catalog entity, the same
  bytes `aegisctl catalog` would write.

Each tenant directory is an Argo CD Directory source, so the new file needs
no index edit. CI on the pull request is the gate:
- `make manifests`: kubeconform against the CRD;
- `make test`: includes the catalog check;
- `make test-promotion`: the dev cluster's Kyverno policies, and a check that
  the team signed the image.

Promote to prod afterwards with a separate reviewed commit, as for any
application ([environments and promotion](../gitops/README.md)).

## Connecting your Backstage

1. Add the backend modules, as the Backstage docs install them:
   `@backstage/plugin-catalog-backend-module-github` (discovery) and
   `@backstage/plugin-scaffolder-backend-module-github` (the pull request
   action).
2. Create a GitHub App and install it **on the GitOps repository only**, with:
   - Contents: read and write;
   - Pull requests: read and write;
   - Metadata: read.

   Store its credentials outside Git.
3. Merge [`deploy/backstage/app-config.aegis.yaml`](../deploy/backstage/app-config.aegis.yaml)
   into your app-config. Change the organisation, repository filter, template
   URL and the template's `repoUrl` to your GitOps repository.
4. Protect the default branch and add a `CODEOWNERS` entry per tenant
   directory, so the owning team must approve its own changes. Backstage does
   not stop a user from proposing a change in another team's namespace.
   Review, CI, Argo CD's AppProjects and Kubernetes RBAC stop it from being
   applied.

## Limits

- The catalog shows what is declared, not what runs. Readiness and alerts
  come with the read-only Aegis API (phase 3), not a Backstage Kubernetes
  credential.
- The GitHub App opens the pull request, not the requester. Reviewers must
  confirm who asked.
- No ModelDeployment template yet: Argo CD does not sync ModelDeployments yet.

What has been run is in [Backstage validation](validation-backstage.md).

References: Backstage docs:
- Descriptor Format of Catalog Entities;
- Writing Templates;
- Builtin actions;
- GitHub Discovery;
- GitHub Apps;
- Catalog Configuration.

Also: Argo CD docs, Directory; ADR 0025.
