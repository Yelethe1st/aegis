# ADR 0021: PostgreSQL databases through CloudNativePG

Status: accepted.

## Context

Every application Aegis runs is stateless. The roadmap's Data row is "Not
implemented", [ADR 0004](0004-capability-inventory-and-priorities.md) lists
stateful services as P1/P2 ("PostgreSQL or a managed relational database ...
migrations, ... persistence, ... secrets. Database-specific backup, restore
and consistency"), [ADR 0006](0006-operating-scenarios-and-evidence.md) names
"Database unavailable" as a scenario with RTO/RPO evidence, and
[ADR 0003](0003-platform-scope-and-architecture.md) gives Aegis database
restore. ADR 0003 also says Aegis integrates mature controllers instead of
reimplementing them.

Running PostgreSQL well on Kubernetes means failover, replication, WAL
archiving, point-in-time recovery and certificate management. The standard
answer is an operator. [CloudNativePG](https://cloudnative-pg.io) (CNPG) is
Apache-2.0, manages PostgreSQL directly from the Kubernetes API (no external
failover manager), backs up through a plugin interface, and publishes its API
types as a separate Go module (`github.com/cloudnative-pg/api`).

## Decision

1. **CNPG runs the databases; Aegis declares them.** A `spec.database` on the
   application makes Aegis generate a CNPG `Cluster` named `<app>-db` in the
   application's namespace, with a controller reference, like every other
   child. Aegis imports CNPG's API module, the standard Kubebuilder way to use
   another operator's types. (Rollouts and ExternalSecrets are unstructured
   because neither project publishes a small API module: ADR 0013, ADR 0016.)
   The envtest suite loads the pinned release's CRDs.
   - A hand-written StatefulSet would reimplement failover and backups.
   - A managed database (RDS through ACK or Crossplane) has no Kind lab and
     is EKS-only; it stays an option for EKS (Limitations).
2. **API.** `spec.database` has:
   - `storage`, the volume size of each instance (required; it can grow but
     not shrink);
   - `instances`, 1 to 3 (default 1; more than one adds streaming replicas
     and automated failover);
   - `resources` for each instance (defaulted);
   - `migrations.command`, run before the application starts (Decision 4);
   - `restore.backup` and optional `restore.targetTime` (Decision 6).

   CEL rules enforce what they can:
   - `database` cannot be removed once set (delete the application to delete
     its database);
   - `restore` can only be given when the database is created;
   - with a database, the application name is at most 47 characters and
     starts with a letter, because CNPG Cluster names are DNS-1035 labels of
     at most 50.
   The shared `Validate()` adds what CEL cannot, so `aegisctl validate` and
   the controller agree.
3. **Credentials as files.** CNPG creates the database, an `app` owner role
   and a Secret with its connection details. Aegis mounts that Secret
   read-only at `/var/run/secrets/aegis/database/` (`host`, `port`, `dbname`,
   `username`, `password`, `uri`), and only `ca.crt` from the cluster's CA
   Secret, so the application can verify the server (`sslmode=verify-full`).
   The CA's private key is never mounted. This is the file convention of
   ADR 0016. Superuser access stays disabled (CNPG's default). Tenants cannot
   read Secrets, so the credentials reach only the application's Pods.
4. **Migrations run as an init container.** `migrations.command` runs in the
   application's image, with the database files mounted, before the
   application container starts. Every Pod runs it, so the command must be
   idempotent and take a lock (golang-migrate, Atlas, Flyway and Liquibase
   all do). A canary or a rollback runs old and new versions against one
   schema, so migrations must be backward compatible (expand, then
   contract). The alternatives are a Job per release, or an Argo CD PreSync
   hook. A Job needs Aegis to order it against the rollout; an init container
   gets that order from Kubernetes. A sync hook would run outside the
   reconciler, so a `kubectl`-applied or restored application would skip it.
5. **Backups: CNPG's Barman Cloud plugin.** Every database archives its WAL
   continuously and takes a base backup daily, plus one at creation (a
   `ScheduledBackup` that Aegis generates). The platform, not the tenant,
   owns an `ObjectStore` named `backups` in each tenant namespace, with
   credentials that reach only that tenant's bucket, and a retention policy.
   Each incarnation of an application archives under its own name,
   `<app>-<first 8 characters of the application's UID>`, reported in
   `status.database.backupName`. A recreated application therefore never
   writes into an old archive, which CNPG would refuse.
6. **Restore is a Git change.** `restore.backup` names an archive in the
   tenant's own store and `restore.targetTime` a point in time (RFC 3339).
   CNPG reads them only when it creates the Cluster. To restore an
   application's data, commit a new application, or delete and recreate one,
   that restores from the old archive. The tenant's store credentials reach
   only its own bucket, so another tenant's archive cannot be named
   usefully.
7. **Readiness.** The application is `Ready` only once its Cluster reports
   `Ready`. Until then the reason is `DatabaseNotReady`, with CNPG's phase in
   the message.
8. **Tenancy.**
   - Database Pods run in the tenant's namespace and count against its
     quota. Tenant quotas add `requests.storage` and
     `persistentvolumeclaims`.
   - The tenant's network policy already lets its own Pods reach the
     database on 5432; other tenants stay blocked. A platform NetworkPolicy
     for the instance Pods admits the CNPG operator and lets the instances
     reach the API server and the backup store.
   - Developer and assistant Roles read `clusters`, `backups` and
     `scheduledbackups` (and the developer the `ObjectStore`); only Aegis,
     CNPG and the platform write them. A tenant that could write a Cluster
     could archive to, or restore from, any path its key reaches, or run any
     image as PostgreSQL.
   - The tenant image policy admits CNPG's three images in database Pods
     (the operator's, copied into each Pod's bootstrap init container;
     PostgreSQL; the Barman Cloud sidecar) only at the exact digests
     `deploy/data/release.env` pins. A Go test keeps the policy, the pins and
     the controller's `--database-image` in step.
   - CI checks, on every change, that the pinned operator and PostgreSQL
     digests carry CNPG's keyless Cosign signatures from its release and
     image-build workflows (`scripts/data/verify-images.sh`). Checking at
     pin time instead of at admission, as ADR 0009 does for tenants' own
     images, keeps each database Pod's admission off Rekor and the
     registry: the digest already fixes the content.
9. **Lab.** `make data-up` installs CNPG 1.30.2 and the Barman Cloud plugin
   0.16.0 (it needs cert-manager), and RustFS 1.0.7 as the S3-compatible
   store (the plugin's own e2e store; MinIO's repository is archived).
   RustFS serves TLS from the lab CA, and each tenant gets its own bucket
   and an access key whose policy reaches only that bucket, created with
   RustFS's `rc` client. Every image is pinned by digest. The databases'
   egress to the API server depends on the cluster's addresses, so
   `make data-up` generates that NetworkPolicy from the `kubernetes`
   Service's endpoints instead of keeping it in Git.

## Deviations

- **Database Pods run as UID 26, not 10001.** The project rule is UID 10001
  for workloads. CNPG's `postgresUID` must match the `postgres` user inside
  the image, which is 26 in CNPG's images; 10001 would need a custom image
  that the platform would then have to build, sign and patch. The Pods still
  meet the restricted profile (non-root, read-only root filesystem, no
  capabilities, RuntimeDefault seccomp), which Pod Security Admission
  enforces on them like any other Pod.
- **The Barman Cloud plugin's images are not signed.** CNPG signs its
  operator and PostgreSQL images; the plugin project publishes no
  signature for its images, so the sidecar in every database Pod is
  admitted by its pinned digest alone. Add the signature check when the
  plugin starts signing.
- **Static access keys for backups in the lab.** Each tenant's key sits in a
  Secret in its namespace, which tenants cannot read. On EKS the plugin
  documents IAM roles for service accounts; whether it also supports EKS Pod
  Identity (ADR 0016) must be checked before the EKS step.

## Accepted limitations

- One PostgreSQL database per application; no Redis or queues.
- No connection pooler (CNPG's `Pooler` is the later step), no credential
  rotation, no major-version upgrades.
- Kind's `standard` StorageClass cannot expand volumes or take snapshots, so
  the lab tests growing `storage` only up to the API.
- No database metrics or alerts yet (CNPG exports them on port 9187).
- CNPG's Cluster status has no `observedGeneration`, so for a moment after
  a change, such as more instances, the application can still report the
  previous state as ready. Aegis also requires CNPG's healthy phase, which
  changes as soon as the operator acts.
- Not on EKS: the S3 bucket, its encryption and the instance Pods' AWS
  identity are a later Terraform step.

## Consequences

- `make data-up && make test-data` run the stage after `make local-up`. The
  e2e checks, for both tenants where it applies:
  - the database Pods' hardening and quota accounting;
  - that a migration runs before the application, and the application reads
    and writes its database over verified TLS;
  - that the other tenant's Pods cannot connect, and its store credentials
    cannot read this tenant's backups;
  - a backup, deletion of the application, and a restore that returns the
    same rows, with the recovery time and data loss measured.
- `make test-isolation` covers the storage quota across both tenants.
- Onboarding a tenant adds the quota, the network policy, the `ObjectStore`
  and its bucket, as the two samples have.
