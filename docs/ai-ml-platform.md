# Aegis AI and ML platform direction

Status: target architecture. This document describes the intended platform; it
does not claim that the capabilities below are implemented. Current evidence
and delivery status remain in the [roadmap](roadmap.md).

## Mission

Aegis will be a secure, self-service platform for deploying and operating
software, AI agents, model serving, and ML workloads on Kubernetes. It should
make the common path straightforward for application, platform, cloud,
infrastructure, security, and ML engineers while keeping policy, reliability,
cost, and audit controls enforceable by the platform team.

“Complete” means an integrated and supportable set of workflows, not a
replacement for every cloud service or open-source project. Aegis owns the
developer contract, policy and tenancy boundaries, integrations, lifecycle,
status, and operational experience. Mature ecosystem components own specialized
execution such as GPU scheduling, distributed training, model serving, and
telemetry storage. Integrations must have pinned versions, compatibility
guidance, least-privilege configuration, and end-to-end evidence.

## User outcomes

| Engineer | Outcome |
| --- | --- |
| Application and agent developer | Start from a template, declare an agent or service, connect approved tools and models, and promote through reviewed Git changes. |
| ML engineer | Package and deploy a model, run repeatable training and evaluation jobs, track artifacts and lineage, and serve approved model versions. |
| Platform engineer | Install, upgrade, onboard tenants, manage capacity, and see health across clusters using documented and repeatable workflows. |
| Cloud / infrastructure engineer | Provision cluster, GPU, storage, network, identity, and registry foundations as reviewed infrastructure with cost and recovery evidence. |
| Security engineer | Set enforceable workload, model, artifact, identity, data, and agent-tool policies; inspect audit evidence and exceptions. |
| SRE / operations engineer | Define service objectives, route actionable alerts, diagnose incidents, roll back safely, and rehearse recovery. |

## Product boundaries

The platform has four layers:

1. **Aegis control plane and experience:** versioned APIs, `aegisctl`, templates,
   policy, tenancy, GitOps integration, status, audit links, and documented
   lifecycle contracts.
2. **Kubernetes runtime and cloud foundations:** clusters, node pools, GPU
   capacity, storage, network, workload identity, registries, and environment
   provisioning.
3. **Workload capabilities:** services and agents; batch and scheduled jobs;
   training and evaluation; model packaging and serving; data and event
   integrations.
4. **Operations and governance:** telemetry, SLOs, delivery, cost, security
   evidence, incident response, backup, restore, upgrades, and fleet management.

Aegis should integrate standard components through explicit APIs and supported
profiles. It should not create a second scheduler, model registry, training
engine, or observability backend without an ADR showing why existing standards
cannot meet the need. The existing Atlas boundary in
[ADR 0003](adr/0003-platform-scope-and-architecture.md) is superseded by
[ADR 0022](adr/0022-ai-ml-platform-direction.md): GPU and ML capabilities are
now in the Aegis product direction, with implementation allowed in separately
versioned components or repositories where that improves ownership and release
safety.

## Workload contracts

The current `PlatformApplication` remains the service and HTTP inference path.
It should not become a single giant resource with fields for every workload.
Design separate versioned contracts, or adopt upstream workload APIs, for:

| Contract | Intended work | Required lifecycle and status |
| --- | --- | --- |
| Service / agent | Long-running APIs, workers, tool-using agents | Readiness, rollout, identity, secret references, network policy, resource use, SLO and cost attribution |
| Batch job | Finite evaluation, data preparation, embedding, and inference jobs | Queue state, retries, deadlines, logs, output references, cancellation, and terminal result |
| Training run | Distributed or single-node training | Queue and admission, gang scheduling where needed, checkpoints, interruption handling, artifact output, and reproducibility metadata |
| Model deployment | Online or batch model serving | Model/artifact digest, runtime profile, accelerator request, autoscaling, rollout and rollback, health, and per-model telemetry |
| Agent profile | Agent image plus approved tool/model/data permissions | Explicit capabilities, identity, egress policy, resource/deadline limits, audit trail, and human approval boundaries for sensitive actions |

Contracts must use immutable image and model artifact references, explicit
resource profiles, schema validation, observed generation, stable conditions,
and clear deletion semantics. Long-running and finite work must have different
readiness and completion meanings. The platform must not treat a Kubernetes Pod
being Ready as proof that a model or agent is behaving correctly.

## AI/ML capability map

### Compute and scheduling

- Support CPU, memory, ephemeral storage, GPUs and other accelerators through
  Kubernetes resource requests and tested node profiles.
- Define accelerator discovery, drivers/device plugins, node labels, taints,
  topology and upgrade ownership for each supported hardware profile.
- Add queue-based admission and fair sharing for scarce accelerators, with
  tenant quotas, priority classes, borrowing/preemption policy, queue visibility,
  and cancellation. Select a Kubernetes-native queue/scheduler integration in
  an ADR before implementation.
- Support interruption-tolerant jobs with checkpoint and retry guidance; make
  Spot use opt-in and observable.
- Test fragmentation, starvation, noisy-neighbour behavior, quota exhaustion,
  and node loss. Never promise GPU availability from a quota alone.

### Training, evaluation, and artifacts

- Provide repeatable job templates for data preparation, training, evaluation,
  and scheduled runs, with source commit, container digest, dataset reference,
  parameters, random seed where applicable, and output artifact recorded.
- Store models and datasets in tenant-scoped artifact locations using workload
  identity, encryption, retention, and access audit. Do not place large model
  blobs in Git or Kubernetes Secrets.
- Record lineage from source and dataset through run, evaluation, model version,
  deployment, and rollback. Promote only immutable artifact digests.
- Gate promotion on policy and declared evaluation evidence (quality,
  performance, safety, and license checks as appropriate). Aegis reports the
  evidence; domain teams own acceptance thresholds.
- Treat data governance, retention, residency, consent, and deletion as
  platform policy inputs, not implicit assumptions.

### Model serving

First slice, experimental and on Kind only: CPU serving of an immutable model
with llama.cpp ([model deployments](models.md), ADR 0024). The rest of this
section is still target.

- Offer supported serving profiles for CPU and GPU inference, including
  autoscaling behavior, concurrency, batching, warm-up, model loading, and
  graceful termination.
- Integrate a selected ecosystem model-serving runtime rather than embedding
  one in the Aegis controller. Document supported model formats, runtimes,
  accelerator combinations, and version compatibility.
- Support canary/shadow evaluation and fast rollback against immutable model
  references. Model quality and safety gates must be distinct from HTTP health.
- Capture request rate, error rate, latency percentiles, queue depth, tokens or
  units processed, accelerator utilization, model load time, and cost where
  the runtime exposes them. Protect sensitive prompts and outputs by default.

### Agents and tool access

- Treat an agent as an untrusted workload with explicit, minimal capabilities.
  Tool access is deny-by-default and granted through named, auditable
  integrations and workload identity, not broad cluster credentials.
- Scope credentials to a workload, environment, and target resource; rotate
  them and avoid exposing values in logs, events, metrics, traces, or assistant
  output.
- Restrict egress to declared destinations, enforce timeouts and per-tool
  budgets, record calls and outcomes, and make high-impact actions require an
  external approval step where configured.
- Support human review, cancellation, replay-safe operations, and idempotency
  for agent actions that can change external state.
- Keep model/provider credentials and tool credentials separate. Tenant
  isolation must cover prompt data, retrieved documents, memory stores, logs,
  and tool outputs as well as Kubernetes resources.
- Document prompt injection, data exfiltration, untrusted tool output, and
  model-provider outage scenarios in the threat model and test suite.

## Security and trust requirements

Every workload type inherits the existing tenant isolation and supply-chain
rules and adds workload-specific controls:

- Signed, digest-pinned images and model artifacts; provenance and SBOM or
  equivalent component inventory; vulnerability and license policy.
- Restricted Pod security, non-root execution where supported, read-only root
  filesystem, seccomp, no unnecessary capabilities, no API token by default,
  and explicit exceptions with an owner and expiry.
- Short-lived workload identity and least-privilege access to cloud, data,
  registry, model, and tool resources. No static cloud credentials in manifests.
- Admission policy for accelerator profiles, privileged devices, host access,
  network egress, model sources, and agent capabilities.
- Separate control-plane, tenant, model-data, and observability trust
  boundaries. State where namespace isolation is insufficient and when a
  dedicated node pool or cluster is required.
- Audit actor, Git revision, artifact digests, policy decision, deployment,
  identity use, and sensitive tool invocation without recording secret values
  or raw prompts by default.
- A documented exception path with risk owner, scope, compensating controls,
  expiry, and review evidence.

Threat-model reviews and cross-tenant adversarial tests are required before
claiming isolation for a new data plane or integration.

## Operations, observability, and cost

- Define separate service, job, training, model, agent, and platform health
  semantics. Expose conditions and actionable diagnostics through Kubernetes,
  CLI, and documented dashboards.
- Establish SLOs for platform API/reconciliation, scheduling latency, job
  completion, inference availability/latency, and agent/tool reliability where
  measurable. Use error budgets to guide rollout and capacity decisions.
- Provide tenant-scoped metrics, logs, traces, and alerts. Redact secrets and
  apply explicit retention and access policies to prompts, completions,
  retrieved content, and training data references.
- Attribute cost to tenant, workload, model, and accelerator including idle
  capacity, storage, data transfer, and shared infrastructure. Show queue wait
  and utilization alongside spend; distinguish estimates from billed cost.
- Provide runbooks and tested procedures for GPU/node failure, stuck queues,
  bad model rollout, provider outage, compromised tool credential, runaway
  agent, data restore, and platform upgrade.
- Define supported versions, compatibility matrix, release cadence, upgrade
  and rollback process, backup scope, RPO/RTO targets, and support ownership.

## Delivery roadmap and acceptance gates

The full implementation backlog belongs in the
[platform roadmap](roadmap.md). Work proceeds in gates so the breadth does not
outpace evidence:

1. **Foundation:** real-cluster install, packaged deployment, upgrade/rollback,
   API lifecycle and tenant onboarding. Acceptance: a new operator can deploy,
   upgrade, recover, and remove a test environment from documented steps.
2. **Operational baseline:** SLOs, alert routing, logs/traces, audit trail,
   cost allocation, restore and failure exercises. Acceptance: incidents are
   observable and recovery outcomes are measured on a real cluster.
3. **GPU capacity:** supported accelerator node profile, device discovery,
   queue/admission, quota and fairness policy. Acceptance: competing tenants
   demonstrate bounded allocation, explainable queue state, recovery after
   interruption, and measured utilization/cost.
4. **ML lifecycle:** repeatable training/evaluation, artifact lineage, model
   promotion and serving. Acceptance: a model is trained or imported, evaluated,
   promoted by digest, served, observed, and rolled back with evidence.
5. **Agent lifecycle:** agent template, scoped tool identity, egress controls,
   audit, redaction, approval hooks and runaway limits. Acceptance: allowed
   actions work, forbidden cross-tenant and undeclared actions fail, and a
   simulated compromise is contained and diagnosable.
6. **Scale and governance:** multi-cluster/fleet operations, data governance,
   compliance evidence, capacity planning and documented support. Acceptance:
   upgrades and failure drills cover the supported fleet and published service
   objectives.

Each capability is marked complete only with reproducible documentation,
automated tests at the appropriate unit/integration/e2e layers, security review,
operational runbooks, and measured evidence on its claimed target environment.
Kind is useful for fast feedback but cannot by itself establish cloud, GPU,
performance, or production readiness.

## Explicit non-goals

- Building a foundation model, general-purpose agent framework, or proprietary
  training algorithm.
- Claiming that policy eliminates model risk, prompt injection, data leakage,
  or unsafe outputs.
- Supporting every cloud, accelerator, model format, scheduler, and inference
  runtime at once. Publish a tested support matrix and expand it deliberately.
- Storing prompt or training data by default. Data collection must be an
  explicit, governed choice.

