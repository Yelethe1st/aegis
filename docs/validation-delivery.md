# Canary delivery validation — 4 December 2026

Environment:
- macOS arm64, Docker 28.5.1, Kind 0.31.0, Kubernetes 1.35.0, Calico, two
  nodes.
- Argo Rollouts v1.10.2, installed by `make delivery-up` from its checksummed
  release manifest.
- kube-prometheus-stack chart 93.3.1.

No cloud resources were used. Decisions are in
[ADR 0013](adr/0013-progressive-delivery.md).

## Passed

Every stage ran on a freshly created cluster, in CI order:

| Stage | Specs | Time |
| --- | --- | --- |
| `make local-up` | | 669 s |
| `make test-lifecycle` | 7 | 57 s |
| `make test-isolation` | 9 | 151 s |
| `make monitoring-up` | | 143 s |
| `make test-observability` | 7 | 547 s |
| `make delivery-up` | | 19 s |
| `make test-delivery` | 6 | 324 s |
| `make gitops-up` | | 166 s |
| `make test-gitops` | 9 | 104 s |

The isolation suite checks the new developer permissions in both tenants with
SubjectAccessReviews:
- each developer can read Rollouts and AnalysisRuns in their own namespace;
- neither can read them in the other tenant's namespace;
- neither can patch Rollouts or their status;
- neither can create AnalysisRuns, AnalysisTemplates, ClusterAnalysisTemplates
  or Experiments.

The observability incident exercise reported: alert pending after 1m0s,
firing after 6m7s, and resolved 54s after the controller was restored.

The other checks:
- **`make test`:**
  - Unit tests for the API rules.
  - The envtest suite against the pinned Rollout CRD. It covers the rendered
    steps and analysis gates, the restricted Pod and `preStop` delay on both
    workloads, a second reconcile changing nothing, phase-to-Ready mapping,
    both strategy switches, the finalizer, refusing a foreign Rollout, and
    a cluster without Argo Rollouts.
  - `aegisctl validate` golden files for valid and invalid canaries.
- **`make kubeconform`:** includes `config/delivery`.
- **`make security-check`:** passes, including the rebuilt sample image.

## Canary exercise

One application, `team-payments/canary-demo`, ran with four replicas. A
probe Pod in the same namespace sent requests to it about 20 times a
second. The probe counted a request as failed if it got an error status or
no response. Each change was a re-apply of the declaration, as an Argo CD
sync of a reviewed commit would be.

| Change | Time to the result | Requests ok | Requests failed |
| --- | --- | --- | --- |
| Rolling update → canary (Deployment replaced by a Rollout) | 19 s to Ready | 387 | 0 |
| Healthy release: 25% and 50% steps, 30 s pauses, two analysis gates | 1 m 43 s to Ready | 2030 | 0 |
| Failing release: every response 500 | 42 s to `RolloutFailed` | 700 | 145 |
| Revert to the stable release | 2 s to Ready | 60 | 0 |
| Canary → rolling update (Rollout replaced by a Deployment) | 15 s to Ready | 272 | 0 |

### Failing release

The canary got 25% of the Pods. Its first analysis gate measured a 0%
success rate and aborted the rollout. No later step ran.

The 145 failed requests are the share that reached the canary Pod between
its start and its removal. No request failed after the canary Pod was
gone. The application turned `Ready: False` with reason `RolloutFailed` and
a Warning Event. Its `AegisApplicationNotReady` alert went pending.

### Revert

Reverting the image returned to the stable ReplicaSet with no new canary,
and the alert cleared.

### Removing the Rollout

The garbage collector removed the Rollout's AnalysisRuns along with it.

### Network access

A Pod in the `monitoring` namespace that is not Prometheus was refused by
the application port in both tenants. Prometheus itself scraped all four
canary Pods.

## Issues found and fixed

- **A faulty release could be promoted.** Background analysis, the first
  design, can let a faulty release through before enough measurements fail
  when pauses are short. Each step is now gated by an inline analysis that
  must pass before the next weight.
- **Requests lost while Pods stopped.** The first full run lost 3 of 283
  requests while a strategy switch stopped the old Pods. The containers got
  SIGTERM while their endpoints were still routed. Fixed by:
  - a 5-second `preStop` sleep on every generated container;
  - graceful shutdown in the sample application.

  Every change above that doesn't deliberately serve 500s now loses no
  requests.
- **`kubectl auth can-i` fails before Argo Rollouts is installed.** It
  cannot answer for a resource type the cluster doesn't serve yet, which is
  the case in CI order. The isolation suite now asks the authorizer directly
  with SubjectAccessReviews, with every API group spelled out, so a mistyped
  group cannot make a denial pass vacuously.
- **Observability check raced a fresh Prometheus.** It could evaluate
  `AegisControllerDown` before its first scrape and hold it pending for one
  evaluation. The "no alerts in a healthy lab" check now waits for that to
  settle.
- **Wrong image count in the install script.** The Argo Rollouts manifest's
  CRD schemas contain `image:` properties. The install script's image
  extraction now ignores lines with no value.

## Not validated

- Canary traffic routing.
- Argo Rollouts on EKS.
- Latency-based analysis.
- Canaries for applications without the metrics contract (pauses only).
