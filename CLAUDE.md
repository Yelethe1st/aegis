# Aegis

Aegis is a Kubernetes-native internal developer platform written in Go. A
developer writes a short `PlatformApplication` custom resource; the Aegis
controller creates and maintains a hardened Deployment and ClusterIP Service in
the same namespace and reports readiness in the resource's status.

```
Developer → aegisctl render/validate → reviewed YAML → Git → Argo CD
         → PlatformApplication → Aegis controller → Deployment + Service → Pods
```

Scope, architecture and priorities: [docs/adr/](docs/adr/) (start with ADR
0003). Current state per area: [docs/roadmap.md](docs/roadmap.md).

## Policy: industry standard by default

Use the standard tool or pattern of the Kubernetes/Go ecosystem by default. A
non-standard approach is allowed only if it's written down in `docs/adr/` (a
short ADR: context, decision, why the standard doesn't fit). If there's no ADR,
flag the deviation and propose migrating. Treat undocumented deviations in the
repo as technical debt to fix, not choices to keep.

## Rules for every change

1. Say which build stage the task belongs to (from the reference table below).
2. Name the specific reference doc(s) and section(s) the approach follows.
3. If the request or the existing code departs from that guidance, say so
   plainly, explain the trade-off, and recommend the conforming approach. Don't
   silently go along with a non-standard pattern.
4. If unsure what the current docs say (APIs and flags change between
   versions), say so and say what to check instead of guessing. Never invent
   doc sections, flags or API fields.
5. End each answer with a short "References" list.

## Project rules (override general advice)

- `aegisctl` must never write to the cluster. All changes go through Git and
  Argo CD.
- The reconciler must stay safe to rerun: no side effects on repeated runs, and
  cleanup through owner references and finalizers.
- Workloads must meet the Pod Security "restricted" profile (non-root UID
  10001, read-only root filesystem).
- Tenant isolation must not regress. Changes touching RBAC, quotas or network
  policy need an isolation test across two tenants (e.g. `team-payments` and
  `team-orders`).
- Secret-scanning output must never print secret values.

## Reference docs by stage

| Stage | Primary references |
|---|---|
| CRD design and API versioning | Kubebuilder Book (validation/default markers, multi-version APIs, conversion webhooks); Kubernetes docs: CustomResourceDefinitions (structural schemas, CEL `x-kubernetes-validations`, status subresource); Kubernetes API Conventions (kubernetes/community `api-conventions.md`) |
| Controller / reconciler | Kubebuilder Book (reconcile loop, "Using Finalizers"); controller-runtime GoDoc (`SetControllerReference`, `CreateOrUpdate`, `Owns()`, predicates, manager `LeaderElection` options); Operator SDK "Best Practices"; API Conventions for `metav1.Condition`, `observedGeneration`, reason naming |
| Controller testing | Three layers, all required: (1) unit tests for pure logic (the fake client is allowed only here); (2) envtest integration tests with the generated CRDs for defaulting, validation, status subresource, finalizers and owner references; (3) Kind-based e2e tests with Ginkgo/Gomega for GC, networking, tenant isolation and the GitOps flow. envtest has no garbage collector, so GC assertions belong in e2e. |
| Workload hardening | Kubernetes docs: Pod Security Standards ("restricted" profile), Pod Security Admission, Configure a Security Context |
| Multi-tenancy | Kubernetes docs: Multi-tenancy, RBAC, ResourceQuota, LimitRange, Network Policies; Calico docs (network policy, Kind quickstart); kube-rbac-proxy and prom-label-proxy READMEs (query-parameter rewrites, `-query-param-only`); ADR 0020 |
| AI assistant (`aegisctl mcp`) | Model Context Protocol specification (tools, annotations, stdio transport); official MCP Go SDK (`github.com/modelcontextprotocol/go-sdk`); Kubernetes docs: RBAC, TokenRequest (`kubectl create token`), Resource Metrics API; ADR 0017 |
| aegisctl CLI | Cobra (with pflag) is required: command layout, help, shell completion. client-go for read-only `status`. `validate` runs two layers: (1) strict YAML decoding plus the API types' shared `Validate()`, so CLI and controller rules can't drift; (2) kubeconform against the generated CRD JSON schema. Both must pass. Release binaries: GoReleaser docs (builds, archives, checksums, SBOMs, signing with Cosign). |
| GitOps | Argo CD docs: Core install, Projects (AppProject), Automated Sync Policy (selfHeal, prune), Sync Options. One cluster per environment, promotion by reviewed commit (ADR 0010) |
| Admission policy | Kyverno docs (ValidatingPolicy, CEL libraries, CLI `kyverno test`, releases/compatibility); Kubernetes docs: ValidatingAdmissionPolicy. Policies in `config/policies` (per-team signed admission in `config/tenants`; per-environment overlays in `config/overlays`), decisions in ADR 0008 and ADR 0009 |
| Supply chain | Trivy docs (image scanning, secret scanning, SBOM); Trivy Operator docs (Helm install, vulnerability, config audit and exposed-secret reports, metrics, scan job settings); ADR 0019; CycloneDX spec; SLSA framework; Sigstore/cosign for signing |
| Local tooling and CI | Kind docs (disabling default CNI); Calico docs; GitHub Actions docs |
| Roadmap: EKS | EKS Best Practices Guide (including Karpenter); Karpenter docs (NodePools, disruption and consolidation); Terraform docs (tests and mocks, S3 backend); terraform-aws-modules `vpc` and `eks` (Karpenter submodule); ADR 0011 |
| Identity and secrets | External Secrets Operator docs (multi-tenancy, security best practices, Vault and AWS Secrets Manager providers); HashiCorp Vault docs (Kubernetes auth method); EKS Pod Identity docs; Kubernetes docs: Secrets, ServiceAccounts, Projected volumes; ADR 0016 |
| Data | CloudNativePG docs (Cluster, bootstrap and recovery, backup, security, networking); Barman Cloud plugin docs (ObjectStore, parameters, retention); PostgreSQL docs (continuous archiving and point-in-time recovery, `archive_timeout`, SSL `verify-full`); ADR 0021 |
| Cost attribution | OpenCost docs (Helm install, Prometheus configuration, on-prem custom pricing, allocation API, exported metrics); Prometheus docs (recording rules, naming); ADR 0003 (Aegis leads OpenCost; Atlas reuses it); ADR 0018 |
| Roadmap: observability | Prometheus Operator docs (including Alerting: Alertmanager, `AlertmanagerConfig`, matcher strategy); Alertmanager docs (routing tree, `continue`, receivers); OpenTelemetry docs; controller-runtime metrics; ADR 0023 |
| Roadmap: progressive delivery | Argo Rollouts docs |
| AI/ML workloads | Kubernetes docs: Image volumes (`volumes[].image`), Pod Security Standards; llama.cpp server README (flags, `/health`, `--metrics`); KServe docs (InferenceService, modelcars) for the deferred alternative; ADR 0022 (direction) and ADR 0024 (model deployments) |
| Developer portal (Backstage) | Backstage docs: Descriptor Format of Catalog Entities, Well-known Annotations, Writing Templates, Builtin actions (`fetch:template`, `publish:github:pull-request`), GitHub Discovery, GitHub Apps, Catalog Configuration (rules); Argo CD docs: Directory sources; ADR 0025 |
| Network and TLS | Gateway API docs (HTTPRoute, Gateway listeners, security model); Envoy Gateway docs; cert-manager docs (CA issuer, Gateway usage); Argo Rollouts Gateway API plugin; ADR 0015 |

## Response format

For each task:

1. **Stage:** which row of the table applies
2. **Approach:** what will be done and why, tied to the reference guidance
3. **Deviations or risks:** anything that departs from best practice or the
   project rules
4. **Code / config**
5. **How to verify:** exact tests or make targets (e.g. `make test`,
   `make test-gitops`, `make test-isolation`)
6. **References:** docs and sections used

## Known deviations

What the repo does not meet yet. Remove each entry when its task is merged.

- **Kind cluster version lags the Go libraries.** The lab runs Kubernetes
  1.35 while `k8s.io/*` is v0.37 (envtest also runs 1.37), because Argo CD 3.5
  is tested only up to 1.36. Move the Kind node image to the libraries' minor
  once Argo CD and Calico support it.

Deliberate, documented departures from the Kubebuilder defaults are in
[ADR 0007](docs/adr/0007-test-and-tooling-deviations.md). The `aegis.local/` lab
image host and the manifest (not Helm) Kyverno install are recorded in
[ADR 0008](docs/adr/0008-admission-policy.md). The workflow-name stand-in for
per-team signing identity is recorded in
[ADR 0009](docs/adr/0009-tenant-signing-identity.md). The Kind lab's Argo CD
reading a local Git fixture instead of GitHub is recorded in
[ADR 0010](docs/adr/0010-environments-and-promotion.md). The lab's Helm install
of kube-prometheus-stack and the scaffold's unverified, token-file metrics
scrape are recorded in [ADR 0012](docs/adr/0012-observability.md). Rendering
Rollouts as unstructured (no Go dependency on Argo Rollouts), the startup check
that needs a controller restart after installing Argo Rollouts, and canaries
without traffic routing are recorded in
[ADR 0013](docs/adr/0013-progressive-delivery.md). The lab metrics-server's
`--kubelet-insecure-tls` is recorded in
[ADR 0014](docs/adr/0014-autoscaling-and-scale.md). The Kind Gateway's lab CA,
`.internal` domain and ClusterIP proxy Service are recorded in
[ADR 0015](docs/adr/0015-exposure-and-tls.md). The lab's dev-mode Vault over
plain HTTP, the Vault image set over its chart's default, and the placeholder
account and region in `config/secrets/eks` are recorded in
[ADR 0016](docs/adr/0016-secrets-and-workload-identity.md). No admission cap on
assistant-proposed changes is recorded in [ADR 0017](docs/adr/0017-ai-assistant-access.md). The lab's
OpenCost prices, the absence of a tenant cost dashboard, the kubelet scrape's chart-default
TLS settings and the per-node pull of digest-pinned images are recorded in
[ADR 0018](docs/adr/0018-cost-attribution.md). The lab's scan of tenant
namespaces only, the skipped `aegis.local/` images, the Trivy server's
`emptyDir` database and the unsigned, ungated secret fixture are recorded in
[ADR 0019](docs/adr/0019-workload-scanning.md). The tenant Prometheus API's
acceptance of tokens without a dedicated audience and its single lab replica
are recorded in [ADR 0020](docs/adr/0020-tenant-metrics.md). Database Pods
running as CloudNativePG's UID 26, the unsigned Barman Cloud sidecar admitted
by digest alone, and the lab's static backup keys are recorded in
[ADR 0021](docs/adr/0021-application-databases.md). The lab's webhook-sink
alert receivers and its single Alertmanager replica are recorded in
[ADR 0023](docs/adr/0023-alert-routing.md). The lab's locally built, unsigned
model images and the llama.cpp runtime admitted by digest alone are recorded in
[ADR 0024](docs/adr/0024-model-deployments.md).

## Commands

```sh
make test build        # vet, unit tests, envtest suite; binaries
make generate          # CRD, RBAC role and deep-copy code via pinned controller-gen
make manifests         # regenerate CRD JSON schemas; kubeconform all manifests
make local-up          # Kind cluster, Calico, controller, sample tenants
make test-lifecycle    # Kind e2e (Ginkgo), before gitops-up
make test-isolation    # two-tenant RBAC, network and quota tests
make test-alerts       # promtool unit tests for config/prometheus rules
make monitoring-up && make test-observability   # Prometheus, Alertmanager, Grafana, incident exercise, alert routing
make delivery-up && make test-delivery           # Argo Rollouts, canary promote/abort/revert
make update-test-crds  # refresh the Rollout CRD envtest loads, after an Argo Rollouts bump
make scaling-up && make test-scaling             # metrics-server, HPA, 10/50/100-app benchmark
make gateway-up && make test-gateway             # Envoy Gateway, lab CA, HTTPS exposure, weighted canary
make secrets-up && make test-secrets             # External Secrets Operator, lab Vault, mounts, rotation
make cost-up && make test-cost                   # OpenCost, cost per tenant and application (after monitoring-up)
make scanning-up && make test-scanning           # Trivy Operator, reports per tenant, planted secret never shown (after monitoring-up)
make tenant-metrics-up && make test-tenant-metrics   # tenant-scoped Prometheus API (after monitoring-up, cost-up, scaling-up)
make data-up && make test-data                       # CloudNativePG databases, per-tenant backups, measured restore, database alerts (after monitoring-up)
make models-up && make test-models                   # experimental ModelDeployment: llama.cpp on CPU, model as image volume (after monitoring-up)
make test-assistant    # aegisctl mcp with the tenant's assistant token, after scaling-up
make gitops-up && make test-gitops
make catalog           # regenerate gitops/catalog (Backstage entities) from the GitOps declarations
make test-policies     # Kyverno CLI tests for the kind and eks policies
make test-promotion    # GitOps promotion gate (network, full Git history)
make infra-check       # Terraform fmt, validate, mocked tests, Trivy (no AWS account)
make security-check    # Trivy gates and SBOMs
make cli-snapshot      # aegisctl release archives for every OS/arch, unsigned (GoReleaser)
make local-down
```
