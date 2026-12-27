# Observability validation — 2 December 2026

Environment: macOS arm64, Docker 28.5.1, Kind 0.31.0, Kubernetes 1.35.0,
Calico, two nodes. kube-prometheus-stack chart 93.3.1 (Prometheus Operator
0.95.2, Prometheus 3.16.0, Grafana 13.3.1), installed by `make monitoring-up`.
No cloud resources were used. Decisions: [ADR 0012](adr/0012-observability.md).

Passed:

- `make test`: includes unit tests for the readiness collector (values per
  generation, and a list failure reported as a scrape error, not as zeros).
- `make test-alerts`: `promtool check rules` and `promtool test rules` for all
  five alerts, including cases that must not fire (a low error rate, an idle
  controller, fast reconciles, a short queue spike, an application that
  recovers, replicas that disagree). Mutating each threshold, duration or
  aggregation fails at least one test.
- `make security-check`: the controller image passes the Trivy gate after
  pinning `google.golang.org/grpc` v1.83.2 (v1.82.1, pulled in by
  `k8s.io/apiserver` for authenticated metrics, had two HIGH CVEs).
- `make test-lifecycle` (7 specs) and `make test-isolation` (9 specs) on a
  fresh lab with the new metrics endpoint.
- `make test-observability` (7 specs, 551 s):
  - Prometheus scrapes the controller over HTTPS with a healthy target.
  - An anonymous request to the metrics endpoint is refused with 401.
  - Reconcile counters and `aegis_platformapplication_ready` are 1 for both
    tenants' `hello`, with the tenant's namespace label.
  - All five rules are loaded and healthy; no alert is active.
  - Every dashboard query runs; Grafana's sidecar loads the dashboard.
  - A `PlatformApplication` with an unpullable image drops to 0 and its
    `AegisApplicationNotReady` alert goes pending (the other tenant's
    application does not); deleting it clears the alert.
- `make gitops-up && make test-gitops` (9 specs) afterwards.

Incident exercise (controller scaled to zero, then restored):

```text
alert pending after 1m0s, firing after 6m5s, resolved 28s after the controller was restored
```

Both tenants' applications stayed Ready while the controller was down.

Issues found and fixed during validation:

- Prometheus renamed the readiness metric's `namespace` label to
  `exported_namespace`, so the not-Ready alert would have named the
  controller's namespace instead of the tenant's. Fixed with `honorLabels` on
  the ServiceMonitor. Only the e2e suite could catch this: promtool tests
  feed series in directly.
- Docker 28 refused to export only the node's platform of the Prometheus
  image, and the full-index fallback couldn't be imported into Kind.
  `scripts/kind-preload.sh` now pulls such images on each node instead.

## Alert routing — 27 December 2026

Alertmanager added to the running lab with `make monitoring-up`, then `make
test-observability` (8 specs, 12 minutes) on Kubernetes 1.35.0
([ADR 0023](adr/0023-alert-routing.md)):

| Check | Result |
| --- | --- |
| `AegisControllerDown` (critical, platform) during the incident exercise | Reached the platform receiver 6m30s after the controller stopped, 31s after it fired; neither tenant was sent it |
| A warning in `team-payments`, a critical alert in `team-orders`, a platform warning | Delivered 1m27s after the rules were applied: payments got its warning, orders its critical alert, the platform its warning and the orders copy |
| Another 45 seconds | No receiver was sent anything else |
| A `team-orders` route matching `namespace="team-payments"` | Sent nothing; the loaded configuration shows the operator added `namespace="team-orders"` to it, and `continue: true` and the namespace matcher on both tenants' routes |

The incident exercise's other timings were unchanged: pending after 58s,
firing after 5m59s, resolved 1m2s after the controller returned.

Not validated: logs (Loki), traces (OpenTelemetry), SLO error budgets,
delivery to a real pager or chat, and any of this on EKS.
