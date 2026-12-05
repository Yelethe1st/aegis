# Autoscaling

By default an application runs `spec.replicas` Pods. With `spec.autoscaling`,
a HorizontalPodAutoscaler picks the count instead. It adds Pods when the
application's average CPU use is above the target, and removes them when it
is below. See [ADR 0014](adr/0014-autoscaling-and-scale.md). The cluster must
serve resource metrics: in the Kind lab, run `make scaling-up` to install
metrics-server.

```yaml
apiVersion: platform.aegishq.dev/v1alpha1
kind: PlatformApplication
metadata:
  name: orders
  namespace: team-orders
spec:
  image: ghcr.io/yelethe1st/orders@sha256:...
  resources:
    requests: {cpu: 100m, memory: 64Mi}
  autoscaling:
    minReplicas: 2
    maxReplicas: 6
    targetCPUUtilizationPercentage: 60
```

- `minReplicas` defaults to 1 and `targetCPUUtilizationPercentage` to 80.
  All three fields are 1 to 100, and the minimum must not exceed the maximum.
- Utilisation is measured against the CPU request. Set
  `resources.requests.cpu` to what one Pod needs at normal load. Otherwise it
  defaults to 100m.
- While `autoscaling` is set, `spec.replicas` is ignored. To return to a
  fixed count, remove `autoscaling`: Aegis deletes the autoscaler and sets
  `spec.replicas`.
- The tenant quota still applies. If it is full, extra Pods are refused, and
  `aegisctl status --diagnose` shows the ReplicaSet's `FailedCreate` Events.
  It also shows the autoscaler's own Events, such as rescales and missing
  metrics.
- With `rollout.strategy: Canary`, the autoscaler scales the Rollout, and
  each canary step's weight applies to the current count.

Read the autoscaler's state:

```sh
kubectl -n team-orders get hpa orders
```

The default scale-down stabilisation window is 5 minutes. After load drops,
the autoscaler waits that long before removing Pods.
