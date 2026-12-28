# Model deployments

**Experimental** (`v1alpha1`, [ADR 0024](adr/0024-model-deployments.md)).
A `ModelDeployment` serves one model over HTTP inside the tenant's namespace,
on CPU, with the runtime the platform pins. This is the first slice of the
[AI/ML direction](ai-ml-platform.md): serving only. There is no training,
no GPU and no agent runtime yet.

## What you write

```yaml
apiVersion: platform.aegishq.dev/v1alpha1
kind: ModelDeployment
metadata:
  name: chat
  namespace: team-payments
spec:
  model:
    image: ghcr.io/yelethe1st/models/smollm2@sha256:...   # the model, as an OCI image
    file: model.gguf                                      # the GGUF file inside it
  # runtime: LlamaCpp        # the default and, for now, the only profile
  # replicas: 1              # 1 to 10
  # resources:               # CPU and memory; defaults 250m/256Mi requests, 1/1Gi limits
```

Check it before review, as for applications:
`aegisctl validate -f chat.yaml`. It applies the same `Validate()` as the
controller, then checks the CRD's JSON schema.

## What Aegis does with it

- **Deployment:** runs llama.cpp's `llama-server` at the digest the platform
  pins (`--model-runtime-image`). The model image is mounted read-only at
  `/models` as an image volume, so nothing is downloaded at runtime.
- **Pods:**
  - The Pod Security restricted profile: UID and GID 10001, a read-only root
    filesystem, no ServiceAccount token.
  - `--threads` is set from the CPU limit.
  - The context size is fixed at 2048 tokens.
- **Service:** ClusterIP, port 8080, named `http`. Only Pods in the same
  namespace can reach it.
- **Readiness:** `/health` answers 503 while the model loads. A replica is
  Ready, and the `ModelDeployment` reports `Ready=True`, only once the model
  is in memory.
- **Status:**

  | Field | Meaning |
  | --- | --- |
  | `status.url` | The in-cluster address, `http://<name>.<namespace>.svc:8080` |
  | `status.model` | The model image the ready replicas serve |
  | `status.readyReplicas` | How many replicas serve |

- **Rollout:** the Deployment uses `maxUnavailable: 0`, so the previous
  model keeps serving until a replica has loaded the new one. While a
  rollout is in progress or has failed, `status.model` still names the
  previous model. Roll back by reverting the change in Git.
- **Deletion:** the Deployment, Service and ServiceAccount are removed with
  the `ModelDeployment`.

Call it with the OpenAI-compatible API from a Pod in the namespace:

```sh
curl -s http://chat.team-payments.svc:8080/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"messages":[{"role":"user","content":"Name one colour."}],"max_tokens":16}'
```

## Rules

| Rule | Where |
| --- | --- |
| Tenant developers may create, change and delete `ModelDeployment`s in their own namespace only; the tenant's `assistant` can read them | `config/tenants` |
| Five per tenant; the model Pods also count against the tenant's CPU and memory quota | `config/tenants` (`count/modeldeployments...`) |
| `spec.model.image` must be digest-pinned from `ghcr.io/yelethe1st/`, or `aegis.local/` in the Kind lab | `config/policies/application-images.yaml` |
| Every Pod's image volumes follow the container image rules | `config/policies/pod-images.yaml` |
| The name must not collide with another object in the namespace, such as an application or the tenant's `developer` and `assistant` ServiceAccounts; Aegis refuses to take one over and reports `ReconcileFailed` | the controller |

## Metrics and alerts

| What | Where |
| --- | --- |
| `llamacpp:*` series (tokens, request timings, slots), labelled with `namespace` and `model` | `config/models` PodMonitor |
| `aegis_modeldeployment_ready` | The controller |
| `AegisModelDeploymentNotReady`, after 15 minutes, routed to the tenant ([ADR 0023](adr/0023-alert-routing.md)) | `config/prometheus` |

Runbook: [model deployments](runbooks/model-deployments.md).

## In the Kind lab

```sh
make local-up monitoring-up models-up
make test-models
```

`make models-up` does three things:
- loads the pinned llama.cpp image;
- downloads SmolLM2-135M-Instruct (Apache-2.0, 105 MB) once, pinned by
  Hugging Face commit and SHA-256, and builds it into
  `aegis.local/models/smollm2-135m-instruct:dev`, with the file at
  `model.gguf`;
- applies the PodMonitor.

It needs no account or credential. Evidence: [validation](validation-models.md).

## Not yet

These are planned, each with its own decision:
- models published and signed in the project registry, with signature
  checks at admission;
- `aegisctl status` and MCP tools for models;
- Argo CD syncing `ModelDeployment`s from Git;
- GPU profiles, autoscaling, canary, cost per model, other runtimes.

Training, batch jobs, agents and models pulled from hubs at runtime are
unsupported.
