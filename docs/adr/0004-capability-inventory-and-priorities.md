# ADR 0004: Capability inventory and priorities

Status: accepted. Current state per area is tracked in the
[roadmap](../roadmap.md).

## Context

The target platform in [ADR 0003](0003-platform-scope-and-architecture.md)
spans far more than one milestone can deliver. Priorities decide sequencing
without silently shrinking scope.

## Decision

Every capability below is retained. Priorities (P0 core, P1 extension, P2
advanced) and completion tiers are sequencing gates only: unfinished items stay
in the backlog and are not cancelled. The aim is a working, defensible, deeply
understood platform, not every box ticked.

### Capability inventory

**Source control and developer workflow (P0).** Branching conventions, pull
requests, code review, protected branches and status checks. Separate
application and GitOps/environment repositories. Documentation and release tags.

**CI (P0).** GitHub Actions (GitLab CI as a comparison point). Unit and
integration tests, Go linting, Terraform fmt/validate/plan, image builds. Trivy
container scans, vulnerability policy and secret scanning. Immutable images in
ECR. SBOMs, provenance and signing (SBOM/Cosign may mature as P1). OIDC with
short-lived IAM roles and no static cloud credentials in Git. Build caching,
parallelism and clear failure visibility.

**GitOps/CD (P0).** Argo CD reconciling from Git. Helm and Kustomize for
templates and overlays. Automated, reviewable promotions across separate
development/staging/production-like configurations. Drift detection and
correction, sync health, rollback approach and audit history. Understanding of
Argo CD reconciliation, sync hooks, health checks, secrets interaction and
permissions. Argo Rollouts progressive delivery as P1.

**Cloud and IaC (P0).** AWS VPC, public/private subnets, routing, security
groups, load balancers, IAM. EKS, ECR, storage, logging, DNS and certificate
integrations. Terraform modules, versioning, remote state, locking, plan review,
drift detection and automated teardown. Environment isolation, variables, least
privilege and cost controls. Terraform/provider/EKS upgrade testing and change
management (P1 deepening).

**Kubernetes packaging and runtime (P0).** Kind locally, EKS for AWS
validation. Deployments, Jobs, CronJobs, Services, ConfigMaps, requests/limits,
probes. Helm charts and Kustomize overlays, workload lifecycle and rollback.
PVCs and managed databases where appropriate. API access, controller
permissions, release compatibility and health status.

**Networking and TLS (P0).** VPC routing, DNS, ingress/load balancing,
north-south and east-west traffic. Services, CoreDNS, NetworkPolicy, Gateway API
or an ingress controller. TLS via cert-manager and/or AWS ACM, depending on the
endpoint. Troubleshooting DNS failures, blocked traffic, TLS negotiation and
target health.

**Secrets and identity (P0).** AWS Secrets Manager with External Secrets
Operator (or a justified alternative). EKS Pod Identity. Namespace and
service-account RBAC, least privilege, audit trail. A secret creation,
consumption and rotation experiment; no embedded long-lived AWS credentials.
OIDC/SSO and a formal access lifecycle as P1.

**Observability and incident response (P0).** Prometheus, Grafana, Loki and
OpenTelemetry with reasoned scope. Application SLI/SLO dashboards: error rate,
latency including tail, throughput, saturation, availability. Controller
metrics: reconcile attempts/failures/duration, pending resources, queue depth,
API errors and recoveries. Alerts linked to runbooks, simulated on-call and a
blameless postmortem. Platform/controller health kept separate from workload
health.

**Security and policy (P0/P1/P2).** P0: secure CI, image scanning, RBAC,
secrets, workload identity, network restrictions, validation. P1: Kyverno or OPA
Gatekeeper; SBOM, Cosign, signed artefacts, provenance, vulnerability rejection
and production admission policies. P2: Falco, eBPF/runtime security and threat
detection. Both a denied policy-violating application and a rejected vulnerable
build must be demonstrated.

**Multi-tenancy (P1, core design early).** Team namespaces, tenant-owned
resources, scoped service accounts, RBAC, quotas and LimitRanges. Network
isolation and a noisy-neighbour experiment. Tenant lifecycle and onboarding.
Stated limits on namespace isolation (see ADR 0003).

**Custom Go control plane (P0, deepest core).** `PlatformApplication` CRD,
schema, defaulting, admission validation where useful, status conditions and
events. controller-runtime reconciler. Create/update/delete, owner references
and finalizers. Idempotency, eventual convergence, transient errors, requeues,
backoff and conflict retry. Lifecycle, stale-resource cleanup, version
compatibility and observability. Concurrency, leader election, rate limiting,
API pressure, memory and reconcile performance. Go CLI and optional API (P1
polish; `kubectl apply` is an acceptable initial interface). See
[ADR 0005](0005-control-plane-correctness.md).

**Progressive delivery (P1).** Argo Rollouts or equivalent, controlled
canaries, analysis templates, health metrics, automated abort/rollback. A clear
definition of "rollback" for manifests, databases and external side effects.
Traffic weights and strategies, including interaction with ingress or mesh. A
failed staged release and its recovery, with measured impact.

**Autoscaling and performance (P1).** HPA; KEDA for event-driven workloads;
Karpenter for node capacity experiments. Load generation, horizontal/vertical
pressure, scheduling failure and resource exhaustion. Benchmarks at about 10, 50
and 100 application resources where resources permit. Track reconcile
throughput, latency, API pressure, cost, application performance and bottleneck
causes. No invented performance numbers.

**Stateful services and data (P1/P2).** PostgreSQL or a managed relational
database; possibly Redis and queues. Migrations, connection limits, persistence,
storage constraints, data integrity and secrets. Database-specific backup,
restore and consistency. Stateless recovery kept distinct from data recovery.

**Backup, resilience and DR (P1).** Velero or a justified alternative, plus
database-appropriate backup. Schedules, restore procedures, verified restores
and failure modes. RPO/RTO defined for a demonstration scenario and measured
where feasible. Controller crash/restart, node loss, API unavailability,
unhealthy deployment and dependency outage. Manual chaos first; Chaos Mesh or
LitmusChaos as P2.

**Service mesh (P1 advanced).** Istio (or a justified Cilium alternative) for
identity, mTLS, telemetry, traffic management, authorisation and routing. Three
sample services: gateway/frontend, orders, payments. Inject payments latency,
observe orders latency/errors, and evaluate timeout/retry budgets and cascading
failure. Document mesh benefits, operational cost and when a mesh is
unnecessary.

**Developer experience (P1).** `aegisctl` deploy, inspect, status and safe
update actions. Self-service creation, validation, diagnostics and clear error
messages. Templates, defaults, golden paths and documentation. Backstage as an
optional later extension.

**FinOps and cost (P1).** AWS Budgets and alerts with deliberately limited AWS
run time. Requests, rightsizing, scaling economics and environment lifecycle
cost. OpenCost/Kubecost attribution where useful. Realistic cost drivers and
trade-offs, not invented savings.

**Multi-cluster and advanced operations (P2).** Argo CD ApplicationSet or
equivalent. Cluster upgrades, drift, bootstrap, DR and version compatibility.
Multi-region consistency trade-offs, traffic management and failure domains.
Policy propagation and tenancy across clusters.

**Operational governance (cross-cutting).** Approvals, promotion, release notes,
change history and rollback authority. Incident roles, escalation, on-call,
alert quality, runbooks and postmortems. Least privilege for humans and
automation. Onboarding/offboarding, access review, audit logging and security
exceptions. Adoption, golden paths and developer feedback. Service ownership,
dependency maps, supportability and handover.

### Completion tiers

**Required.**
- Go CRD/controller with documented convergence, tests and failure cases.
- AWS/Terraform infrastructure and a reproducible local setup.
- Secure CI and GitOps CD with GitHub Actions, ECR, Argo CD and Helm/Kustomize.
- Kubernetes deployment, RBAC, secrets, and network/TLS basics.
- Core metrics, logs, alerts, a runbook and a failure demonstration.

**Target.**
- Multi-tenant ownership, quotas, policies and reliable lifecycle cleanup.
- Fuller security, workload identity and supply-chain protection.
- Load/scaling evidence and controlled controller/workload failure recovery.
- Argo Rollouts, deployment safety, SLOs and incident documentation.
- Database backup/restore with measured recovery.
- Architecture decisions defended with evidence and stated limitations.

**Stretch.**
- Service mesh, mTLS and traffic investigations.
- A polished Go CLI and self-service workflows.
- Advanced policy, signing/provenance, deployment approval and cost attribution.
- Deep controller performance work: API pressure, queue tuning, large-scale
  benchmarks.
- KEDA, Karpenter, multi-cluster GitOps, Chaos Mesh/LitmusChaos, Backstage and
  runtime security.

## Consequences

A capability is marked complete in the roadmap only with reproducible
instructions and real evidence. Delivery can slip; scope is reprioritised by
*when*, not *whether*.
