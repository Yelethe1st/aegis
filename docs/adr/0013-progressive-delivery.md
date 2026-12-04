# ADR 0013: Canary delivery with Argo Rollouts

Status: accepted.

## Context

Every application rolled out as a native Deployment rolling update. A bad
release reached every Pod before anyone could tell, and nothing measured it
or stopped it (the "new version increases errors" scenario in
[ADR 0006](0006-operating-scenarios-and-evidence.md)). ADR 0003 sets the
target: a `rollout` field on the application, with canary traffic handled by
a mature rollout controller "rather than pretending the CRD implements it".
[ADR 0004](0004-capability-inventory-and-priorities.md) names Argo Rollouts.
The lab now has Prometheus ([ADR 0012](0012-observability.md)) to measure a
canary with.

## Decision

1. **API: `spec.rollout`.** `strategy` is `RollingUpdate` (the default: a
   Deployment, as before) or `Canary`. `Canary` requires `canary.steps`: 1 to
   10 increasing weights from 1 to 99, each held for 30 to 3600 seconds. It
   also allows `canary.analysis.minSuccessPercent`. The CRD schema and a CEL
   rule enforce what they can, and the shared `Validate()` adds the
   increasing-weights rule, so `aegisctl validate` and the controller agree.
   Only timed pauses are offered: in a GitOps platform, a canary must not wait
   for a manual promotion that only a cluster write could give.
2. **Aegis renders an Argo Rollouts `Rollout` in place of the Deployment.**
   - Aegis owns the Rollout's spec, as it does every child: controller
     reference, finalizer cleanup, and refusal to adopt a foreign object.
   - Argo Rollouts owns the Rollout's ReplicaSets, steps and status.
   - Aegis maps the Rollout's phase to the application's `Ready` condition:
     `Healthy` is ready, `Degraded` is `RolloutFailed`, and anything else is
     `Progressing`. It does this only once Argo Rollouts has observed the
     current Rollout generation.
   - Argo Rollouts' alternative is a Rollout that references an existing
     Deployment (`workloadRef`) and scales it to zero. That would put two
     controllers on the Deployment's `replicas`, against ADR 0003's
     ownership rule.
3. **No Go dependency on Argo Rollouts.** The Rollout is handled as
   unstructured content. Argo Rollouts publishes its API types only inside
   its main module. That module's dependencies pin `k8s.io/kubernetes`, which
   would hold back Aegis's `k8s.io/*` versions.
   - Instead, the envtest suite loads the pinned release's Rollout CRD
     (`test/crds/argo-rollouts`). `make update-test-crds` extracts it,
     unchanged, from the checksummed `install.yaml`.
   - So every Rollout Aegis writes passes the real schema, and the suite
     shows that a second reconcile changes nothing.
4. **Argo Rollouts is optional.** The controller checks at startup whether
   the cluster serves the Rollout kind, and only then watches Rollouts.
   Without it, a `Canary` application reports `ReconcileFailed` with a
   message saying Argo Rollouts is missing. Every other application works.
5. **Analysis gates every step.**
   - After each step's pause, an inline analysis step runs the platform's
     `ClusterAnalysisTemplate` `aegis-success-rate` (`config/delivery`).
   - It measures the canary Pods' share of non-5xx requests over the last
     minute, from Prometheus, against the threshold.
   - The next weight, and the final promotion, happen only after a passing
     measurement. A failing one aborts the rollout.
   - A canary that answered no requests fails too: no evidence, no
     promotion.
   - A canary whose Pods never become available is aborted at the progress
     deadline (`progressDeadlineAbort`).
   - Background analysis was considered and rejected: with short pauses, it
     can let a release be promoted before enough measurements have failed.
6. **Metrics contract.**
   - An analysed application serves `http_requests_total` with a `code`
     label on `/metrics` at its port. These are the name and label that
     `promhttp` instrumentation uses.
   - Aegis labels the application's Pods `platform.aegishq.dev/metrics: enabled`.
   - A platform PodMonitor scrapes those Pods in any namespace. It keeps the
     target's own namespace and pod labels (`honorLabels: false`), and adds
     the application name and canary hash from Pod labels.
   - Each tenant's NetworkPolicy admits the `monitoring` namespace's
     Prometheus Pods to the application port only.
7. **Tenants read, never write, Rollouts and AnalysisRuns.**
   - The developer Role gains `get`, `list` and `watch` on both, in its own
     namespace.
   - Tenants cannot create AnalysisRuns or templates. So they cannot run
     their own queries against the shared Prometheus, or promote past or
     retry a failed gate.
   - Recovery is a reverted commit: Argo Rollouts goes straight back to the
     stable ReplicaSet.
8. **Strategy switches run both workloads briefly.** When an application
   switches between `RollingUpdate` and `Canary`, Aegis creates the new
   workload next to the old one, and the Service selects both. Aegis deletes
   the old workload once the new one is ready.
9. **Lab install from the release manifest**, as for Argo CD and Kyverno.
   - `make delivery-up` installs Argo Rollouts v1.10.2's `install.yaml`.
   - It is pinned by version and SHA-256 in `deploy/argo-rollouts/release.env`,
     because the release's own checksum file covers only the CLI binaries.
   - It installs into a namespace that enforces the restricted Pod Security
     profile.

10. **Graceful termination for every generated Pod.** The first full lab
    run lost 3 of 283 requests while a strategy switch stopped the old Pods:
    the container received SIGTERM while its endpoint was still routed. Aegis
    now gives every application container a 5-second `preStop` sleep (the
    kubelet's built-in sleep action, so no binary is needed in the image),
    which Kubernetes recommends so endpoints are removed before SIGTERM. The
    sample application also drains in-flight requests on SIGTERM. This
    changes the Pod template, so upgrading the controller rolls every
    application once.

## Accepted limitations

- **No traffic routing.** Without an ingress, Gateway or mesh, a weight is a
  share of the Pods, rounded to whole replicas (Argo Rollouts' basic canary).
  With few replicas, steps are coarse. Gateway API traffic routing belongs to
  the Network/TLS stage.
- **The controller must restart after Argo Rollouts is installed**, because
  it decides at startup whether to watch Rollouts. `make delivery-up` does
  this. Controllers with optional dependencies commonly work the same way.
- **The Prometheus address in `config/delivery` is the lab's.** Another
  cluster must patch it in its overlay. With no reachable Prometheus, every
  gate errors and the canary aborts, so the failure is safe.
- **Admission to tenant ports is by Pod label** in the `monitoring`
  namespace. Anyone who can create Pods there can pass it; that namespace is
  for platform administrators only.
- **A strategy switch briefly needs quota for both workloads**, at most twice
  the replicas.
- **Requests during Pod replacement depend on the application.** Aegis
  delays SIGTERM (decision 10), but an application that exits on SIGTERM
  without draining can still drop requests in flight. The
  [validation](../validation-delivery.md) records the measured counts.

## Consequences

- CI runs `make delivery-up` and `make test-delivery` after the
  observability stage. The e2e suite:
  - switches strategies under load;
  - promotes a healthy release through both gates;
  - aborts a deliberately failing release at its first gate;
  - recovers by reverting;
  - checks that only Prometheus reaches tenant application ports, in both
    tenants.
- The isolation suite checks the new developer permissions in both tenants
  with SubjectAccessReviews.
- The EKS overlay is unchanged. It runs without Argo Rollouts until the AWS
  stage installs it.
