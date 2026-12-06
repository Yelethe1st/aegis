# Canary delivery

By default an application rolls out as a Deployment rolling update: every Pod
moves to the new version as soon as the previous ones are ready. With the
`Canary` strategy, the new version first gets a share of the Pods, step by
step. With analysis, it moves on only if its requests keep succeeding;
otherwise it is aborted and the previous version keeps serving. Aegis renders
an [Argo Rollouts](https://argo-rollouts.readthedocs.io/) `Rollout` for this
([ADR 0013](adr/0013-progressive-delivery.md)). The cluster must run Argo
Rollouts; in the Kind lab that is `make delivery-up`.

## Declaring a canary

```yaml
apiVersion: platform.aegishq.dev/v1alpha1
kind: PlatformApplication
metadata:
  name: hello
  namespace: team-payments
spec:
  image: ghcr.io/yelethe1st/hello@sha256:...
  replicas: 4
  rollout:
    strategy: Canary
    canary:
      steps:
        - {weight: 25, pauseSeconds: 60}
        - {weight: 50, pauseSeconds: 60}
      analysis:
        minSuccessPercent: 95
```

- `steps`: 1 to 10 steps. Weights increase from step to step, each from 1 to
  99. Each weight is held for `pauseSeconds`, from 30 to 3600. After the last
  step, the new version is promoted to every Pod.
- For an application without `exposure`, a weight is a share of the Pods,
  rounded to whole replicas: with 4 replicas, 25 means one Pod. For an
  [exposed](exposure.md) application, it is a share of the Gateway's
  requests: Argo Rollouts sets the route's weights, whatever the replica
  count. In-cluster callers using the application's Service still get the
  Pod share.
- `analysis` is optional. Without it, the steps only pause.
- `aegisctl validate` checks all of this before you commit.

The canary runs only when the Pod template changes, for example a new image or
new resources. Creating an application, or changing only `replicas`, does not
start a canary.

## Analysis

With `analysis`, an analysis step runs after every pause. It measures the
canary Pods' requests over the last minute, through the platform Prometheus.
The next step starts only if at least `minSuccessPercent` of them were
answered without a 5xx status. Otherwise the rollout is aborted.

A canary that received no requests also fails: it cannot be promoted without
evidence. So analyse only applications that get traffic during a rollout.

The application must serve this counter on `/metrics`, at its port:

```text
# TYPE http_requests_total counter
http_requests_total{code="200"} 1027
http_requests_total{code="500"} 3
```

This counter is what Prometheus's Go `promhttp.InstrumentHandlerCounter`
produces. The sample in `examples/hello` writes it by hand. Aegis labels the
application's Pods so the platform Prometheus scrapes them. The tenant network
policy lets only Prometheus, from the `monitoring` namespace, reach the
application port.

## Following a rollout

```sh
aegisctl status --name hello --namespace team-payments --diagnose
kubectl -n team-payments get rollout hello
kubectl -n team-payments get analysisruns
```

During a canary the application is `Ready: False` with reason `Progressing`.
The message says which phase Argo Rollouts reports. The application is
`Ready: True` again once the new version runs on every Pod. `--diagnose`
includes the Rollout's Events, such as steps, analysis results and aborts.

Developers can read Rollouts and AnalysisRuns in their own namespace. They
cannot change them or create their own.

## When a canary fails

The application turns `Ready: False` with reason `RolloutFailed`, and a
Warning Event records it. The canary Pods are scaled away and the previous
version serves every request. After 15 minutes `AegisApplicationNotReady`
fires.

To recover, revert the release in Git, putting back the image that was
serving. Argo Rollouts returns straight to the stable Pods, with no new
canary. There is no manual retry or promotion. To try again, commit a fixed
release. See the [runbook](runbooks/canary-failed.md).

## Switching strategy

Adding or removing `rollout.strategy: Canary` replaces the workload. Aegis
starts the new one, a Rollout or a Deployment, next to the old one. It deletes
the old one once the new one is ready. For that moment the application needs
quota for both workloads.
