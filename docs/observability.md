# Observability

What the Aegis controller exposes, how it is monitored, and how to look at it
in the Kind lab. Decisions are in [ADR 0012](adr/0012-observability.md).

## Metrics

The controller serves Prometheus metrics on port 8443 over HTTPS (Service
`aegis-system/aegis-controller-metrics`). Each scrape must carry a bearer
token whose identity may `get` the `/metrics` non-resource URL; bind the
`aegis-metrics-reader` ClusterRole to your Prometheus's ServiceAccount if it
doesn't already have that permission.

| Metric | Source | Use |
| --- | --- | --- |
| `controller_runtime_reconcile_total`, `controller_runtime_reconcile_errors_total` | controller-runtime | reconcile rate and error ratio (label `controller="platformapplication"`) |
| `controller_runtime_reconcile_time_seconds` | controller-runtime | reconcile latency histogram |
| `workqueue_depth`, `workqueue_queue_duration_seconds` | controller-runtime | backlog and wait time (label `name="platformapplication"`) |
| `aegis_platformapplication_ready{namespace,name}` | Aegis | 1 when Ready is True for the current spec, otherwise 0 |

Every replica serves the same `aegis_platformapplication_ready` values from
its cache; only the leader's reconcile counters move.

## Alerts

[`config/prometheus/rules.yaml`](../config/prometheus/rules.yaml), with
runbooks in [controller alerts](runbooks/controller-alerts.md) and
[application not Ready](runbooks/application-not-ready.md):

| Alert | Fires when | Severity |
| --- | --- | --- |
| `AegisControllerDown` | no replica scraped successfully for 5 minutes | critical |
| `AegisReconcileErrorsHigh` | more than 5% of reconciles fail, for 15 minutes | warning |
| `AegisReconcileSlow` | p99 reconcile above 5 seconds, for 15 minutes | warning |
| `AegisWorkQueueBacklog` | more than 20 queued applications, for 15 minutes | warning |
| `AegisApplicationNotReady` | an application not Ready for 15 minutes (one alert each) | warning |

`make test-alerts` unit-tests each rule with promtool, including cases that
must not fire. Change a threshold or duration only with its test.

## Who is told

Alertmanager sends each alert to the team it concerns
([ADR 0023](adr/0023-alert-routing.md)):

| Alert | Reaches |
| --- | --- |
| A tenant's warning (its `namespace` label is the tenant's) | That tenant |
| A tenant's critical alert | That tenant and the platform team |
| A platform alert, or one from a namespace with no tenant routes | The platform team |

The platform's routing is in
[`deploy/monitoring/values.yaml`](../deploy/monitoring/values.yaml). Each
tenant's receiver is an `AlertmanagerConfig` named `tenant-alerts` in its
namespace ([`config/alerting`](../config/alerting)), which the platform team
writes at onboarding. Whatever it matches, the Prometheus Operator limits it
to alerts from that namespace. To change where a tenant's alerts go, change
its receiver in Git, with the URL in a Secret in its namespace (`urlSecret`).
In the lab every receiver is a webhook to `alert-receiver`, which records
what it was sent.

## Installing

`config/prometheus` needs the Prometheus Operator's CRDs:

```sh
kubectl apply --server-side -k config/prometheus
```

Your Prometheus must select its ServiceMonitor and PrometheusRule (all three
objects carry `app.kubernetes.io/part-of: aegis`), and Grafana's dashboard
sidecar loads ConfigMaps labelled `grafana_dashboard: "1"`. None of this is
installed on EKS yet.

## In the Kind lab

```sh
make local-up
make monitoring-up        # kube-prometheus-stack: operator, Prometheus, Alertmanager, Grafana; alert routing
make test-observability   # about 12 minutes, including the incident exercise and alert routing
```

To look around:

```sh
kubectl --context kind-aegis -n monitoring port-forward service/prometheus-operated 9090
kubectl --context kind-aegis -n monitoring port-forward service/kube-prometheus-stack-grafana 3000:80
```

Grafana's admin password is generated at install, in the Secret
`monitoring/kube-prometheus-stack-grafana`. The dashboard is
**Aegis controller**.
