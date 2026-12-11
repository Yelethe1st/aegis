# Data validation: 11 December 2026

## Environment

- macOS arm64, Docker 28.5.1, Kind 0.31.0, Kubernetes 1.35.0, Calico, two
  nodes sharing one Docker VM of 11 vCPUs and about 12GiB.
- A fresh lab: `make local-up data-up`, then `make data-up` again to check
  that rerunning it is safe. The metrics and alerts were added the same
  day, on that lab after `make monitoring-up`; the tables show that later
  run where they differ.
- CloudNativePG 1.30.2, Barman Cloud plugin 0.16.0, PostgreSQL 18.7, RustFS
  1.0.7, cert-manager 1.21.3.
- No cloud resources were used.

Decisions: [ADR 0021](adr/0021-application-databases.md).

## Passed

| Check | Result |
| --- | --- |
| `make test-data` | 8 of 8 specs, 18 minutes (6 minutes before the alert exercise) |
| `make test-isolation` | 9 of 9 specs, including the new storage quota and the database RBAC in both tenants; run again after the metrics port was opened to the platform Prometheus |
| `make test-policies` | 40 of 40, including a database Pod admitted at the pinned digests and three that are denied: another digest, a tag only, an unlisted image |
| `make test` | The database envtest specs: the Cluster and backup schedule Aegis writes, against CloudNativePG's CRDs; connection files and the migration init container; readiness; no update on a rerun; refusals to remove a database, shrink it, add a restore later, or take over a foreign Cluster; `Validate()` agreeing with the CRD |
| `make manifests` | 149 resources valid, the backup store, ObjectStores, database PodMonitor and alert rules included |
| `make test-alerts` | The eight database alerts, each firing, staying quiet and resolving as intended, including archiving stuck with no failure recorded, an idle database that must not alert, and a new database with no alert while its first backup runs |
| `make security-check` | The new `notes` sample image: 0 High or Critical findings |
| `scripts/data/verify-images.sh` | The pinned operator and PostgreSQL digests carry CloudNativePG's Cosign signatures |

The e2e checks:

| Check | Result |
| --- | --- |
| New database and application | Ready in 41 seconds; the migration init container completed before the application started |
| Application's connection | TLS 1.3, the server's certificate and host name verified against the mounted CA (`verify-full`); only `ca.crt` mounted from the CA Secret |
| Database Pods | Restricted namespace, non-root (UID 26), read-only root filesystems, no privilege escalation, all capabilities dropped |
| Quota | The volume counted: 1Gi and 1 PersistentVolumeClaim in team-payments |
| Rerun | The Cluster's generation unchanged across the controller's resync; no "Updated Cluster" Event |
| Network | team-payments' own Pod connects to its database; team-orders' Pod times out |
| RBAC | The developer reads the database and its backups, cannot write Clusters, ScheduledBackups, Backups or ObjectStores, and cannot read the credentials |
| Backup store | team-orders' key lists and writes its own bucket; listing and writing team-payments' are denied |
| Restore to a point in time | Exactly the 50 notes written before the target time |
| Restore to the end of the archive | A gap-free prefix of what was written, including the WAL after the base backup |
| Restored archives | Each restored database archives under its own new name |
| Metrics | The instance scraped through the platform's PodMonitor; every series carries the Pod's own namespace and the application; the plugin's last backup time reported after the first backup; no database alert active in a healthy lab |
| Metrics port | team-payments' own Pod connects to the exporter on 9187; team-orders' Pod times out |
| WAL archiving alert | With the backup store stopped and notes written every 2 seconds, on a restored database after the restores: pending after 5 minutes 4 seconds, firing after 9 minutes 57 seconds (`for: 5m`), resolved 1 minute 31 seconds after the store was back |

## Recovery measurements

Notes were written every half second until the application and its database
were deleted, 30 seconds after the point-in-time target in the first run and
90 seconds after it in the later one (see below). Then two applications were declared that restore from the
deleted one's archive, at the same time.

| Measure | First run | With the alert exercise |
| --- | --- | --- |
| Restore to a point in time (declared to Ready) | 1 minute 11 seconds | 1 minute 17 seconds |
| Restore to the end of the archive (declared to Ready) | 2 minutes 2 seconds | 1 minute 22 seconds |
| Data lost at deletion (RPO) | 7 of 113 notes: the last 4 seconds of writes | 25 of 231 notes: the last 13 seconds |

`archive_timeout` (60 seconds) bounds the loss on a database that is
written to; this run lost much less, and why was not measured. One run on
a two-node lab is not a service-level objective.

## Issues found and fixed

- The isolation suite required each tenant to have no network policy
  except `tenant-isolation`. It now accepts the platform's database
  policies, which admit no other tenant.
- The first version labelled the database Pods with
  `platform.aegishq.dev/application`, which the application's Service and
  Deployment select on, so the database Pod would have joined the
  application's endpoints. The e2e migration check caught it. The Pods now
  carry `platform.aegishq.dev/database` instead, and envtest checks they
  never carry the application label.
- With the backup store stopped, the archive command hung instead of
  failing: PostgreSQL recorded the first failed attempt 26 minutes later,
  so CloudNativePG's sample archiving rule would have alerted only then.
  The rule also fires now when segments wait and none has been archived
  for 5 minutes. Archiving resumed within 7 seconds of the store's return.
- The point-in-time restore failed twice, in CI and locally, staying in
  "Setting up primary". A restore to a point in time completes only once
  it replays a commit after the target, and the test deleted the database
  30 seconds after the target while the deletion loses up to 21 seconds
  of writes (measured), so none of those commits may have been archived.
  The recovery logs were gone before they could confirm it; the test now
  writes for 90 seconds after the target, and prints PostgreSQL's recovery
  messages if a restore fails again. Moving the outage exercise after the
  restores, done first, was not the cause.
- The backup-age alert went pending on every new database: the plugin
  reports 0 before the first backup. It now applies only once a backup
  exists, `AegisDatabaseBackupMissing` covers a database that never had
  one, and the e2e suite checks Prometheus's alert history for any
  database alert, even pending, since the database was declared.
- Prometheus twice stopped scraping every target for about 5 minutes while
  the host was idle outside `caffeinate`; the measurements above come from
  runs kept awake.
- CloudNativePG's CRD defaults the plugin's `enabled` and `isWALArchiver`
  fields. Aegis now writes both, so the stored Cluster matches what it
  writes.

## Not validated

- More than one instance and failover.
- S3, its encryption and workload identity on EKS.
- Growing a volume: Kind's storage class cannot expand.
- The volume alert: Kind's volumes report no usage, and the lab does not
  scrape the kubelet's own metrics.
- The replica alerts, with the rest of multi-instance operation.
