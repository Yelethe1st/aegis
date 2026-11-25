# ADR 0006: Operating scenarios, evidence standard and demonstration

Status: accepted.

## Context

A platform is only credible when it can be shown operating realistic
organisational scenarios, with evidence that was actually measured.

## Decision

### Operating scenarios

Reproduce six to eight of these completely; the rest stay in the backlog.

| Scenario | Shows |
| --- | --- |
| New developer joins | Onboarding, team membership, access scopes, RBAC |
| Team creates a service | Self-service, templates, tenancy, policies |
| Pull request is opened | Build/test/lint/scan, PR validation, review |
| Release is promoted | ECR artefacts, GitOps PR, Argo CD sync, traceability |
| New version increases errors | Canary, observability, alerts, rollback/abort |
| Service sees increased load | HPA/KEDA, capacity decisions, latency, cost |
| Services cannot communicate | DNS, CNI, policies, ingress/mesh debugging |
| Secret must be rotated | Workload identity, External Secrets, propagation and recovery |
| Database unavailable | Incident handling, RTO/RPO, data-safe restore |
| Terraform or GitOps config drifts | Drift detection, ownership and reconciliation |
| Cluster node fails | Pod rescheduling, PDB/capacity, availability |
| Security flaw discovered | Scan, policy gate, remediation and redeployment |
| Cluster upgrade required | Compatibility, upgrade/rollback planning and test |
| Cloud bill rises unexpectedly | Budgets, utilisation, rightsizing, lifecycle and cost controls |
| Controller crashes mid-reconcile | Idempotency, eventual convergence, truthful status |

Each scenario write-up records: preconditions → trigger → expected behaviour →
actual observations → metrics/logs/traces → diagnosis → remediation →
remaining risks → lessons.

### Public deliverables

- A README covering problem, audience, architecture, quickstart, prerequisites,
  supported features and known limitations.
- Reproducible local deployment; cloud instructions with a cost warning and
  teardown.
- Diagrams: components, sequences, network/trust boundaries and the CI-to-GitOps
  release flow.
- Source, tests, CI status, release tags and code quality checks.
- ADRs with trade-offs and rejected alternatives.
- Controller and workload dashboards, sample logs/traces and alert-to-runbook
  links.
- Real load-test data and failure/restore evidence.
- A recorded ~10-minute technical walkthrough including a failure.
- Samples with no production secrets or private employer data.

### Demonstration sequence

1. **Self-service:** submit a `PlatformApplication` by CLI or manifest; show
   generated resources, tenant policy and declarative status.
2. **CI/CD and GitOps:** commit → PR checks → immutable image → GitOps change →
   Argo CD sync → running workload.
3. **Load and scaling:** generate traffic; inspect latency, error and saturation
   metrics; explain scaling decisions and bottlenecks.
4. **Controlled incident:** kill the controller or deploy a faulty revision;
   show recovery or rollback with real logs and metrics.
5. **Engineering analysis:** architecture, limitations, tests, cost, fault
   domains and trade-offs.

## Consequences

- Never claim results that were not measured. Present actual data only.
- Keep personal lab work clearly distinct from production business ownership.
- Validation documents (for example [validation.md](../validation.md)) state
  what was run and what it does not establish.
