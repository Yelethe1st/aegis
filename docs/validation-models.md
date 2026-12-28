# Model deployment validation: 28 December 2026

## Environment

- macOS arm64, Docker 28.5.1, Kind 0.31.0, Kubernetes 1.35.0 with containerd
  2.2.0, Calico, two nodes sharing one Docker VM of 11 vCPUs and about
  12GiB.
- The existing lab, redeployed with `make local-up`, then
  `make models-up` (with monitoring already up from `make monitoring-up`).
- llama.cpp `server-b13151` (arm64 image from the pinned index digest) and
  SmolLM2-135M-Instruct Q4_K_M, 105 MB, checksum verified.
- No cloud resources, accounts or credentials were used.

Decisions: [ADR 0024](adr/0024-model-deployments.md).

## Passed

| Check | Result |
| --- | --- |
| `make test-models` | 5 of 5 specs, 2 minutes |
| `make test-isolation` | 9 of 9 specs, now including model RBAC for developers and the assistant in both tenants, the five-model quota, and admission of model images and image volumes |
| `make test-policies` | 56 of 56 (Kind and EKS policies), including model images by digest, a tag-only or hub model denied, a model Pod with the pinned runtime, an image volume from an unapproved registry denied, and another llama.cpp digest denied |
| `make test` | The model envtest specs: CRD defaults and validation, status subresource, the Deployment with the model as a read-only image volume and the pinned runtime, the restricted profile, no update on a rerun, `status.model` through a failed rollout, `RolloutFailed`, finalizer cleanup, `ReconcileFailed` without a runtime, and refusal to take over an application's Deployment. Also `aegisctl validate` on models and the readiness gauge |
| `make test-alerts` | `AegisModelDeploymentNotReady` fires after 15 minutes and stays quiet for a model that loads in 8 |
| `make manifests` | All manifests valid, the model CRD, PodMonitor and overlay included |

What the e2e checks, in order:

1. **Serve.**
   - A tenant developer declares `chat` in `team-payments`.
   - It is Ready 6 seconds later, with `status.model` and `status.url` set
     and the Pod running as UID 10001.
   - A chat completion from a Pod in the namespace generates text.
2. **Isolate.** A Pod in `team-orders` gets no connection (network timeout)
   to the model's `/health`.
3. **Failed rollout.**
   - The declaration is changed to a model image that does not exist. The
     new replica stays in `ImagePullBackOff`.
   - For 90 seconds, Ready is `False` (`Progressing`), `status.model` still
     names the previous model, one replica is ready, and completions keep
     succeeding.
   - Reverting the declaration returns to Ready with a single replica.
4. **Metrics.** Prometheus has `llamacpp:tokens_predicted_total` labelled
   `namespace="team-payments", model="chat"`, and `aegis_modeldeployment_ready`
   is 1.
5. **Delete.** Deleting the model, as the developer, removes its
   Deployment, Service, ServiceAccount and Pods.

## Found and fixed

- **Name collision in the first e2e run.** The model was named `assistant`,
  which is also the tenant's assistant ServiceAccount (ADR 0017). The
  controller refused to take the ServiceAccount over and reported
  `ReconcileFailed`, as designed. The test now uses `chat`, and the
  [runbook](runbooks/model-deployments.md) and [guide](models.md) name the
  collision.
- **The lab's Calico CNI token had expired** on the 16-day-old control-plane
  node, so new Pods there got no network (`connection is unauthorized`).
  Restarting `calico-node` fixed it. This was a lab issue, not a change.

## Limits

- **`RolloutFailed` on Kind.** The e2e does not wait out the 10-minute
  progress deadline; envtest covers the `RolloutFailed` reason and message.
- **CPU only**, one small model; no throughput or latency figures are
  claimed.
- **Unsigned images.** Lab model images are built locally and unsigned
  (ADR 0024's deviation). The runtime is admitted by its exact digest, not
  by a signature.
- **No GitOps or EKS evidence.** Argo CD does not sync `ModelDeployment`s
  yet, and nothing ran on EKS.
