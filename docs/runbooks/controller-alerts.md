# Controller alerts

Runbooks for the alerts in [`config/prometheus/rules.yaml`](../../config/prometheus/rules.yaml).
For `AegisApplicationNotReady`, see [Application not Ready](application-not-ready.md).

While the controller is down or failing, existing applications keep running:
Deployments and Services stay as they are. What stops is change: new or
edited PlatformApplications aren't applied, and deleted resources aren't
recreated.

## AegisControllerDown

No controller replica has been scraped successfully for 5 minutes.

1. Check the Deployment and its Pods:
   `kubectl -n aegis-system get deployment,pods -l app=aegis-controller` and
   `kubectl -n aegis-system describe deployment aegis-controller`.
   - Zero replicas or no Pods: someone scaled it down, or the ReplicaSet can't
     create Pods (look for `FailedCreate` in
     `kubectl -n aegis-system get events --sort-by=.lastTimestamp`).
   - `ImagePullBackOff`: the image or digest in the overlay is wrong or
     unreachable.
   - `CrashLoopBackOff`: read
     `kubectl -n aegis-system logs deployment/aegis-controller --previous`.
2. If the Pods are Running but the alert still fires, the scrape is failing.
   Look at the target's `lastError` in Prometheus (Status → Targets, job
   `aegis-controller-metrics`):
   - `401` or `403`: Prometheus's ServiceAccount lacks `get` on `/metrics`
     (bind `aegis-metrics-reader`), or the controller lacks the
     `aegis-metrics-auth` ClusterRole binding.
   - Connection refused: the controller isn't running with
     `--metrics-bind-address=:8443`.
3. Once the controller is back, check applications converge:
   `kubectl get papp -A`.

## AegisReconcileErrorsHigh

More than 5% of reconciles failed over 10 minutes, for 15 minutes.

1. Find the errors:
   `kubectl -n aegis-system logs deployment/aegis-controller --tail=200 | grep -i error`.
2. `forbidden`: the generated ClusterRole is missing a permission. Add a
   `+kubebuilder:rbac` marker and run `make generate`.
3. Conflicts on one application: another writer is changing its Deployment or
   Service. Aegis refuses to adopt resources it doesn't own; see
   [Application not Ready](application-not-ready.md), step 3.
4. API server errors or timeouts across all applications: check the control
   plane's health before the controller.

## AegisReconcileSlow

The 99th percentile reconcile took more than 5 seconds over 10 minutes, for
15 minutes. Reconciles are a few API calls, so this usually means the API
server is slow or the controller is CPU-throttled.

1. Check throttling and restarts: `kubectl -n aegis-system top pods` (needs
   metrics-server) and
   `kubectl -n aegis-system get pods -l app=aegis-controller`.
2. Check API server latency in the cluster's own monitoring.
3. If the controller is at its CPU limit, raise it in the overlay.

## AegisWorkQueueBacklog

More than 20 applications have been waiting to be reconciled for 15 minutes.

1. Check whether reconciles are failing too (`AegisReconcileErrorsHigh`):
   failing items are retried with backoff and pile up.
2. Check whether the leader is alive: only the leader drains the queue.
   `kubectl -n aegis-system get lease aegis.platform.aegishq.dev -o yaml`
   names the holder.
3. A large, sudden batch of changes (for example an Argo CD sync of many
   applications) drains on its own; if it doesn't, see `AegisReconcileSlow`.
