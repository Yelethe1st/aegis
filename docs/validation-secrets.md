# Secrets and workload identity validation — 7 December 2026

## Environment

- macOS arm64, Docker 28.5.1, Kind 0.31.0, Kubernetes 1.35.0, Calico, two
  nodes.
- External Secrets Operator v2.15.0 and a dev-mode Vault v2.2.2 (chart
  0.34.1), installed by `make secrets-up`.
- Docker shared the host with an unrelated nine-container project.
- No cloud resources were used.

Decisions: [ADR 0016](adr/0016-secrets-and-workload-identity.md).

## Passed

All stages passed in CI order on a freshly created cluster:

| Stage | Specs |
| --- | --- |
| `make test-lifecycle` | 7 |
| `make test-isolation` | 9 |
| `make test-observability` | 7 |
| `make test-delivery` | 6 |
| `make test-scaling` | 8 |
| `make test-gateway` | 5 |
| `make test-secrets` | 5 |
| `make test-gitops` | 9 |

`make test` adds envtest coverage against the pinned ExternalSecret CRD:
- Every application gets its own ServiceAccount with no token mounted, and
  Aegis refuses to adopt an existing one of the same name.
- Each listed secret becomes an ExternalSecret `<app>.<secret>` reading
  `<namespace>/<secret>` from the `aegis` store, mounted read-only at
  `/var/run/secrets/aegis/<secret>` with mode 0440 and `fsGroup` 10001. A
  second reconcile changes nothing.
- The application is Ready only once every ExternalSecret has synced its
  current generation, and `ReconcileFailed` with the store's reason when
  one fails.
- Dropping a secret removes its ExternalSecret; the finalizer removes them
  all.
- A canary's Rollout gets the same identity and mounts.
- Without the operator, an application with secrets is `ReconcileFailed`
  and gets no workload.

`make infra-check` runs the offline Terraform tests for the EKS side: ESO's
Pod Identity role may assume only the tenants' secret roles, each tenant
role trusts only a session tagged with its own namespace and reads only
`secret:<tenant>/*`, and a bad tenant name is rejected.

## Secrets exercise

| Check | Result |
| --- | --- |
| Secret mounted in `team-payments` | File digest equals the value's; Pods run as the application's ServiceAccount; ESO owns the Secret, Aegis owns the ExternalSecret |
| Rotation | Secret updated 15 s after the write to Vault; the file in the running Pod 1 m 15 s after it (1 m 20 s in the full run); no restart (refresh interval 15 s) |
| `team-orders`' store asked for a `team-payments` key | `Ready=False` (`SecretSyncedError`), and no Secret written in 20 s; `team-payments`' own store reads the same key, as a control |
| An application in `team-orders` listing a `team-payments` secret name | `ReconcileFailed`: the name resolves to `team-orders/<name>`, which does not exist |
| ESO's token permission (SubjectAccessReview) | Allowed for each tenant's `aegis-secrets` ServiceAccount; denied for `default`, `developer` and the sample application's ServiceAccount in both tenants, and for the Aegis controller's |
| Secret dropped from the spec | ExternalSecret removed, then the Secret by garbage collection |

The values are random, compared by SHA-256 digest inside the Pod
(`hello digest`), and never printed.

The isolation suite checks, in both tenants, that developers can read
their own ExternalSecrets and SecretStores but not the other tenant's, and
cannot create or patch them, create PushSecrets, request ServiceAccount
tokens or read secrets in the `vault` namespace.

## Issues found and fixed

- **`secrets-up` waited on an unsupported rollout.** Vault's chart uses the
  `OnDelete` StatefulSet strategy, which `kubectl rollout status` refuses.
  The script now waits for the `vault-0` Pod to be Ready.
- **A trailing newline failed the digest comparison.** The helper now trims
  the command's output.
- **Host overload broke the first lab.** An unrelated project's test run
  started dozens of database containers; the Kind control plane lost its
  leader election and webhooks were refused. The lab was recreated after it
  finished.

## Not validated

- Secrets Manager and Pod Identity on a real EKS cluster (Terraform is
  tested offline only).
- Rotation at the default one-hour refresh interval.
- Vault outside dev mode (storage, TLS, unsealing).
- Application-level secret scoping (any application in a tenant can mount
  any of its secrets; ADR 0016).
