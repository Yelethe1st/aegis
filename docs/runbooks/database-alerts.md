# Runbook: database alerts

Alerts on applications' PostgreSQL databases (`config/data/monitoring/rules.yaml`,
ADR 0021). Every alert carries the tenant's `namespace` and the
`application`; instance alerts also carry the instance `pod`
(`<application>-db-<n>`). Tenants can run every command here in their own
namespace, and read the same series through the tenant metrics API
([tenant-metrics.md](../tenant-metrics.md)).

Never paste the database's credentials or connection URI into a ticket,
chat or log while handling these alerts.

Start with the database's own view:

```sh
kubectl -n <namespace> get cluster <application>-db
kubectl -n <namespace> get cluster <application>-db \
  -o jsonpath='{range .status.conditions[*]}{.type}={.status} {.reason}: {.message}{"\n"}{end}'
```

## AegisDatabaseInstanceDown

The instance's exporter has not answered Prometheus, or has answered that
PostgreSQL is down, for 5 minutes. With one instance (the default), the
application cannot reach its database and is not `Ready`.

1. Look at the Pod and why it is not running:

   ```sh
   kubectl -n <namespace> get pod <pod>
   kubectl -n <namespace> describe pod <pod>
   kubectl -n <namespace> logs <pod> -c postgres --tail=100
   ```

2. Common causes: the volume is full (see
   [AegisDatabaseVolumeFillingUp](#aegisdatabasevolumefillingup)), the
   memory limit is too low (`OOMKilled`; raise `database.resources` in Git),
   or the node is gone (CloudNativePG recreates the instance; with
   `instances` above 1 it fails over first).
3. If the Pod runs and PostgreSQL answers but the alert stays, check that
   the platform Prometheus still reaches port 9187: the tenant's `database`
   NetworkPolicy admits it (`config/tenants`).

## AegisDatabaseWALArchivingFailing

On the primary, either the last attempt to archive a write-ahead log
segment failed after its last success, or segments are waiting and none
has been archived for 5 minutes; for 5 minutes. The second case is a store
that does not answer: the archive command then hangs rather than failing,
and the sidecar's log shows `Executing barman-cloud-wal-archive` with no
`Archived WAL file` after it. Nothing written since the last
archived segment can be restored, and the unarchived WAL stays on the
database's volume until archiving works again.

1. Find the archiver's error in the Barman Cloud sidecar's log:

   ```sh
   kubectl -n <namespace> logs <pod> -c plugin-barman-cloud --tail=50
   kubectl -n <namespace> get cluster <application>-db \
     -o jsonpath='{.status.conditions[?(@.type=="ContinuousArchiving")].message}'
   ```

2. Common causes, all on the platform side: the backup store is down or
   unreachable (the lab's `rustfs` in `aegis-backups`, or S3), the tenant's
   store credentials were rotated without updating the
   `backups-credentials` Secret, or the store's CA changed. Fix the store;
   PostgreSQL retries on its own, and the alert resolves after the next
   segment is archived.
3. Watch the volume while it lasts: WAL accumulates at the rate the
   application writes.

## AegisDatabaseBackupFailed

The latest base backup failed, and none has succeeded since.

```sh
kubectl -n <namespace> get backups -l cnpg.io/cluster=<application>-db \
  --sort-by=.metadata.creationTimestamp
kubectl -n <namespace> get backup <backup> -o jsonpath='{.status.error}'
```

The causes are usually the store's, as for
[AegisDatabaseWALArchivingFailing](#aegisdatabasewalarchivingfailing).
Restores still work from the previous base backup and the archived WAL,
but replay more of it. The alert resolves after the next base backup
succeeds: the next scheduled one, daily by default. The platform team can
take one sooner by creating a `Backup` for the Cluster with
`method: plugin`.

## AegisDatabaseBackupTooOld

No base backup has succeeded for over 26 hours, for an hour, on a database
that has had one. Base backups run daily (the controller's
`--database-backup-schedule`), and once when a database is created. A
database that never had one raises
[AegisDatabaseBackupMissing](#aegisdatabasebackupmissing) instead.

1. Check whether backups are failing (see
   [AegisDatabaseBackupFailed](#aegisdatabasebackupfailed)) or not being
   taken at all:

   ```sh
   kubectl -n <namespace> get scheduledbackup <application>-db \
     -o jsonpath='{.spec.schedule} last={.status.lastScheduleTime} next={.status.nextScheduleTime}'
   ```

2. A schedule that never runs points at CloudNativePG's operator:
   `kubectl -n cnpg-system logs deployment/cnpg-controller-manager`.

## AegisDatabaseBackupMissing

The database has no completed base backup, although PostgreSQL has run for
over 2 hours. One is taken when the database is created, normally within
minutes; without it the database cannot be restored at all.

1. Look for the creation backup and why it did not complete:

   ```sh
   kubectl -n <namespace> get backups -l cnpg.io/cluster=<application>-db
   kubectl -n <namespace> describe scheduledbackup <application>-db
   ```

2. A `Backup` that failed points at the store, as for
   [AegisDatabaseWALArchivingFailing](#aegisdatabasewalarchivingfailing);
   none at all points at CloudNativePG's operator, as for
   [AegisDatabaseBackupTooOld](#aegisdatabasebackuptooold).

## AegisDatabaseReplicationLagging

A replica has been more than 5 minutes behind the primary for 5 minutes
(only with `instances` above 1). A failover to it now would lose those
writes, so CloudNativePG prefers the most up-to-date replica.

Check the replica's resources and its node: a replica with less CPU or
slower storage than the primary's write rate falls behind. Raise
`database.resources` in Git if it is throttled, and look at
[AegisDatabaseReplicaNotStreaming](#aegisdatabasereplicanotstreaming).

## AegisDatabaseReplicaNotStreaming

A replica is in recovery but its WAL receiver is down, for 5 minutes: it
is not streaming from the primary and falls further behind.

```sh
kubectl -n <namespace> logs <pod> -c postgres --tail=100
```

Common causes: the primary was replaced and the replica has not followed
yet (CloudNativePG restarts it), or the network between the instances is
blocked. The tenant's own Pods reach each other through `tenant-isolation`;
a change to that policy can break replication.

## AegisDatabaseVolumeFillingUp

A database instance's volume has less than 10% free for 5 minutes.
PostgreSQL stops accepting writes when it is full.

1. If WAL archiving is failing, fix that first
   ([AegisDatabaseWALArchivingFailing](#aegisdatabasewalarchivingfailing)):
   the unarchived WAL is what is filling the volume.
2. Otherwise the data has grown. Raise `database.storage` in Git; volumes
   can grow but not shrink, and the storage class must allow expansion.
   The tenant's storage quota limits the total.

This alert needs the kubelet's volume statistics, which the Kind lab does
not collect and its volumes do not report (ADR 0021).
