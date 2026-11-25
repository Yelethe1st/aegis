# Inspect application status

Build the CLI with `make build`, then read a single tenant application:

```sh
./bin/aegisctl status --name hello --namespace team-payments --context kind-aegis
./bin/aegisctl status --name hello --namespace team-payments --context kind-aegis \
  --output json --require-ready
```

The command issues one namespaced GET for the PlatformApplication. It does not
list other tenants, read Secrets or logs, or change cluster resources. The existing
tenant developer Role already grants the required `get` permission.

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
one namespaced GET, JSON output, optional readiness failure, and 403/404 handling.
Run `go test -race ./cmd/aegisctl`. These fixtures do not establish live cluster
connectivity or authentication behavior.

On 2026-11-25, `go test -race ./...`, `go vet ./...`, and `make build` passed
using Go 1.26.11 with a fresh temporary dependency cache. The timeout fixture also
passed, confirming an unresponsive HTTP API produces an error without a snapshot.
No live Kubernetes cluster was contacted for this milestone.
