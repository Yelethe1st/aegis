# ADR 0014: Autoscaling and controller scale measurements

Status: accepted.

## Context

Applications ran a fixed replica count. ADR 0003's target API has an
`autoscaling` field, and [ADR 0004](0004-capability-inventory-and-priorities.md)
puts HPA and measurements at about 10, 50 and 100 application resources at
P1, with "no invented performance numbers". The roadmap's control-plane row
asks for scale benchmarks before any rate-limiter tuning.

## Decision

1. **API: `spec.autoscaling`**, with `minReplicas` (default 1),
   `maxReplicas` and `targetCPUUtilizationPercentage` (default 80, matching
   `autoscaling/v1`'s name and the HPA's own default). All three are 1 to 100,
   and min must not exceed max. The CRD schema and a CEL rule check these, and
   the shared `Validate()` repeats them.
2. **Aegis renders an `autoscaling/v2` HorizontalPodAutoscaler** that scales
   the application's Deployment or, for a canary, its Rollout. Argo Rollouts
   supports this through the Rollout's scale subresource. The HPA is a
   controlled child like the others: an owner reference, deletion through the
   finalizer, and removal when `autoscaling` is turned off. Aegis sets the
   target, bounds and CPU metric, and leaves `behavior` to the defaults.
3. **The HPA owns the replica count; Aegis never writes it while autoscaling
   is on.** Aegis seeds a new workload with `minReplicas` and afterwards keeps
   whatever count the workload has. That is the Kubernetes guidance (omit
   `replicas` from the manifest of an autoscaled workload), and it keeps to
   ADR 0003's rule that no two controllers write the same field. While
   `autoscaling` is set, `spec.replicas` is ignored rather than rejected: the
   CRD defaults it to 1, so an explicit value cannot be told apart from the
   default. Readiness compares available replicas with the workload's own
   count, which is the HPA's choice.
4. **Tenants read HPAs and cannot write them**, and cannot patch the scale
   subresource. Otherwise a tenant could scale past what its reviewed
   declaration says.
5. **Lab metrics from metrics-server v0.9.1**, the HPA's standard resource
   metrics source. `make scaling-up` installs it from the release's
   `components.yaml`, which is pinned by SHA-256 because the release ships no
   checksum file.
6. **Controller measurements, not tuning.** `make test-scaling` creates and
   deletes 10, 50 and 100 applications in one apply each, in a namespace of
   their own. It reads reconcile counts and errors, p99 reconcile latency,
   work-queue depth, API requests and memory from the controller's own
   metrics in Prometheus. At 100 applications it also idles for two minutes
   and requires that the controller makes almost no API writes. The
   applications run zero replicas, so this measures the control plane, not
   Pod scheduling. The defaults (one concurrent reconcile, controller-runtime's
   rate limiter) stay until a measurement shows a bottleneck
   ([validation](../validation-scaling.md)).

## Accepted deviation

- **`--kubelet-insecure-tls` on metrics-server, in the Kind lab only.** Kind's
  kubelets serve self-signed certificates that the cluster CA has not signed,
  and metrics-server documents this flag "for testing purposes only". The
  standard alternative, kubelet serving certificates through
  `serverTLSBootstrap` with CSR approval, would need a CSR approver in the
  lab. EKS kubelets serve CA-signed certificates, so the flag isn't needed
  there.

## Accepted limitations

- **Quota.** `maxReplicas` is not checked against the tenant's ResourceQuota.
  An HPA that wants more Pods than the quota allows is capped by quota
  denials, which show as `FailedCreate` Events.
- **CPU only.** There are no memory or custom metrics yet, and no KEDA.
- **Seeding on a strategy switch.** When an autoscaled application switches
  between a Deployment and a Rollout, the new workload starts at
  `minReplicas` and the HPA scales it from there. The old workload keeps
  serving until the new one is ready.
- **The lab's limits.** The benchmark's timings come from a two-node Kind
  cluster on a laptop, sharing Docker with whatever else runs there. They
  show trends and regressions, not EKS capacity.

## Consequences

- CI runs `make scaling-up` and `make test-scaling` after the delivery stage.
- The isolation suite checks HPA read access and denied writes in both
  tenants.
