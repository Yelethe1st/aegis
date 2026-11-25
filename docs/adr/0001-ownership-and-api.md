# ADR 0001: Kubernetes-native ownership and a narrow first API

Status: accepted for the local foundation.

Terraform will own AWS foundations. Argo CD will own application declarations.
Aegis owns same-namespace Deployments, Services and application status. Native
Kubernetes controllers own Pods, endpoints and rollout mechanics. The CLI renders
reviewable manifests; it does not apply them or bypass GitOps.

The first API exposes image, TCP port, replicas and CPU/memory requests/limits.
It uses native rolling Deployments. Exposure, HPA and canary fields from the target
API in ADR 0003 are not implemented yet. CLI validation rejects unknown fields; Kubernetes
clients should use strict field validation because unknown CRD fields can otherwise
be pruned. TCP probes establish reachability, not business-level health.

All children have a controller owner reference. Existing same-name objects without
the application's UID are never adopted or deleted. A finalizer deletes owned
Deployments and Services and waits for them to disappear before releasing the CR;
Kubernetes garbage collection also provides a fallback. It does not wait for every
Pod to terminate or manage external resources. A future external-resource feature
must extend the cleanup contract and tests.

Every reconciliation recomputes desired state, so partial creation or controller
restart needs no in-memory recovery log. Errors return to the controller-runtime
rate-limited queue; optimistic locking protects CR metadata and status patches.
Status updates are skipped when unchanged. Child watches and a periodic requeue
repair drift. Available requires observed Deployment generation and all requested
replicas at the current revision. No automatic rollback is claimed.

Workloads run as UID 10001 with read-only root filesystems, no capabilities, no
privilege escalation and no mounted API token. Applications requiring different
runtime contracts need an explicit future API design, not ad-hoc exceptions.

The platform controller is privileged across namespaces and is part of the trusted
computing base. Developer RBAC is namespace-scoped; namespace provisioning is an
administrator operation. This is a cooperative tenant model, not a hostile-tenant
security guarantee. Calico enforces local NetworkPolicies; see the tenant isolation test suite.
Image policy and cloud enforcement remain follow-ups.

Dependencies align controller-runtime 0.23 with Kubernetes Go libraries 0.35 and
a Go 1.26.11 build toolchain after security remediation, following the upstream compatibility table:
https://github.com/kubernetes-sigs/controller-runtime#compatibility
