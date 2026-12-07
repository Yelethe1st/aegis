# ADR 0016: Secrets and workload identity

Status: accepted.

## Context

Applications had no way to receive credentials: tenants cannot read or
create Secrets, and every Pod ran as its namespace's `default`
ServiceAccount. The roadmap's Identity/secrets row asks for EKS workload
identity, External Secrets, Secrets Manager and a rotation experiment. ADR
0011 puts the cloud secret store in AWS Secrets Manager.

The External Secrets Operator (ESO) is the Kubernetes ecosystem's standard
bridge from an external secret store to Kubernetes Secrets. Its
multi-tenancy guide describes a "managed SecretStore per namespace": cluster
administrators own one store per tenant, and the provider's own access
control limits what each store can read. Its security guide recommends
turning off cluster-wide stores, scoping its token-creation permission to
named ServiceAccounts, and restricting who can write its resources.

## Decision

1. **API: `spec.secrets: [{name}]`.** Each entry names a secret in the
   tenant's store. Aegis reads the key `<namespace>/<name>` and mounts its
   keys as read-only files in `/var/run/secrets/aegis/<name>/`. Names are DNS
   labels of at most 56 characters (the volume name adds `secret-`), at most
   10 per application, checked by the CRD and the shared `Validate()`.
2. **Files, not environment variables.** The kubelet updates a mounted
   Secret in place (it is never mounted with `subPath`), so a rotated value
   reaches running Pods without a restart. Environment variables would be
   fixed for the life of the Pod. The files are mode 0440 with the Pod's
   `fsGroup` set to the application's user (10001), and only when the
   application has secrets, so other applications' Pods do not change.
3. **Aegis renders one ESO `ExternalSecret` per secret**, named
   `<app>.<secret>` (both are DNS labels, so names never collide), as
   unstructured content, as for Rollouts (ADR 0013). ESO publishes no tagged
   Go module for its API. The envtest suite loads the pinned release's CRD.
   The ExternalSecret is a controlled child, with deletion through the
   finalizer and removal when the secret is dropped from the spec. ESO owns
   the Secret it writes (`creationPolicy: Owner`), so garbage collection
   removes it. Aegis writes every field the CRD would default, so a rerun
   writes nothing.
4. **One platform-owned SecretStore per tenant, named `aegis`.** The
   controller learns its name from `--secret-store`. Tenants can read
   ExternalSecrets and SecretStores in their namespace but cannot write
   them. A tenant that could would choose its own key, store or identity.
   Secrets stay unreadable to developers: only the application's Pods mount
   them.
5. **Readiness includes the secrets.** An application is Ready only when
   every ExternalSecret reports `Ready` for its current generation. ESO's
   status has no `observedGeneration`; its `syncedResourceVersion` starts
   with the generation it last synced, and Aegis compares that. A secret the
   store refuses makes the application `ReconcileFailed` with ESO's reason,
   and its message is reported before the workload's replica counts, which
   would only say that Pods are not starting.
6. **Every application gets its own ServiceAccount**, named after it, with
   no token mounted. Pods no longer share the namespace's `default`
   identity. On EKS, that is what a Pod Identity association binds an IAM
   role to, so an application can later be given AWS permissions of its own.
   Aegis refuses to adopt an existing ServiceAccount of the same name.
7. **Kind lab: ESO v2.15.0 and a dev-mode Vault v2.2.2**, each installed from
   its Helm chart pinned by the digest in its repository's index. ESO is
   hardened as its security guide recommends:
   - no ClusterSecretStores, ClusterExternalSecrets, cluster generators or
     PushSecrets;
   - no blanket `serviceaccounts/token` permission. Each tenant grants ESO
     token creation for its own `aegis-secrets` ServiceAccount and no other.

   Each tenant's store logs in to Vault through Vault's Kubernetes auth as
   that ServiceAccount, with the `vault` audience. Vault's role for the
   tenant accepts only that ServiceAccount in that namespace, and its policy
   reads only `secret/<tenant>/*`. The boundary is enforced by Vault, not by
   Aegis's key naming. A NetworkPolicy admits only ESO to Vault.
8. **EKS: AWS Secrets Manager**, following ESO's AWS guidance:
   - ESO runs with its own EKS Pod Identity, which may only assume the
     tenants' secret roles.
   - Each tenant's store names its tenant's role, with
     `sessionTagsPolicy: Simple`, which tags the session with the
     ExternalSecret's namespace.
   - Each tenant role trusts only ESO's role, only for a session tagged
     with its own namespace (`aws:RequestTag/esoNamespace`).
   - Each tenant role reads only secrets named `<tenant>/*`.

   Terraform creates the roles and the Pod Identity association
   (`infrastructure/modules/platform/secrets.tf`), tested offline with mocked
   providers.

## Accepted deviations

- **Dev-mode Vault in the lab.** It keeps everything in memory, is unsealed
  with a root token, and forgets its configuration when its Pod restarts.
  `make secrets-up` reconfigures it on every run. It stands in for the cloud
  store so the lab can show per-tenant enforcement at the provider. The
  root token is random, kept in a Secret in the `vault` namespace, and
  passed to Helm in a private values file. It is never printed.
- **Plain HTTP between ESO and the lab Vault.** Dev mode serves no TLS. The
  traffic stays inside the cluster, and the Vault NetworkPolicy admits only
  ESO. Secrets Manager on EKS is always HTTPS.
- **The Vault image is set over the chart's default.** Chart v0.34.1 is the
  newest release at least two weeks old, and its default image is older
  than Vault v2.2.2. The install checks that the render uses the pinned
  image.
- **Placeholder account and region in `config/secrets/eks`.** The EKS
  overlay has never been applied (ADR 0011). The role ARNs come from
  Terraform's `tenant_secret_role_arns` output at the first apply.

## Accepted limitations

- **Tenant-level, not application-level, scoping.** Any application in a
  tenant can mount any of the tenant's secrets. A store per application, or
  Vault roles bound to application ServiceAccounts, would narrow this.
- **Rotation reaches files only.** An application must re-read the file to
  pick up a new value. Aegis does not restart Pods on rotation.
- **Rotation delay.** A new value takes up to the refresh interval (one
  hour by default, 15 seconds in the lab) to reach the Secret. The kubelet's
  periodic sync then takes about a minute more to reach the files.
- **ServiceAccount names are taken.** An application can't be named after a
  ServiceAccount that already exists in its namespace, such as `default`,
  `developer` or `aegis-secrets`.
- **Applying the identity change rolls every Pod once**, because their
  ServiceAccount changes from `default` to the application's own.

## Consequences

- CI runs `make secrets-up` and `make test-secrets` after the gateway stage.
- The isolation suite checks ExternalSecret and SecretStore read access and
  denied writes in both tenants, and denied PushSecrets, token requests and
  reads of the Vault namespace's secrets.
- The secrets suite checks:
  - the mount and the application's own ServiceAccount;
  - rotation without a restart, timed;
  - a tenant's store refusing another tenant's key;
  - ESO's token permission limited to each tenant's store identity;
  - cleanup when a secret is dropped.
