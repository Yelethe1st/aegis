# Aegis implementation roadmap

This roadmap tracks Aegis implementation milestones and the evidence needed to
complete them. The control plane builds on Kubernetes
[custom resources](https://kubernetes.io/docs/concepts/extend-kubernetes/api-extension/custom-resources/)
and [controllers](https://kubernetes.io/docs/concepts/architecture/controller/).
Project-specific capabilities and priorities are listed below; local test results
do not establish production readiness. See [validation evidence](validation.md).

| Platform area | Current state | Next acceptance evidence |
| --- | --- | --- |
| Source workflow | Public GitHub repository (secret scanning with push protection, private vulnerability reporting, approval for first-time contributors' workflow runs, SHA-pinned Actions required), single-maintainer pushes to `main`, grouped Dependabot updates, CI on every push | Protected branches and required reviews once there is a second contributor; release tags |
| CI | Go checks, Kind/GitOps tests, image vulnerability gates, redacted secret checks, SBOMs and pinned Actions; controller and tenant images published to GHCR as linux/amd64 + linux/arm64 indexes, each platform gated by Trivy, with keyless cosign signatures, SLSA provenance and per-platform SBOM attestations, verified in the job | ECR via the EKS overlay |
| GitOps | Argo CD Core, tenant projects and write RBAC, real local Git fixture, health checks and integration suite; dev and prod environments (one cluster each), both running signed GHCR releases by digest, prod read from GitHub, and a CI promotion gate that runs the clusters' admission policies and requires dev first (ADR 0010) | Prod synced on EKS, a staging environment, required reviews once there is a second maintainer |
| Cloud/IaC | Terraform for the prod environment (ADR 0011): VPC, EKS (access entries, private nodes, VPC CNI network policy, Graviton), immutable ECR, GitHub OIDC release role, cost budget, S3 state with native locking; checked offline in CI (fmt, validate, mocked `terraform test`, Trivy) | First real plan and apply in an AWS account, cluster software install, teardown and cost evidence |
| Runtime | CRD, Deployment/Service controller, container, Kind workflow; Kustomize overlays for Kind and EKS (the EKS overlay runs the signed controller release with two replicas and no lab registry, and is rendered, schema-checked and policy-tested but not yet applied to EKS) | EKS overlay applied to a real cluster, Helm packaging, storage contracts |
| Network/TLS | ClusterIP, Calico VXLAN and bidirectional isolation test suite; `spec.exposure` publishes an application over HTTPS through Gateway API: an HTTPRoute per application on a per-tenant listener of the platform Gateway, Envoy Gateway and a cert-manager lab CA in Kind, readiness including route acceptance, e2e for TLS trust, cross-tenant hostname theft and the Gateway-to-tenant network boundary (ADR 0015) | Gateway on EKS behind a load balancer, public DNS (ExternalDNS) and ACME certificates, per-tenant ListenerSets |
| Identity/secrets | Scoped developer RBAC, hardened workloads | EKS workload identity, External Secrets, Secrets Manager and rotation experiment |
| Observability | Structured controller logs, `events.k8s.io/v1` Events on change and Ready transitions; metrics over authenticated HTTPS (Kubebuilder scaffold) with a per-application readiness gauge; ServiceMonitor, five alert rules with runbooks (unit-tested with promtool) and a Grafana dashboard in `config/prometheus`; Kind lab Prometheus and Grafana (kube-prometheus-stack) with an e2e incident exercise measuring alert fire and resolve times (ADR 0012) | Alertmanager routing, logs (Loki), traces (OpenTelemetry), SLOs with error budgets, monitoring on EKS |
| Policy | Schema/runtime validation, pod security, Trivy scan denial, Kyverno admission policy (approved registry and digest-pinned images, denied in both tenants and in the Argo CD sync path), signed admission per team (keyless Cosign from the tenant release workflow, checked against real GHCR releases in e2e, on Pods and at the `PlatformApplication` itself; ADR 0009) | Per-team repositories, production admission policies, runtime security |
| Tenancy | Two tenants, quotas, LimitRange, RBAC and executable network/admission tests | Noisy-neighbour load experiment; onboarding lifecycle |
| Control plane | Create/update/delete, ownership, finalizer, conditions, Events, retries, leader election, RBAC generated from markers; unit tests for conflict, transient write and read failures; measured at 10, 50 and 100 applications (convergence, deletion, reconciles, API writes, memory, and no rewrites when idle) in Kind | Benchmarks with running Pods and on EKS, rate-limiter tuning if a measurement shows a bottleneck, and `v1alpha1` → `v1beta1` migration with a conversion webhook |
| Delivery | Native Deployment rolling updates, or per application an Argo Rollouts canary (`spec.rollout`) with timed steps, each gated by a Prometheus success-rate analysis; abort on failed analysis or progress deadline; recovery by Git revert; strategy switches without downtime; a `preStop` delay on every generated Pod. Kind e2e under load measures promotion, abort, revert and request failures (ADR 0013); exposed canaries are request-weighted through Argo Rollouts' Gateway API plugin (ADR 0015) | Argo Rollouts on EKS, latency analysis, request-weighted routing for in-cluster callers |
| Scaling | Fixed replicas, or `spec.autoscaling`: a CPU-based HorizontalPodAutoscaler for the Deployment or Rollout that alone owns the replica count; metrics-server in the Kind lab; e2e scale out and in under load (ADR 0014) | Memory and custom metrics, KEDA, Karpenter, quota-aware `maxReplicas`, autoscaling on EKS |
| Data | Not implemented | PostgreSQL/migrations/secrets, persistence, backup integrity |
| Recovery | Stateless controller/Service lifecycle exercise | Node/API outage, Velero and database restore, measured RPO/RTO, chaos tooling |
| Mesh | Retained backlog | Istio/mTLS, gateway/orders/payments, latency injection and retry-budget study |
| Developer experience | Cobra CLI: render, two-layer validate (canary settings included), read-only status with generation-aware readiness and Pod/Event (including Rollout) diagnostics, verified live as a tenant developer; shell completion | Safe GitOps updates (open a reviewed change instead of hand-editing YAML), templates, SSO and optional Backstage |
| FinOps | No cloud resources created | Budgets, teardown verification, OpenCost/Kubecost and measured attribution |
| Advanced operations | Retained backlog | ApplicationSet/multi-cluster, upgrade/drift exercises and runtime/eBPF tooling |

Delivery order: local lifecycle, tenant boundaries and local GitOps → hosted delivery and
supply chain → AWS foundations → observability and incident exercise → progressive
delivery, scaling and restore → retained advanced experiments. Each stage needs
reproducible instructions and actual evidence before being marked complete.

