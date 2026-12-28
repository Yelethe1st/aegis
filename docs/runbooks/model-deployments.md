# Model deployments

## AegisModelDeploymentNotReady

The model has not been Ready for its current spec for 15 minutes. Its labels
name the namespace and the `ModelDeployment`. Models are experimental
([ADR 0024](../adr/0024-model-deployments.md)).

1. Read the condition and what is serving:
   `kubectl -n team-payments get modeldeployment chat -o wide` and
   `kubectl -n team-payments describe modeldeployment chat`.
   `status.model` is the model the ready replicas serve. With
   `readyReplicas` above 0, the previous model is still serving while the
   new spec fails to roll out.
2. **`InvalidSpec`:** fix the declaration. Requests must be positive and
   no greater than limits, and `model.file` must be a relative path.
3. **`ReconcileFailed`:**
   - "No model runtime is configured": the controller has no
     `--model-runtime-image`. An administrator sets it (pinned by digest) and
     restarts the controller.
   - "refusing to adopt": an object with the model's name already exists
     (an application's, or the tenant's `assistant` or `developer`
     ServiceAccount). Rename the model; do not remove owner references.
4. **`Progressing` or `RolloutFailed`:** look at the new replica:
   `kubectl -n team-payments get pods -l platform.aegishq.dev/model=chat` and
   `kubectl -n team-payments describe pod <pod>`.

   | What you see | Cause | Fix |
   | --- | --- | --- |
   | `ImagePullBackOff`, `ErrImagePull` | The model image or the runtime cannot be pulled | Check the reference and its digest |
   | `FailedCreate` on the ReplicaSet | Admission refused the Pod, or the tenant's quota is full | Read the Event: an unapproved or unpinned image, or `exceeded quota` |
   | `CrashLoopBackOff` | llama.cpp could not load the file | Run `kubectl logs <pod>`. Usual causes: a wrong `model.file`, a file that is not GGUF, or `OOMKilled` because the model does not fit the memory limit |
   | Running but never Ready | The model is still loading | The startup probe allows 5 minutes. Raise the CPU limit or use a smaller model |

   `RolloutFailed` means the 10-minute progress deadline passed. Revert the
   change in Git; the previous replicas are still serving.
5. If the controller itself is failing, follow the
   [controller runbook](controller-alerts.md).
