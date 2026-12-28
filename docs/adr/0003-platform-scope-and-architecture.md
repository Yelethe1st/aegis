# ADR 0003: Platform scope, target architecture and ownership boundaries

Status: accepted as the target architecture. Current implementation status is
tracked in the [roadmap](../roadmap.md).

## Context

Aegis needs a stated end goal so that each milestone, including the local
foundation described in [ADR 0001](0001-ownership-and-api.md) and
[ADR 0002](0002-gitops-ownership.md), can be judged against it.

## Decision

Aegis is a self-service, multi-tenant Kubernetes internal developer platform
(IDP) on AWS/EKS with a custom Go/Kubernetes control plane. Developers submit an
application declaration or use a Go CLI; the platform validates the request,
enforces policy, deploys and operates the service through GitOps, and reports
observable operational state.

It is built as two systems designed to work together:

- **System A: enterprise DevOps platform.** AWS, Terraform, EKS, networking, CI,
  GitOps, Helm, secrets, RBAC, policy, observability, incident response,
  upgrade/change management and recovery.
- **System B: custom infrastructure control plane.** Go controller, CRDs, a
  declarative application API, tenant ownership, reconciliation, finalizers,
  recovery, performance and self-service developer tooling.

System A covers day-to-day organisational operations; System B carries the
deeper software engineering and platform architecture.

### Developer journey

1. A developer joins a team and receives scoped platform access.
2. The developer changes application code through a Git pull request.
3. CI runs tests, lint, security scanning and IaC validation, and builds an
   immutable image.
4. CI publishes the image to Amazon ECR with an immutable digest and release
   metadata.
5. An auditable GitOps pull request updates environment configuration or an
   application declaration.
6. After approval, Argo CD applies the Git-defined desired state.
7. The Aegis controller reconciles the `PlatformApplication` into managed
   Kubernetes resources and status.
8. Kubernetes and supporting controllers schedule, scale, expose and operate
   the workload.
9. Developers inspect operation through the CLI/API, logs, metrics, traces,
   dashboards and deployment status.
10. Alerts, rollout controls, runbooks, backups and recovery workflows handle
    failures.
11. Promotion between development, staging and production-like environments
    stays auditable and policy-compliant.

### Target architecture

```text
Developer / Git repository / pull request
          |
          v
GitHub Actions CI --- tests / lint / SAST / image scan / SBOM / signing
          |
          v
     Amazon ECR (immutable image digest)
          |
          v
   GitOps configuration repository (Helm / Kustomize / PR approval)
          |
          v
      Argo CD reconciliation
          |
          v
  PlatformApplication CRD (desired state in Kubernetes)
          |
          v
Aegis controller (Go, controller-runtime)
   |           |             |
   v           v             v
Tenant/RBAC   Workloads      Status/conditions/events
Policies      HPA/Services   Managed lifecycle/finalizers
   |           |             |
   +-----------+-------------+
               |
          EKS / Kubernetes
     |        |        |         |
   Networking Secrets  Autoscale  Storage / Database
     |        |        |         |
     +--------+--------+---------+
               |
   Metrics / logs / traces / alerts / on-call / runbooks
               |
          Recovery / audit / cost
```

### Ownership boundaries

- **Terraform** provisions AWS foundations and cluster prerequisites.
- **Argo CD** owns `PlatformApplication` desired specs and the add-ons and
  workloads it is assigned.
- **Aegis** owns the resources it generates and the CR's status.
- **Native Kubernetes controllers** own Pods, endpoints and rollout mechanics.
- No two reconcilers control the same field.
- The Go CLI/API provides self-service without becoming a second, conflicting
  source of truth for Kubernetes desired state.

### Target API

The intended contract grows beyond today's fields. This example is
illustrative; `exposure` derives the hostname instead of taking one
([ADR 0015](0015-exposure-and-tls.md)), `rollout` is implemented with a
different shape ([ADR 0013](0013-progressive-delivery.md)), and `autoscaling`
names its target `targetCPUUtilizationPercentage`
([ADR 0014](0014-autoscaling-and-scale.md)):

```yaml
apiVersion: platform.aegishq.dev/v1alpha1
kind: PlatformApplication
metadata:
  name: payment-service
  namespace: team-payments
spec:
  image: ghcr.io/example/payment-service:v1.2.0
  port: 8080
  replicas: 3
  resources:
    requests: {cpu: "250m", memory: "256Mi"}
    limits: {cpu: "1", memory: "512Mi"}
  exposure:
    enabled: true
    hostname: payments.example.internal
  autoscaling:
    minReplicas: 3
    maxReplicas: 12
    targetCPUUtilization: 65
  rollout:
    strategy: Canary
    steps:
      - weight: 10
      - weight: 30
      - weight: 100
```

Each new field needs schema validation, defaults, compatibility/versioning and
defined status semantics.

## Consequences

- Aegis does not reimplement stable capabilities that standard controllers
  already provide. Canary traffic routing, for example, integrates a mature
  rollout/traffic controller rather than pretending the CRD implements it.
- Namespaces, RBAC and NetworkPolicy are useful but are not a complete security
  isolation guarantee in every threat model. Stronger isolation may require
  separate nodes or clusters.
- No universal DevOps technology list exists. This scope is a broad,
  representative AWS/Kubernetes platform stack, not a claim of complete coverage.

### Historical companion project boundary

The following Atlas separation was the original decision. Its exclusion of GPU
workloads, model artefacts and Kueue is superseded by
[ADR 0022](0022-ai-ml-platform-direction.md). The table is retained as history;
current product direction and acceptance gates are in
[AI and ML platform direction](../ai-ml-platform.md).

### Companion project: Atlas (historical)

Atlas is a separate project and repository: a GPU platform for LLM serving,
fine-tuning and training. Aegis stays the general application platform for CPU
services. The two do not duplicate each other's evidence.

| Concern | Aegis | Atlas |
| --- | --- | --- |
| Workloads | CPU services from a `PlatformApplication` | LLM serving, fine-tuning and training jobs on GPUs |
| Control plane | Owns the CRD and the resources it generates | Ledger-driven reconciler for CRDs it does not own (TrainJob, Kueue Workload) |
| Scheduling | Replicas, CPU HPA, team quotas | GPU allocation, Kueue quotas, borrowing and preemption |
| Delivery | Argo Rollouts canary on a Prometheus success rate | Model release with quality and benchmark gates |

- GPU workloads, model artefacts and Kueue are out of Aegis's scope.
- Atlas reuses Aegis patterns rather than forking them: the controller and test
  layout, the Kyverno policies and signing identity
  ([ADR 0008](0008-admission-policy.md), [ADR 0009](0009-tenant-signing-identity.md)),
  canary analysis ([ADR 0013](0013-progressive-delivery.md)) and the AWS
  Terraform modules ([ADR 0011](0011-aws-foundations.md)). The repositories and
  Terraform state stay separate.
- For items on both roadmaps: Aegis owns Velero and database restore and chooses
  the chaos tool; Aegis leads OpenCost and cost attribution (CPU and memory per
  tenant and application), and Atlas reuses that install and adds GPU cost;
  both run a noisy-neighbour experiment, Aegis on CPU and API quota, Atlas on
  GPU queueing.
- Atlas may later deploy its CPU services as `PlatformApplication`s. That would
  make Atlas a consumer of the Aegis API, with no Atlas-specific code in Aegis.

### Target repository layout

```text
api/                  PlatformApplication API and versioned CRDs
cmd/controller/       controller entry point
cmd/aegisctl/         developer CLI
internal/controller/  reconciliation logic
internal/policy/      validation and guardrails
internal/tenancy/     tenant ownership and lifecycle
config/               Kubernetes resources, CRDs, RBAC
infrastructure/       Terraform modules and environments
deploy/               Helm, Argo CD and GitOps configuration
examples/             sample services and CR manifests
.github/workflows/    CI build/test/scan workflows
tests/                unit, integration, e2e, resilience
benchmarks/           load tests, raw results, analysis
docs/                 architecture, adr, runbooks, security, incidents, experiments
```

The current tree implements a subset of this layout. Directories are added when
their milestone starts, not created empty in advance.
