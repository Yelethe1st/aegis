# ADR 0023: Alert routing per tenant with Alertmanager

Status: accepted.

## Context

Aegis has 16 alert rules: five for the controller and applications
([ADR 0012](0012-observability.md)), three for workload scanning
([ADR 0019](0019-workload-scanning.md)) and eight for databases
([ADR 0021](0021-application-databases.md)). Until now Alertmanager was off,
and the e2e suite read alert states from Prometheus's API. Nobody was told
when an alert fired.

The alerts fall into two groups by their `namespace` label:
- a tenant's application and database alerts carry the tenant's namespace;
- the controller's and scanner's alerts carry a platform namespace, or none.

A tenant should hear about its own alerts and nobody else's. The platform
team should hear about its own alerts, and about tenant alerts serious
enough that the platform may be the cause.

The standard approach with the Prometheus Operator is one Alertmanager. The
platform owns its base configuration, and each tenant has an
`AlertmanagerConfig` resource in its own namespace. The operator merges them
into one routing tree. With the default matcher strategy, `OnNamespace`, it
adds a `namespace="<its namespace>"` matcher to each `AlertmanagerConfig`'s
routes and inhibit rules, so a tenant's configuration only ever sees its own
namespace's alerts.

The operator's source (`pkg/alertmanager/amcfg.go`) shows two more things
the documentation does not:
- tenant routes go before the base configuration's routes;
- the top-level route of each `AlertmanagerConfig` is forced to
  `continue: true`.

The lab e2e checks the configuration Alertmanager loads for both, rather
than relying on them.

## Decision

1. **Alertmanager from kube-prometheus-stack.** It is the same chart as the
   lab's Prometheus. It runs one replica, keeps alerts for 24 hours, and has
   no admission webhook, matching the rest of the lab stack
   (`deploy/monitoring/values.yaml`). The chart connects Prometheus to it.

2. **The platform's routing is the base configuration**, in the chart values
   and owned by the platform team:
   - the root route sends to the `platform` receiver, grouped by
     `alertname` and `namespace`;
   - one child route sends every `severity="critical"` alert to `platform`
     as well.

   Tenant routes come first and continue, so:

   | Alert | Reaches |
   | --- | --- |
   | A tenant's warning | That tenant |
   | A tenant's critical alert | That tenant and the platform team |
   | A platform alert, or one from a namespace with no tenant routes | The platform team |

   A new tenant's alerts reach the platform team until its routes exist.

3. **Each tenant's routes are an `AlertmanagerConfig` named `tenant-alerts`
   in its namespace** (`config/alerting`). They are written by the platform
   team at onboarding and changed through review in Git, like the rest of a
   tenant's setup. Each groups alerts by `alertname`, `application` and
   `name`, so one application's alerts arrive together. Alertmanager selects
   them by two labels, so a resource elsewhere is ignored:
   - `app.kubernetes.io/part-of: aegis` on the resource;
   - `platform.aegishq.dev/tenant` on its namespace.

   The matcher strategy is set to `OnNamespace` explicitly rather than left
   to the default. Tenant developers get no new RBAC: they cannot create or
   edit these resources, so tenant isolation is unchanged.

4. **Receivers are webhooks in the lab.** A real environment points the
   receivers at a pager or chat:
   - the platform's, in the chart values;
   - each tenant's, with its URL in a Secret in that namespace
     (`urlSecret`).

   The lab points them all at `alert-receiver` in `monitoring`, the probe's
   `sink` mode, which records each webhook per receiver path.

5. **Evidence in the e2e** (`make test-observability`):
   - the incident exercise stops the controller, and `AegisControllerDown`
     must reach the platform receiver and neither tenant;
   - test rules fire a warning in `team-payments`, a critical alert in
     `team-orders` and a platform warning, and each receiver must get
     exactly its share: payments its warning, orders its critical alert, the
     platform its warning and the orders copy;
   - an `AlertmanagerConfig` in `team-orders` that matches
     `namespace="team-payments"` gets nothing. The loaded configuration
     shows why: the operator added `namespace="team-orders"`.

## Deviations

- **The lab's receivers are an in-cluster webhook sink, not a pager or
  chat.** It proves delivery without an external account. Tenants'
  `AlertmanagerConfig`s name it by URL, where a real tenant would use a
  Secret.
- **One Alertmanager replica, with its state in an `emptyDir`.** A restart
  forgets silences and the notification log, so an alert may be sent twice.
  High availability belongs with production monitoring storage (roadmap).

## Accepted limitations

- Only the platform team can change a tenant's receivers, through review.
  Letting tenants manage their own `AlertmanagerConfig` would need RBAC for
  it and a two-tenant isolation test. The namespace matcher already makes
  that safe for routing.
- Tenants cannot create silences. Alertmanager has no per-tenant access
  control; silences need a proxy in front of its API, like the tenant
  Prometheus API ([ADR 0020](0020-tenant-metrics.md)).
- No inhibition rules yet. A controller outage does not suppress the
  `AegisApplicationNotReady` alerts it may cause.
- Only the lab has Alertmanager. Monitoring on EKS is a later task.

## Consequences

- `make monitoring-up` installs Alertmanager, the tenants' routes and the
  lab receiver.
- `make test-observability` checks delivery per receiver. The routing tests
  run without production delays: the test rules fire at once and are
  delivered after Alertmanager's 30-second `group_wait`.
- Alert rules must keep a tenant's `namespace` label on tenant alerts, or
  those alerts go to the platform team only.
