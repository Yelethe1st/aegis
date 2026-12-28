# ADR 0024: Model deployments, starting with CPU serving of an immutable model

Status: accepted. Experimental: the API is `v1alpha1` and may change.

## Context

[ADR 0022](0022-ai-ml-platform-direction.md) brings ML workloads into Aegis.
It requires a separate contract per workload kind, so `PlatformApplication`
does not become a catch-all. It also requires mature ecosystem components for
execution and a follow-up decision before each capability.

The [direction](../ai-ml-platform.md) sets the contract for a model
deployment:
- an immutable model reference;
- a runtime profile;
- readiness that means the model is loaded, not only that a Pod runs;
- rollout and rollback;
- telemetry.

This ADR takes the smallest slice that exercises all of that end to end in
the Kind lab, on CPU. GPU capacity, queueing, training, artifact lineage and
agents stay separate decisions (ADR 0022's follow-ups 1 to 5).

What the lab provides, checked rather than assumed:
- Kubernetes 1.35.0 with containerd 2.2.0. Image volumes (`volumes[].image`,
  KEP-4639) are beta and on by default in 1.35, GA in 1.36, and need
  containerd 2.1 or later.
- Tenant namespaces enforce Pod Security `restricted`. A server-side dry run
  admits a Pod with an image volume there.

## Decision

1. **A new kind, `ModelDeployment`**, in `platform.aegishq.dev/v1alpha1`,
   reconciled by its own controller in the same manager. Its spec:

   | Field | Meaning |
   | --- | --- |
   | `model.image` | The model as an OCI image or artifact, by digest outside the lab |
   | `model.file` | The model file inside it |
   | `runtime` | A platform runtime profile. Only `LlamaCpp` for now |
   | `replicas` | 1 to 10 |
   | `resources` | CPU and memory, defaulted |

   The status has `observedGeneration`, `readyReplicas`, the `Ready`
   condition, the model being served (`status.model`) and the in-cluster
   URL. It is not a field on `PlatformApplication`: its readiness, artifact
   handling and future runtime profiles differ, and ADR 0022 forbids growing
   that resource.

2. **The model is mounted, not downloaded.** The controller mounts
   `model.image` read-only through a Kubernetes image volume and starts the
   runtime on the file in it:
   - no init container copying the model;
   - no network access to a model hub at runtime;
   - no model in Git or in a Secret.

   Changing the model means changing the reference, which rolls the
   Deployment.

3. **The runtime is an ecosystem server chosen by the platform.**
   - **Server:** `LlamaCpp` runs llama.cpp's `llama-server` (MIT), which
     serves GGUF models on CPU with an OpenAI-compatible API, `/health` (503
     while loading, 200 once loaded) and Prometheus metrics (`--metrics`).
   - **Image:** the platform pins it by digest with the controller flag
     `--model-runtime-image`. Without the flag, `ModelDeployment`s report
     that no runtime is configured, as databases do without CloudNativePG.
   - **Lab pin:** `server-b13151`, built on 10 December 2026, by digest.

   Aegis embeds no inference code.

4. **Readiness means the model is loaded.**
   - **Probes:** a startup probe and a readiness probe both call `/health`,
     so a Pod is Ready only once the model is in memory.
   - **Ready:** the `ModelDeployment` is Ready when the Deployment's current
     generation has all replicas available.
   - **Progress deadline:** if the Deployment exceeds it, for example
     because the model file is missing, Ready is `False` with reason
     `RolloutFailed`.

5. **Rollout and rollback through Git.**
   - The Deployment uses `maxUnavailable: 0`, so replicas on the previous
     model keep serving until replicas on the new one are Ready. A bad model
     never takes the service down.
   - Rollback is a Git revert of the reference.
   - Deletion goes through owner references and the cleanup finalizer, as
     for applications.

6. **Security.**
   - **Pod:** the restricted profile, UID and GID 10001, a read-only root
     filesystem, no ServiceAccount token, and a `ServiceAccount` per model.
   - **Admission:** the pod image policy now checks image volumes' references
     the same way as container images: digest-pinned from the project
     registry, or the `aegis.local/` lab host (ADR 0008). Before, any image
     volume reference was admitted.
   - **Network:** the Service is ClusterIP. The tenant's NetworkPolicy
     admits only its own namespace, plus the platform Prometheus on the
     port named `http`.
   - **RBAC:** tenant developers get the same verbs on `ModelDeployment`s as
     on `PlatformApplication`s; the tenant's `assistant` can read them. The
     isolation suite checks both across two tenants.

7. **Observability.**
   - A PodMonitor scrapes the runtime's `llamacpp:*` metrics, labelled with
     the model's name.
   - The controller exports `aegis_modeldeployment_ready`.
   - `AegisModelDeploymentNotReady` fires after 15 minutes, carries the
     tenant's namespace so it reaches that tenant
     ([ADR 0023](0023-alert-routing.md)), and has a runbook.

## Status of each capability

| Capability | State |
| --- | --- |
| `ModelDeployment` API, the `LlamaCpp` profile, `aegisctl validate` | Experimental (`v1alpha1`); unit and envtest tests |
| Controller: Deployment with the model as an image volume, Service, status, rollout reasons, cleanup | Implemented; envtest tests |
| Tenant RBAC, model quota, model and image-volume admission | Implemented; Kyverno CLI tests and the two-tenant isolation suite on Kind |
| CPU serving of a GGUF model end to end, serving kept through a failed rollout, rollback by revert, runtime metrics | Implemented; Kind evidence only (`make test-models`, [validation](../validation-models.md)) |
| The not-Ready alert | Implemented; promtool tests |
| Argo CD syncing `ModelDeployment`s from Git | Planned: the Argo CD resource inclusions, AppProjects and tenant sync Roles list only `PlatformApplication` |
| Model artifacts published and signed in the project registry; signature check at admission | Planned (publishing needs authorization) |
| Cost per model, autoscaling, canary, GPU profiles, a second runtime (KServe, vLLM) | Planned, each with its own decision |
| `aegisctl status` and MCP tools for models | Planned |
| Training, batch jobs, agents, models from external registries or hubs at runtime | Unsupported |

## Alternatives

- **A field on `PlatformApplication`.** Rejected: ADR 0022 forbids it, and
  model readiness, artifact mounting and runtime profiles differ from a
  service's.
- **KServe `InferenceService` directly.** KServe is the standard model-serving
  control plane, and its "modelcar" storage serves models from OCI images.
  It adds:
  - a controller, CRDs and admission webhooks;
  - Knative, unless installed in its "Standard" mode, which then lacks
    canary and scale-to-zero.

  A `ModelDeployment` can render to KServe later as another runtime profile,
  so it is deferred until canary, scale-to-zero or multiple runtimes are
  needed.
- **Copying the model into an `emptyDir` with an init container.** It works
  on older runtimes, but doubles the storage and the start time. Image
  volumes are native from Kubernetes 1.35 on.

## Deviations

- **Lab model and runtime images are not signed by this project.** The lab
  builds the model image locally (`aegis.local/models/...`, ADR 0008's lab
  host) from a Hugging Face file pinned by commit and SHA-256. It loads
  llama.cpp's upstream image by digest. Publishing and signing both in the
  project registry needs authorization to publish, which this slice does
  not have.
- **The runtime is admitted by digest alone.** The pod image policy admits
  llama.cpp's image at exactly the pinned digest, as it does CloudNativePG's
  unsigned sidecar (ADR 0021). llama.cpp does not publish Cosign signatures
  that a policy could check.

## Consequences

- External dependencies, all public, with no account or spend:
  - llama.cpp's server image from GHCR;
  - the SmolLM2-135M-Instruct GGUF file (Apache-2.0), downloaded once with
    its checksum verified.
- `make models-up` installs the runtime, the model image and the PodMonitor;
  `make test-models` runs the e2e.
- A model's image is pulled to every node that runs it and counts against
  the node's disk, not the tenant's quota.
