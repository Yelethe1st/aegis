# Application not Ready

The `AegisApplicationNotReady` alert fires when an application has not been
Ready for its current spec for 15 minutes; its labels name the namespace and
application.

If Argo CD manages the declaration, also inspect its sync state using the
[GitOps runbook](gitops-not-healthy.md). Fix desired state in Git so self-heal does
not undo the change.

1. Inspect the condition, observed generation, Pods and recent Events in one
   read-only call:
   `aegisctl status --name hello --namespace team-payments --diagnose`.
   Pod lines show the first waiting or terminated container reason
   (`ImagePullBackOff`, `CrashLoopBackOff`, `LastOOMKilled`, ...). The controller
   records an Event when it creates or updates a resource and when Ready changes,
   so a Warning `ReconcileFailed`, `InvalidSpec` or `RolloutFailed` Event marks when
   the problem started. The raw object: `kubectl -n team-payments get papp hello -o yaml`.
2. `InvalidSpec`: correct the image/port/replicas/resources in the declaration.
   Requests must be positive and no greater than limits; only CPU/memory are supported.
3. `ReconcileFailed`: inspect controller logs, API access and resource name conflicts.
   Aegis intentionally refuses to take over a manually created same-name resource.
   Resolve ownership as an administrator; do not erase owner references as a shortcut.
4. `Progressing` or `RolloutFailed`: inspect Deployment, Pods and events:
   `kubectl -n team-payments describe deployment hello` and
   `kubectl -n team-payments get events --sort-by=.lastTimestamp`.
   A `FailedCreate` Event on the ReplicaSet usually means the tenant quota or
   LimitRange rejected the Pods; `--diagnose` shows it even when no Pods exist.
   Check image pulls, quota, resource pressure, non-root/read-only compatibility,
   port and probe failures. Correct the source declaration or revert its Git change.
   For an application with `rollout.strategy: Canary`, `RolloutFailed` means the
   canary was aborted: follow the [canary runbook](canary-failed.md).
5. Inspect the controller:
   `kubectl -n aegis-system logs deployment/aegis-controller --tail=100`.
   A `forbidden` error means the controller's generated ClusterRole lacks a
   permission: add a `+kubebuilder:rbac` marker and run `make generate`.
   Health endpoints are on port 8081. Metrics are served over authenticated HTTPS
   on port 8443 and scraped by Prometheus where `config/prometheus` is installed
   ([observability](../observability.md)).
6. A stuck deletion can mean an API/RBAC failure or a child finalizer. Inspect owned
   objects and logs. Removing Aegis's finalizer manually can orphan resources; first
   verify cleanup and document any administrator intervention.

Local failure exercise: `make test-lifecycle`. It scales the sample, deletes its
Service, restarts the controller, deletes the application and restores the sample.
This demonstrates stateless resource recovery, not database or cluster recovery.
