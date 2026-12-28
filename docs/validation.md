# Local validation — 15 November 2026

For the later Argo CD milestone, see [18 November GitOps validation](validation-gitops.md); for metrics and alerts, [2 December observability validation](validation-observability.md); for canary delivery, [4 December delivery validation](validation-delivery.md); for autoscaling and controller scale, [scaling validation](validation-scaling.md); for HTTPS exposure and request-weighted canaries, [gateway validation](validation-gateway.md); for secrets and workload identity, [secrets validation](validation-secrets.md); for AI assistant access, [assistant validation](validation-assistant.md); for cost attribution, [cost validation](validation-cost.md); for scanning running workloads, [scanning validation](validation-scanning.md); for tenants' own metrics, [tenant metrics validation](validation-tenant-metrics.md); for databases, backups and restore, [data validation](validation-data.md); for experimental model serving, [model validation](validation-models.md); for the Backstage catalog and template, [Backstage validation](validation-backstage.md).

Environment: macOS arm64, Go 1.26.0 (module minimum 1.25), Docker 28.5.1,
Kind 0.31.0, Kubernetes 1.35.0, Calico 3.32.0 (VXLAN), two local nodes. A separate temporary kubeconfig
was used. No cloud infrastructure was created.

Passed:

- `make test`: all Go tests with race detection, followed by `go vet ./...`.
- `make build`: controller and CLI binaries.
- `make generate`: generated CRD/deep-copy files, including name admission rule.
- `make manifests` and rendering the development GitOps overlay.
- Controller and sample image builds and loading into Kind.
- Installing the generated CRD, RBAC, controller and sample tenant.
- Developer impersonation: application creation allowed; Deployment creation denied.
- Sample application reached Ready.
- `scripts/smoke-test.sh` (since replaced by the Ginkgo suite, `make test-lifecycle`): scale to two replicas, repair a deleted Service,
  restart controller, finalized deletion and recreation. Final output:
  `PASS: scale, service recovery, controller restart, deletion and recreation`.
  This regression also passed after installing Calico and running the isolation suite.
- After recreation, an HTTP request through a temporary port-forward returned
  status 200 and `Hello from Aegis` (initial control-plane validation).
- Fresh bootstrap with default Kind CNI disabled and checksum-verified Calico
  installed; both sample tenant applications became Ready.
- `make test-isolation`: both tenants passed cross-node UDP/TCP DNS, same-tenant
  HTTP through Service DNS and Pod IP, blocked cross-tenant HTTP, successful narrow
  cross-tenant grants, and independent ingress/egress revocation checks.
- Developer impersonation in both namespaces: own application creation allowed;
  cross-tenant declaration creation and Pod/secret reads denied; own direct
  Deployment creation, policy/quota changes, RoleBinding creation and secret reads denied.
- Actual CPU-budget admission rejection for a 3-core Pod in each tenant; actual
  application-count admission rejection after filling all 10 slots. The other
  tenant's endpoint remained reachable during each test.
- Test cleanup verified: no Pods, applications or NetworkPolicies remained with
  the `aegis-test-run` label.

Isolation suite result:

```text
PASS: both tenants; cross-node DNS/HTTP; independent ingress/egress enforcement; RBAC; CPU and application-count quotas
```

The suite is reproducible with `make local-up && make test-isolation` and is wired
into the GitHub Actions integration job. Hosted CI has not been run in this session.

Issues found and fixed during validation:

- Kustomize requires referenced files outside a root to be included through bases.
- Preserving API-defaulted Pod fields prevents repeated reconciliation updates.
- Installed Kind 0.23 could create the cluster but could not load images into these
  nodes. `make tools` now installs Kind 0.31 locally, and bootstrap checks its version.
- New CRDs need quota discovery/accounting before object admission. Bootstrap now
  waits for the specific custom-resource count in quota status, not merely any
  quota status. This may take several minutes on a fresh cluster.

Not validated: AWS/EKS, hosted GitHub Actions, Argo CD sync, TLS, external secret
rotation, cloud identity, metrics collection/alerts, canary rollouts, noisy-neighbour
load benchmarks or data backup/restore. This test establishes local cooperative-
tenant policy enforcement, not hostile-tenant or cloud isolation. See
[tenant isolation](security/tenant-isolation.md) for the precise boundary.

The disposable test cluster is removed after validation. Images and local build
binaries remain available; `make local-up` recreates the demonstration.
