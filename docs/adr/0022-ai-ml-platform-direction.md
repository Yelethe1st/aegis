# ADR 0022: Integrate AI and ML workloads into the Aegis platform direction

Status: accepted direction; implementation choices require follow-up ADRs.

## Context

[ADR 0003](0003-platform-scope-and-architecture.md) defined Aegis as a general
CPU application platform and placed GPU training and LLM serving in a separate
Atlas project. The intended product direction has changed: Aegis should provide
one secure deployment and operations experience for application, agent, and
ML workloads, including GPU-backed workloads. The current implementation does
not yet provide these capabilities; the roadmap must distinguish direction
from shipped and validated behavior.

## Decision

Aegis owns the integrated developer contract, tenancy and security policy,
GitOps lifecycle, workload status, observability integration, cost attribution,
and operational documentation for services, agents, jobs, training, and model
serving.

Aegis will integrate mature Kubernetes ecosystem components for specialized
workload execution. Separate repositories or components are acceptable where
they improve release, ownership, or blast-radius boundaries, but they remain
part of the Aegis supported platform experience and must share compatibility,
identity, policy, status, and evidence conventions.

The existing `PlatformApplication` remains focused on long-running service and
inference workloads. Jobs, training runs, model deployments, and agent
capabilities require explicit API design or upstream APIs; they must not be
added as an unbounded collection of fields to one resource. GPU and ML
capabilities become in-scope. Hardware profiles, queueing/scheduling, model
serving, artifact lineage, agent tool permissions, and data governance each
need follow-up decisions before implementation.

The target and acceptance gates are documented in
[AI and ML platform direction](../ai-ml-platform.md). Current state remains in
the [roadmap](../roadmap.md). No capability is considered delivered because it
appears in the target architecture.

## Consequences

- ADR 0003's companion-project boundary that excludes GPU workloads, model
  artifacts, and Kueue is superseded. Its broader ownership boundaries and
  preference for standard components remain useful where they do not conflict
  with this decision.
- The product scope and security review burden grow. Teams must sequence work
  behind real-cluster operations, tenant onboarding, audit, recovery, and
  supportability rather than treating model deployment as only a container
  scheduling problem.
- Aegis will not build a custom GPU scheduler, training engine, model registry,
  or inference runtime by default. Each integration needs an ADR, compatibility
  policy, threat model, upgrade plan, and end-to-end validation.
- Documentation must label capabilities as implemented, experimental,
  planned, or unsupported, and name the environment where evidence exists.
- AI agent access is treated as workload security: tool use, data access,
  egress, identity, audit, and human approval boundaries are explicit.

## Follow-up decisions

1. Workload API strategy for jobs and distributed training.
2. GPU hardware profiles, queueing, fairness, and interruption policy.
3. Model artifact storage, lineage, evaluation gates, and serving runtime.
4. Agent tool identity, approval, egress, memory, and audit contract.
5. Prompt/data telemetry, retention, tenant isolation, and redaction policy.

