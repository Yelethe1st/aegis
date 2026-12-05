# Autoscaling and controller scale validation — 5 December 2026

## Environment

- macOS arm64, Docker 28.5.1, Kind 0.31.0, Kubernetes 1.35.0, Calico, two
  nodes.
- metrics-server v0.9.1, installed by `make scaling-up`.
- One controller replica, with default concurrency (one reconcile at a time).
- Docker shared the host with an unrelated nine-container project, so read
  the timings as a busy laptop's, not a dedicated cluster's.
- No cloud resources were used.

Decisions: [ADR 0014](adr/0014-autoscaling-and-scale.md).

## Passed

All stages passed in CI order on a freshly created cluster:

| Stage | Specs |
| --- | --- |
| `make test-lifecycle` | 7 |
| `make test-isolation` | 9 |
| `make test-observability` | 7 |
| `make test-delivery` | 6 |
| `make test-scaling` | 8 |
| `make test-gitops` | 9 |

Every lab install target also succeeded: `local-up`, `monitoring-up`,
`delivery-up`, `scaling-up` and `gitops-up`.

The isolation suite now also checks HPA permissions in both tenants:
- Developers can read their own HPAs.
- They cannot read the other tenant's HPAs.
- They cannot create or patch HPAs.
- They cannot patch a Deployment's scale subresource.

`make test` adds unit and envtest coverage:
- CRD defaults and CEL bounds.
- The HPA rendered for a Deployment and for a canary's Rollout.
- The autoscaler's replica count kept across reconciles, with a second
  reconcile changing nothing.
- Readiness computed against the autoscaler's count.
- Turning autoscaling off: the HPA is removed and `spec.replicas` restored.
- The HPA deleted by the finalizer.

## Autoscaling exercise

An application in `team-orders` was configured as follows:

| Setting | Value |
| --- | --- |
| CPU request | 10m |
| `minReplicas` | 1 |
| `maxReplicas` | 3 |
| Target CPU utilisation | 50% |
| `spec.replicas` | 2 (ignored while autoscaling is set) |

A probe Pod sent it 200 requests a second, then stopped.

| Step | Result |
| --- | --- |
| Scale out, 1 → 3, under load | 45 s, all three Ready |
| Aegis and the HPA together, over 75 s of resyncs | Deployment generation and replica count unchanged: Aegis did not undo the autoscaler |
| Scale in after the load stopped | First step down after 5 m 37 s, at 1 after 7 m 19 s |
| `autoscaling` removed | HPA deleted, Deployment back to `spec.replicas` (2), application Ready |

Scale-in follows the HPA's default 5-minute stabilisation window, which keeps
the highest recommendation of the last 5 minutes. While the load drains,
the HPA can briefly recommend 2 Pods, so scale-in may take two steps. An
earlier run on the same lab went from 3 to 1 in one step, after 5 m 16 s.

## Controller benchmark

The benchmark created the applications in one `kubectl apply`, waited until
every one was Ready for its current generation, then deleted them all.

Setup:
- Applications ran zero replicas, so this measures the control plane, not
  Pod scheduling.
- They lived in their own namespace, outside tenant quota.

Metrics:
- All figures come from the controller's own metrics in Prometheus.
- The measurement window runs from the start of each step to one scrape
  (30 s) after it ended.
- Counts are `increase()` estimates over that window.
- At a 30 s scrape interval, the sampled work-queue depth misses bursts
  shorter than a scrape, so it reads 0.

| Step | Time | Reconciles | Reconcile errors | p99 reconcile | API writes | Max memory |
| --- | --- | --- | --- | --- | --- | --- |
| Baseline, no applications, idle 2 min | — | 16 | 0 | 0.048 s | 88 | 56 MiB |
| Create 10 | 2 s to all Ready | 73 | 2 | 0.097 s | 233 | 57 MiB |
| Delete 10 | 1 s to all gone | 88 | 0 | 0.039 s | 143 | 58 MiB |
| Create 50 | 10 s | 329 | 1 | 0.145 s | 594 | 58 MiB |
| Delete 50 | 2 s | 278 | 0 | 0.075 s | 532 | 57 MiB |
| Create 100 | 19 s | 804 | 0 | 0.084 s | 1302 | 60 MiB |
| 100 idle, 2 min | — | 510 | 0 | 0.010 s | 77 | 62 MiB |
| Delete 100 | 2 s | 642 | 0 | 0.023 s | 1119 | 62 MiB |

The baseline window also includes the tenants' two sample applications and
the autoscaling demo.

### What the numbers show

- **Creation time grows linearly**, about 5 applications a second with one
  reconcile at a time. Each new application costs about 13 API writes:
  - adding the finalizer;
  - creating the Deployment and the Service;
  - the status updates;
  - the Events.
- **Deletion is fast**: under 2 s for 100.
- **Memory grows by about 6 MiB** from no applications to 100.
- **An idle controller rewrites nothing.**
  - Over 2 minutes with 100 applications, no application, Deployment or
    Service got a new `resourceVersion`. The test asserts this.
  - The 510 reconciles are the 30 s resync for each application. They read
    from the cache and write nothing.
  - The 77 client writes match the no-application baseline (88). So they are
    the controller's own background traffic, chiefly leader election
    renewing its Lease every 2 s, not rewrites of applications.
- **Reconcile errors (3 in total) were all optimistic-concurrency
  conflicts.** A write raced a newer version of the object. Each one was
  retried and converged; every application reached Ready.

Rate-limiter and concurrency tuning are not changed by this stage.
Increasing concurrent reconciles is the obvious lever if creation latency
matters at larger counts. It should be measured the same way before and
after the change.

## Issues found and fixed

- **The idle check measured the wrong thing.** It first asserted on client
  write counts. Leader election's Lease renewals (about 60 every 2 minutes)
  made it fail, although no object had changed. It now compares the
  `resourceVersion` of every application, Deployment and Service before and
  after the idle period, and reports the write count against a baseline.
- **The scale-in check timed out.** On a slower run the HPA scaled 3 → 2
  and reached 1 only after the 9-minute limit. That is the stabilisation
  window's two-step behaviour, reproduced and observed directly. The test
  now checks the first step down within 8 minutes, and `minReplicas` within
  12.

## Not validated

- Autoscaling on EKS.
- Memory or custom metrics, KEDA, Karpenter.
- Benchmarks with running Pods.
- Benchmarks beyond 100 applications, or with several controller replicas.
