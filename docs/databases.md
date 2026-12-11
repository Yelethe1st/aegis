# Databases

An application can ask for its own PostgreSQL database. CloudNativePG runs
it in the application's namespace, Aegis mounts the connection details in
the application's Pods, and every database is backed up continuously to the
tenant's own bucket ([ADR 0021](adr/0021-application-databases.md)). The
cluster must run CloudNativePG and its Barman Cloud plugin, and give each
tenant a backup store. In the Kind lab that is `make data-up`, with RustFS
as the store.

```yaml
apiVersion: platform.aegishq.dev/v1alpha1
kind: PlatformApplication
metadata:
  name: orders
  namespace: team-orders
spec:
  image: ghcr.io/yelethe1st/orders@sha256:...
  database:
    storage: 5Gi
    migrations:
      command: [/orders, migrate]
```

| Field | Meaning |
| --- | --- |
| `storage` | Volume size of each instance, from 1Gi to 100Gi. It can grow but not shrink. |
| `instances` | 1 to 3, default 1. Above 1, streaming replicas that CloudNativePG fails over to. |
| `resources` | CPU and memory of each instance. Default: requests 100m and 256Mi, limits 1 CPU and 512Mi. |
| `migrations.command` | Runs in the application's image before the application starts (below). |
| `restore` | Creates the database from a backup instead of empty (below). |

- With a database, the application's name starts with a letter and is at
  most 47 characters (CloudNativePG names the database `<name>-db`), and no
  secret may be called `database`.
- The application is `Ready` only once its database is. Until then the
  reason is `DatabaseNotReady`, with CloudNativePG's phase in the message.
- `database` cannot be removed once set. Deleting the application deletes the
  database and its volumes; its backups stay in the store for 7 days in the
  lab.

## Connecting

Aegis mounts the connection details as read-only files in
`/var/run/secrets/aegis/database/`:

| File | Content |
| --- | --- |
| `host`, `port`, `dbname` | The read-write Service, `<name>-db-rw.<namespace>`, 5432 and `app` |
| `username`, `password` | The `app` role, which owns the database |
| `uri`, `jdbc-uri`, `pgpass` | The same, in those formats |
| `ca.crt` | The database's CA certificate, to verify the server |

Connect with TLS and verify the server's certificate and name
(`sslmode=verify-full` with `sslrootcert=/var/run/secrets/aegis/database/ca.crt`).
[`examples/notes`](../examples/notes/main.go) is a small Go service that does
this with pgx. Developers cannot read the credentials themselves: only the
application's Pods mount them.

## Migrations

`migrations.command` runs as an init container in every Pod, in the
application's image, with the same files mounted. It must:

- be idempotent: it runs again in every new Pod;
- take a lock, as golang-migrate, Atlas, Flyway and Liquibase do, because
  replicas can start together;
- keep the schema compatible with the previous version, which still runs
  during a rollout or a canary, and after a Git revert. Add before you
  remove (expand, then contract).

A failed migration keeps the Pod from starting; the init container's log
says why.

## Backups

Every database archives its write-ahead log continuously, at least every 60
seconds while anything is written, and takes a base backup daily at 02:00
and once when it is created. They go to the tenant's own bucket, under the
name in `status.database.backupName`:

```sh
kubectl -n team-orders get platformapplication orders -o jsonpath='{.status.database.backupName}'
kubectl -n team-orders get backups
```

The name ends with the start of the application's UID, so an application
deleted and created again under the same name writes to a new archive.

## Metrics and alerts

The platform Prometheus scrapes every database instance's exporter, which
CloudNativePG runs on port 9187. Each series carries the tenant's
`namespace` and the `application`. A tenant reads its own databases' series
through the tenant metrics API ([tenant-metrics.md](tenant-metrics.md)),
for example:

| Series | Meaning |
| --- | --- |
| `cnpg_collector_up` | 1 while PostgreSQL answers |
| `cnpg_pg_stat_archiver_archived_count`, `..._failed_count` | WAL segments archived, and failed attempts |
| `barman_cloud_cloudnative_pg_io_last_available_backup_timestamp` | When the latest base backup completed |
| `cnpg_pg_database_size_bytes` | Size of each database |
| `cnpg_backends_total` | Connections, by state |
| `cnpg_pg_replication_lag` | Seconds a replica is behind (with replicas) |

The platform alerts when an instance is down, WAL archiving fails, a base
backup fails, is more than 26 hours old or has never completed, a replica lags or stops
streaming, or a volume has less than 10% free. Each alert names the
application; what to do is in the
[database runbook](runbooks/database-alerts.md).

## Restoring

Restoring is a Git change: declare a new application, or delete and
recreate one, whose `restore.backup` names the archive.
`restore.targetTime` restores up to that time instead of the end of the
archive:

```yaml
spec:
  database:
    storage: 5Gi
    restore:
      backup: orders-1a2b3c4d
      targetTime: "2026-12-11T09:30:00Z"
```

- `restore` is read only when the database is created; it cannot be added to
  an existing one. It can be removed afterwards.
- A tenant restores only from its own bucket: its store's key cannot read
  another tenant's.
- The restored database archives under its own new name.

The lab measures restore time and data loss in
[validation-data.md](validation-data.md).

## Limits

One database per application, PostgreSQL only. No connection pooler,
credential rotation or major-version upgrade yet, and no database
dashboard.
See ADR 0021's limitations.
