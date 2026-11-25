# Application not Ready

If Argo CD manages the declaration, also inspect its sync state using the
[GitOps runbook](gitops-not-healthy.md). Fix desired state in Git so self-heal does
not undo the change.

1. Inspect the condition and observed generation:
   `kubectl -n team-payments get papp hello -o yaml`.
2. `InvalidSpec`: correct the image/port/replicas/resources in the declaration.
   Requests must be positive and no greater than limits; only CPU/memory are supported.
3. `ReconcileFailed`: inspect controller logs, API access and resource name conflicts.
   Aegis intentionally refuses to take over a manually created same-name resource.
   Resolve ownership as an administrator; do not erase owner references as a shortcut.
4. `Progressing` or `RolloutFailed`: inspect Deployment, Pods and events:
   `kubectl -n team-payments describe deployment hello` and
   `kubectl -n team-payments get events --sort-by=.lastTimestamp`.
   Check image pulls, quota, resource pressure, non-root/read-only compatibility,
   port and probe failures. Correct the source declaration or revert its Git change.
5. Inspect the controller:
   `kubectl -n aegis-system logs deployment/aegis-controller --tail=100`.
   Health endpoints are on port 8081; controller-runtime metrics bind to loopback
   port 8080 and can be reached with an administrator port-forward. Remote
   Prometheus scraping and authentication are not configured yet.
6. A stuck deletion can mean an API/RBAC failure or a child finalizer. Inspect owned
   objects and logs. Removing Aegis's finalizer manually can orphan resources; first
   verify cleanup and document any administrator intervention.

Local failure exercise: `scripts/smoke-test.sh`. It scales the sample, deletes its
Service, restarts the controller, deletes the application and restores the sample.
This demonstrates stateless resource recovery, not database or cluster recovery.
