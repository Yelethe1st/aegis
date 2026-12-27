# ADR 0012: Controller metrics, alerts and the lab monitoring stack

Status: accepted.

## Context

The controller exposed controller-runtime's standard metrics on a loopback
address, so nothing could scrape them, and there were no alert rules. The
roadmap's observability stage asks for metrics, alerts, dashboards and
incident evidence. The EKS environment ([ADR 0011](0011-aws-foundations.md))
doesn't exist yet, so this is built and tested in the Kind lab first.

## Decision

1. **Metrics endpoint as in the Kubebuilder v4 scaffold.** The controller
   serves metrics on `:8443` over HTTPS, and checks every scrape with the API
   server (`filters.WithAuthenticationAndAuthorization`: a TokenReview, then
   a SubjectAccessReview for `get /metrics`). HTTP/2 is off unless
   `--enable-http2` is set. A `aegis-controller-metrics` Service exposes it,
   and `config/rbac` has the scaffold's auth and `aegis-metrics-reader`
   ClusterRoles.
2. **One Aegis-specific metric.** `aegis_platformapplication_ready{namespace,
   name}` is 1 when an application's Ready condition is True for its current
   generation, the rule `aegisctl status` uses. It is computed from the
   manager's cache at scrape time (as kube-state-metrics and cert-manager do),
   so deleted applications disappear and every replica reports the same
   values. kube-state-metrics' custom-resource configuration could produce
   the same series, but would add a component the cluster must run just for
   this.
3. **Monitoring manifests in `config/prometheus`**, the scaffold's directory:
   a ServiceMonitor, a PrometheusRule and a Grafana dashboard ConfigMap. They
   need the Prometheus Operator's CRDs, so they are a separate kustomization,
   not part of `config/default`. The ServiceMonitor sets `honorLabels`, as
   kube-state-metrics' does, so the readiness metric keeps the tenant's
   `namespace` instead of Prometheus's target namespace.
4. **Alerts.** Controller down, reconcile error ratio, reconcile latency, work
   queue backlog, and an application not Ready for 15 minutes, each with a
   runbook. The rules are unit-tested with `promtool test rules` (`make
   test-alerts`), including the cases that must not fire. The `for`
   durations are production values; the lab doesn't shorten them.
5. **Lab stack: kube-prometheus-stack, installed with Helm.** It is the
   standard way to run the Prometheus Operator with Prometheus and Grafana.
   The lab pins the chart version and checks its digest against the chart
   repository's index, pins Helm itself by checksum, and installs only the
   operator, one Prometheus and Grafana. Prometheus selects only resources
   labelled `app.kubernetes.io/part-of: aegis` in `aegis-system`.
   Alertmanager, added later, routes alerts to the team they concern
   ([ADR 0023](0023-alert-routing.md)). This differs from Kyverno and Argo CD, which the lab
   installs from release manifests ([ADR 0008](0008-admission-policy.md)):
   kube-prometheus-stack is published only as a Helm chart.

## Accepted deviations

- **`insecureSkipVerify` on the scrape**, as in the scaffold. The controller
  serves a self-signed certificate, so Prometheus encrypts but doesn't verify
  the server. The scrape is still authenticated in the other direction.
  Production: issue a certificate with cert-manager, pass
  `--metrics-cert-path`, and verify it in the ServiceMonitor's `tlsConfig`.
- **`bearerTokenFile` in the ServiceMonitor**, as in the scaffold. The
  Prometheus Operator deprecates it in favour of `authorization`, which only
  reads a Secret; the projected ServiceAccount token file rotates by itself.
  Revisit when the operator offers a token-file alternative or removes the
  field.

## Consequences

- `make monitoring-up` installs the lab stack, and `make test-observability`
  checks it end to end: authenticated HTTPS scrapes of every replica, an
  anonymous scrape refused, the readiness metric, the rules loaded and
  healthy, every dashboard query, and an incident exercise that stops the
  controller and measures how long `AegisControllerDown` takes to fire and to
  resolve ([validation](../validation-observability.md)).
- No logs (Loki) or traces (OpenTelemetry) yet, and nothing is installed on
  EKS. Alert routing came with [ADR 0023](0023-alert-routing.md).
