# Inspect application status

Build the CLI with `make build`, then read a single tenant application:

```sh
./bin/aegisctl status --name hello --namespace team-payments --context kind-aegis
./bin/aegisctl status --name hello --namespace team-payments --context kind-aegis \
  --output json --require-ready
```

The command issues one namespaced GET for the PlatformApplication. It does not
list other tenants, read Secrets or logs, or change cluster resources. The existing
tenant developer Role already grants the required `get` permission. Every request
goes through a transport that refuses any method other than GET, HEAD and OPTIONS.

## Diagnostics

```sh
./bin/aegisctl status --name hello --namespace team-payments --diagnose
```

`--diagnose` adds two namespaced LIST requests, both covered by the tenant
developer Role:

- Pods with the label `platform.aegishq.dev/application=<name>`. Each line shows
  phase, readiness, restarts, and the first waiting or terminated container
  reason with its message (`ImagePullBackOff`, `CrashLoopBackOff`, `OOMKilled`).
  A container that restarted and is not yet ready shows its last termination,
  for example `LastOOMKilled: exit code 137`.
  A Pod that restarted and recovered also shows its most recent termination,
  for example `(last restart: app Unknown, exit code 255, 2026-12-25T08:31:45Z)`,
  so restarts on a healthy Pod are explained.
- Events in the namespace about the application, its Deployment or Rollout
  (canary steps, analysis results and aborts), its ReplicaSets (`<name>-<pod-template-hash>`) and its current Pods. The newest 10
  are shown, oldest first, with their repeat count. ReplicaSet Events matter
  most when quota blocks Pod creation, because then there are no Pods to inspect.

The controller records an Event when it creates or updates the Deployment or
Service and whenever the Ready condition changes status or reason. Failures
(`InvalidSpec`, `ReconcileFailed`, `RolloutFailed`) are Warnings. An unchanged
reconcile records nothing. Events expire (one hour by default on the API
server), so an old failure may no longer appear.

In JSON, the same data is under `diagnostics.pods` and `diagnostics.events`;
the field is omitted without `--diagnose`. A failed LIST fails the command with
no snapshot, as for the GET.

`--kubeconfig` selects a file, and `--context` selects a context without changing
the file. Otherwise the Kubernetes client uses its standard kubeconfig loading
rules, including `KUBECONFIG`. Namespace is always required explicitly. See the
official [kubeconfig documentation](https://kubernetes.io/docs/concepts/configuration/organize-cluster-access-kubeconfig/)
and [Kubernetes API concepts](https://kubernetes.io/docs/reference/using-api/api-concepts/).

The default API timeout is 10 seconds; override it with `--timeout 30s`. This is a
single snapshot, not a watch or a wait for rollout completion. Client authentication
plugins configured in kubeconfig can have their own execution behavior.

| State | Meaning |
| --- | --- |
| Ready | Ready condition is True and both observed generations match the application generation |
| NotReady | Current Ready condition is False; inspect its reason and message |
| Pending | Status or Ready condition describes a different generation |
| Unknown | No Ready condition, or its value is Unknown |
| Terminating | Application has a deletion timestamp |

Text and JSON include desired/ready replicas, generation, observed generation and
conditions. Conditions may describe an older generation when state is Pending.
Ready means the controller's last reported readiness, not a live HTTP probe.
An application intentionally scaled to zero may be Ready.

By default a successful fetch exits 0 regardless of readiness. `--require-ready`
prints the same snapshot but exits 1 unless state is Ready. Invalid arguments,
configuration errors, API errors and output errors also exit 1; API errors emit no
status snapshot. Use JSON's `state` field to distinguish readiness states. A 403
means the selected identity cannot read the application; a 404 means the named
resource is unavailable. Check the selected context, namespace and name before
changing access policies.

## Validation

The CLI test suite exercises readiness and generation transitions, plus a local
HTTP API fixture using an explicit kubeconfig context. The fixture verifies exactly
one namespaced GET (or, with `--diagnose`, that GET plus the two namespaced LISTs),
JSON output, optional readiness failure, and 403/404 handling. Golden files in
`cmd/aegisctl/testdata/golden` pin the text and JSON output. Run
`go test -race ./internal/cli ./cmd/aegisctl`.

Live-cluster evidence: `make test-lifecycle` runs `aegisctl status --diagnose
--require-ready` against the Kind lab using a short-lived token for the
`team-payments` developer ServiceAccount, proving the tenant Role covers every
request the command makes.

On 2026-11-25, `go test -race ./...`, `go vet ./...`, and `make build` passed
using Go 1.26.11 with a fresh temporary dependency cache. The timeout fixture also
passed, confirming an unresponsive HTTP API produces an error without a snapshot.
No live Kubernetes cluster was contacted for this milestone.
