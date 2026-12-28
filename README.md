# Aegis

A Kubernetes-native internal developer platform built on
[custom resources](https://kubernetes.io/docs/concepts/extend-kubernetes/api-extension/custom-resources/)
and [controllers](https://kubernetes.io/docs/concepts/architecture/controller/),
as described in the official Kubernetes documentation.
Developers declare a `PlatformApplication`; a Go controller converges a hardened
Deployment (or, for a canary, an Argo Rollouts Rollout) and ClusterIP Service in
the same namespace.

This repository implements the **local control plane, tenant isolation and GitOps
workflow**. Controller metrics and alerts, analysed canary delivery, autoscaling, HTTPS
exposure through Gateway API and secrets from an external store run in the Kind
lab. AWS/EKS and data services remain subsequent milestones. See the complete
[implementation roadmap](docs/roadmap.md). The platform is deployed through
per-environment Kustomize overlays: see [environments](docs/environments.md).

The product direction now includes secure deployment and operations for AI
agents and ML workloads, including GPU-backed jobs and model serving. This is a
target, not a claim about current implementation; see the
[AI/ML platform direction](docs/ai-ml-platform.md) and
[ADR 0022](docs/adr/0022-ai-ml-platform-direction.md).

```mermaid
flowchart LR
    Developer --> CLI["aegisctl render / validate"]
    CLI --> YAML[Reviewed application YAML]
    YAML --> Git[Git repository]
    Git --> Argo[Argo CD]
    Argo --> CR[PlatformApplication]
    CR --> Controller[Aegis controller]
    Controller --> Deployment
    Controller --> Service
    Deployment --> Pods
    Controller --> Status[Readiness and conditions]
```

Implemented: versioned CRD with defaults and validation; idempotent reconciliation;
owner-reference protection; finalizer cleanup; failure conditions; Kubernetes Events
on change; leader election; RBAC generated from controller markers; non-root
workloads; local tenant RBAC/quotas/policy manifests; render/validate and read-only
status CLI with Pod and Event diagnostics;
Go tests; GitHub Actions workflow; Docker and Kind setup; two-tenant isolation tests;
Argo CD Core with scoped projects, health reporting, self-healing and Git revert;
image vulnerability gates, redacted secret checks and CycloneDX SBOMs; Kyverno
admission policy that accepts only digest-pinned images from the project registry
(or lab-built `aegis.local/` images) in tenant namespaces.

## What a developer writes

Each row is a `PlatformApplication` a developer writes
([samples](internal/controller/testdata/abstraction)) against the objects
the controller creates for it and keeps in sync. A unit test reconciles each
sample with every add-on available and fails when this table no longer
matches what the controller writes.

<!-- abstraction:begin -->
| A developer wants | They write | Aegis creates and keeps in sync | Lines Aegis writes | Of which security, probe and ownership settings |
| --- | --- | --- | --- | --- |
| An application | 7 lines | 3 objects: ServiceAccount, Deployment, Service | 99 (14×) | 33 |
| Canary delivery with analysis | 16 lines | 3 objects: ServiceAccount, Rollout, Service | 138 (9×) | 33 |
| Autoscaling | 13 lines | 4 objects: ServiceAccount, Deployment, Service, HorizontalPodAutoscaler | 127 (10×) | 39 |
| HTTPS exposure | 9 lines | 4 objects: ServiceAccount, Deployment, Service, HTTPRoute | 133 (15×) | 39 |
| A secret from the tenant's store | 9 lines | 4 objects: ServiceAccount, ExternalSecret, Deployment, Service | 135 (15×) | 41 |
| A PostgreSQL database with migrations | 11 lines | 5 objects: ServiceAccount, Cluster, ScheduledBackup, Deployment, Service | 208 (19×) | 51 |
| All of the above | 27 lines | 10 objects: ServiceAccount, ExternalSecret, Cluster, ScheduledBackup, Rollout, 3 Services, HorizontalPodAutoscaler, HTTPRoute | 375 (14×) | 82 |

Once per tenant, the platform team also writes 262 lines for 13 objects
(namespace, RBAC, quotas, network and admission policy; see
[`config/tenants`](config/tenants)), which every application in the
tenant shares and the table leaves out.
<!-- abstraction:end -->

Lines are YAML lines without blanks or comments, leaving out what the API
server fills in and fields Aegis sets to the API's own defaults. They measure what a developer no longer writes, reviews
and keeps consistent, not effort. The last column counts the settings
behind the Pod Security "restricted" profile, health probes and garbage
collection, which are easy to get wrong by hand. Add-ons expand some
objects further (CloudNativePG turns a Cluster into Pods, Services and
Secrets); only what Aegis writes is counted.

## Local quickstart

Prerequisites: Docker running, Kind v0.31.0+, kubectl, Go 1.27.5+, Make, curl and
shasum. `make manifests` and the security targets also need Python 3. The local setup creates a two-node
cluster named `aegis` with Calico VXLAN networking and Kyverno admission policy,
exports its kubeconfig and builds two images.
Set `KUBECONFIG` to a separate path to keep your default kubeconfig untouched.
Initial custom-resource quota accounting can take several minutes. It creates no AWS
resources. Allow enough Docker memory for two Kubernetes nodes and image builds.

```sh
make tools                    # installs pinned Kind in ./bin
make test build
make local-up
kubectl --context kind-aegis -n team-payments get papp,pods,services
kubectl --context kind-aegis -n team-payments port-forward service/hello 8080:8080
# In another terminal:
curl http://localhost:8080
```

Expect `Hello from Aegis`. The workload exposes TCP 8080, runs as UID and GID 10001,
and requires no writable filesystem. To render a declaration for review
(`./bin/aegisctl` is built by `make build`; from v0.3.0 each release also
publishes signed binaries for Linux, macOS and Windows, see
[docs/install.md](docs/install.md)):

```sh
./bin/aegisctl render --name payments --namespace team-payments \
  --image ghcr.io/yelethe1st/payments:v1@sha256:<digest> > payments.yaml
./bin/aegisctl validate payments.yaml
```

Tenant namespaces only admit digest-pinned images from `ghcr.io/yelethe1st/`, or
lab images under `aegis.local/` in the Kind overlay only; see [tenant admission policy](docs/security/admission-policy.md).
`validate` checks the schema, not the admission policy.

Inspect an existing application:

```sh
./bin/aegisctl status --name hello --namespace team-payments --context kind-aegis
```

Add `--output json --require-ready` for a scriptable readiness check, or `--diagnose`
to list the application's Pods and recent Events. See [application status](docs/application-status.md).

The CLI does not write to Kubernetes. `aegisctl mcp` serves the same read-only
view to AI assistants such as Claude Code or Cursor, and turns right-sizing
suggestions into reviewed edits of the declaration file; see
[AI assistants](docs/assistant.md). With prices, it also estimates what a change
saves; the platform team sees cost per tenant and per application through OpenCost
([cost](docs/cost.md)), and each tenant reads its own namespace's metrics and cost
through a tenant-scoped Prometheus API ([tenant metrics](docs/tenant-metrics.md)). Trivy Operator rescans running workloads, and each
tenant reads the vulnerability, configuration and exposed-secret reports for
its own namespace ([scanning](docs/scanning.md)). An application can ask for its own
PostgreSQL database, run by CloudNativePG, migrated before it starts and backed up
continuously to its tenant's bucket; restoring one is a Git change
([databases](docs/databases.md)). Submit declarations through your reviewed
GitOps workflow; the supplied local setup uses `kubectl apply --validate=strict`.
To try the complete local Git-to-cluster path, run `make gitops-up` after
`make local-up`, then follow the [GitOps workflow](gitops/README.md). The local fixture
requires Git and creates no hosted repository.
For shared environments, publish images and use immutable digests. Local `:dev`
tags are intentionally limited to the Kind demonstration.

## Development and verification

```sh
make generate                 # pinned controller-gen; CRD, RBAC role and deep-copy code
make test                     # vet, unit tests and the envtest suite (real API server)
make build                    # bin/aegis-controller and bin/aegisctl (VERSION=... for --version)
make manifests                # regenerate CRD JSON schemas; kubeconform every manifest
make security-tools           # install checksum-pinned Trivy
make test-security            # prove vulnerable image/secret rejection
make test-policies            # Kyverno CLI tests for the tenant admission policies
make security-check           # scan source and rebuilt release images, emit SBOMs
make test-lifecycle           # Kind e2e: mutates only the sample application
make test-isolation           # Kind e2e: RBAC, network isolation and quotas in both tenants
make gitops-up                # hand application declarations to Argo CD
make test-gitops              # Kind e2e: commits, drift repair, health, revert and prune
make test-alerts              # promtool unit tests for the alert, cost and scanning rules
make monitoring-up            # Prometheus and Grafana in Kind (kube-prometheus-stack)
make test-observability       # Kind e2e: scrapes, alerts, dashboard, incident exercise
make delivery-up              # Argo Rollouts and canary analysis in Kind (after monitoring-up)
make test-delivery            # Kind e2e: canary promotion, abort, revert and strategy switches
make scaling-up               # metrics-server in Kind, for autoscaling
make test-scaling             # Kind e2e: HPA scale out/in; controller at 10/50/100 applications
make gateway-up               # cert-manager, Envoy Gateway and the platform Gateway in Kind
make test-gateway             # Kind e2e: HTTPS exposure, tenant hostnames, request-weighted canary
make secrets-up               # External Secrets Operator and a per-tenant Vault store in Kind
make test-secrets             # Kind e2e: secret mounts, rotation, cross-tenant refusal
make cost-up                  # OpenCost in Kind, at fixed lab prices (after monitoring-up)
make test-cost                # Kind e2e: cost per tenant and application; tenants kept out
make scanning-up              # Trivy Operator in Kind: rescans running tenant workloads (after monitoring-up)
make test-scanning            # Kind e2e: reports per tenant, a planted secret never shown, alerts
make tenant-metrics-up        # tenant-scoped Prometheus API in Kind (after monitoring-up, cost-up, scaling-up)
make test-tenant-metrics      # Kind e2e: each tenant reads only its own series and cost; assistant history
make test-assistant           # Kind e2e: aegisctl mcp as an AI assistant, read-only and tenant-scoped
make data-up                  # CloudNativePG, its Barman Cloud plugin, a per-tenant RustFS bucket and database alerts in Kind (after monitoring-up)
make test-data                # Kind e2e: migrations, verified TLS, isolation, backup, measured restore and the archiving alert
make local-down               # deletes the entire aegis Kind cluster
```

Tests follow the Kubebuilder layout in three layers: unit tests (the fake client
only for pure logic), an envtest suite in `internal/controller` for defaulting,
schema/CEL validation, status, finalizers and owner references, and a Ginkgo e2e
suite in `test/e2e` for garbage collection, networking, tenant isolation and
GitOps. The e2e stages run in order: lifecycle and isolation before `make
gitops-up`, gitops after. Generated code, RBAC and schemas are checked for drift in CI.
The controller's ClusterRole (`config/rbac/role.yaml`) is generated from the
`+kubebuilder:rbac` markers in `internal/controller`; edit the markers, not the file.
`aegisctl completion bash|zsh|fish|powershell` prints shell completion.
For local controller debugging, install the CRD, stop the in-cluster
controller, and run `go run ./cmd/controller --leader-elect=false` against a lab
kubeconfig; never run two non-electing writers against the same applications.

## Contract and limitations

- API: `platform.aegishq.dev/v1alpha1`, namespaced `PlatformApplication` (`papp`).
  Fields: `image`, `port` (default 8080), `replicas` (default 1, range 0–100),
  CPU/memory `resources`, `rollout`, `autoscaling` (a CPU-based
  HorizontalPodAutoscaler; see [autoscaling](docs/autoscaling.md)) and `exposure`
  (HTTPS through the platform Gateway; see [exposure](docs/exposure.md)) and
  `secrets` (read-only files from the tenant's secret store; see
  [secrets](docs/secrets.md)). Defaults: requests 100m/64Mi, limits 500m/128Mi.
- Each application's Pods run as a ServiceAccount of their own, named after the
  application, with no API token mounted.
- Generated workloads use native rolling updates, TCP probes and a 5-second
  `preStop` delay so endpoints drain before SIGTERM, or with
  `rollout.strategy: Canary` an Argo Rollouts canary whose steps can be gated on
  the canary's request success rate in Prometheus; see
  [canary delivery](docs/progressive-delivery.md). A Ready condition means the
  desired revision has its requested available replicas; it does not establish
  application correctness or an SLO. Zero replicas is valid.
- Aegis refuses to adopt same-name resources owned by someone else. Managed
  resources stay in the CR namespace. The controller is trusted across namespaces.
- Kind runs pinned Calico with enforced tenant NetworkPolicies. The isolation suite
  tests cross-node DNS, allowed/blocked HTTP, developer RBAC and quota rejection.
  See [tenant isolation](docs/security/tenant-isolation.md) for scope and limits.
  Recreate older kindnet labs before using this setup.
- Public DNS and certificates, memory or event-driven autoscaling, per-application
  secret scoping, databases and restore workflows are not yet supported. Use strict server validation to catch unknown fields.
- The controller serves health probes and metrics over authenticated HTTPS.
  `config/prometheus` has a ServiceMonitor, alert rules and a Grafana dashboard
  for clusters running the Prometheus Operator; see [observability](docs/observability.md).
  Alertmanager routing, logs (Loki) and traces (OpenTelemetry) are pending.
- Cloud resources, deployment to an existing cluster and production readiness are
  outside the verified local foundation. No benchmark or recovery figures are
  claimed without measurements.

See the [security pipeline](docs/security/supply-chain.md) for gate policy, artifacts
and reproduction commands, and [tenant admission policy](docs/security/admission-policy.md)
for the image rules Kyverno enforces.

See [local platform validation](docs/validation.md) and
[GitOps validation](docs/validation-gitops.md), and
[security validation](docs/validation-security.md) for tested behavior and limits.

Read the [ownership ADR](docs/adr/0001-ownership-and-api.md),
[GitOps workflow](gitops/README.md),
[troubleshooting runbook](docs/runbooks/application-not-ready.md) and
[roadmap](docs/roadmap.md) before extending the platform.

## Security and licence

Report vulnerabilities privately as described in [SECURITY.md](SECURITY.md).
Aegis is licensed under the [Apache License 2.0](LICENSE).
