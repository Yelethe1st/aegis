# ADR 0005: Control-plane correctness invariants and failure experiments

Status: accepted. The local controller, isolation and GitOps test suites cover
invariants 2–8 on Kind. Invariant 1 currently relies on namespace-scoped RBAC
only. The critical failure experiment is covered by a unit test, not yet by a
captured live run; the additional experiments are open.

## Context

The value of the control plane lies in how it behaves under abnormal
conditions, not in the length of its tooling list. Correctness therefore needs
explicit invariants and experiments that try to break them.

## Decision

### Invariants

1. Every managed application belongs to an authorised tenant.
2. Repeated reconciliation converges without unintended duplicates.
3. Invalid declarations cannot bypass policy.
4. Deleting an application removes its own managed resources without affecting
   unrelated ones.
5. Transient controller failure does not permanently strand otherwise valid
   resources.
6. Status is truthful: failed rollouts are never reported healthy.
7. Manual edits and drift have defined resolution rules.
8. Two controllers never fight over the same field or resource.

### Critical failure experiment

An application is partially created; the controller crashes, restarts, observes
existing resources, resumes reconciliation and reaches the desired state with no
duplication or corruption. Capture the event timeline, controller logs,
reconciliations, owned resources, status transitions, recovery time and test
assertions.

### Additional experiments

- Controller stops or restarts during update or delete.
- Kubernetes API server temporarily unavailable.
- `resourceVersion` conflict and retry.
- Invalid tenant permissions and admission denial.
- One tenant consumes excessive CPU, memory or requests.
- A bad release raises the error rate during a canary.
- Node loss and workload rescheduling.
- DNS or NetworkPolicy failures.
- Secret rotation and workload restart behaviour.
- Database outage and verified restore.
- Performance at increasing application-resource counts.

### Design questions the documentation must answer

Convergence and failure:
- What are the reconcile loop's convergence guarantees?
- What happens if the controller crashes during resource creation?
- How do retries, conflicts, backoff and idempotency work?
- What prevents duplicates, conflicting writes and orphans?
- How are status conditions defined and updated?
- How is a failed rollout detected and safely handled?
- How are partial failures, deletion/finalizers and orphaned resources handled?
- What happens if the Kubernetes API becomes unavailable?
- What does recovery mean for external effects and databases?

Scale:
- What happens with multiple controller replicas and leader election?
- How do API rate limits and queue depth bound capacity?
- What fails, or must change, at 1,000 services and 100 teams?
- How would the platform scale to many clusters and regions?

Ownership and security:
- Where is the source of truth? Which resources do Terraform, Argo CD and Aegis
  each own?
- How are tenant boundaries and privilege limits enforced, and how are noisy
  neighbours handled?
- Which guarantees do namespaces, RBAC and NetworkPolicy provide, and which do
  they not?
- How is automation prevented from bypassing change and security controls?

Technology choices:
- Why GitOps rather than `kubectl apply` from CI?
- Why Argo CD *and* GitHub Actions rather than one tool for everything?
- Why a service mesh, or why not?
- Why Kubernetes/EKS rather than ECS for this workload?
- When HPA, KEDA or Karpenter?
- Why managed PostgreSQL rather than running it on Kubernetes?
- What drives cost, and how would it be optimised?

## Consequences

New controller features must state which invariants they touch and add tests
or experiments that try to break them. Answers to the design questions belong in
ADRs, runbooks or experiment write-ups, backed by measured evidence.
