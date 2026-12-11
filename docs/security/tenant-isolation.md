# Tenant isolation in the local platform

The Kind lab uses Calico 3.32.0 with VXLAN and two tenant namespaces:
`team-payments` and `team-orders`. Each has its own developer service account,
application quota, CPU/memory budget, LimitRange and NetworkPolicy. Tenant
provisioning and policy changes remain administrator operations.

## Reproduce

```sh
make tools
# Optional: isolate the lab's kubeconfig from your existing contexts.
export KUBECONFIG=/tmp/aegis-lab.kubeconfig
make local-up
make test-isolation
make local-down
```

The test is part of the Ginkgo e2e suite (`test/e2e`). It builds a small Go probe image rather than
using privileged networking tools or injecting a Kubernetes API token into Pods.
It only targets `kind-aegis`. It expects each tenant to contain only the `hello`
application and the supplied isolation policy; populated labs are refused.

An older Aegis cluster using kindnet must be recreated explicitly with
`make local-down` then `make local-up`. Bootstrap refuses to install Calico over
kindnet. It never silently deletes an existing cluster. The pinned upstream
manifest is downloaded over HTTPS and its SHA-256 is checked before server-side
apply. `deploy/calico/patch.yaml` configures VXLAN without BGP, matching the Kind
Pod CIDR. Calico, both nodes and CoreDNS must become ready before workloads deploy.

The install follows the upstream [Calico Kind guide](https://docs.tigera.io/calico/latest/getting-started/kubernetes/kind).
The locked source is the [3.32.0 manifest](https://raw.githubusercontent.com/projectcalico/calico/v3.32.0/manifests/calico.yaml);
upgrades must update the version and checksum together and rerun these tests.

## Enforced contract

| Boundary | Allowed | Denied |
| --- | --- | --- |
| Developer RBAC | CRUD own application declarations, read own workload state/logs, Pod metrics, HTTPRoutes, ExternalSecrets and SecretStores; mint tokens for the own tenant's read-only `assistant` ServiceAccount | Other tenants' declarations/Pods/secrets, direct Deployment creation, policy/quota changes, RoleBinding creation and secret reads; writing HTTPRoutes, Gateways or ReferenceGrants; reading the Gateway namespace's secrets; writing ExternalSecrets or SecretStores, creating PushSecrets or ServiceAccount tokens; reading the Vault namespace's secrets; minting tokens for any other ServiceAccount or another tenant's `assistant` |
| Workload network | Same-namespace traffic; DNS to CoreDNS on UDP/TCP 53; the `monitoring` namespace's Prometheus Pods to the application port, for canary analysis ([ADR 0013](../adr/0013-progressive-delivery.md)); the platform Gateway's proxy Pods in `envoy-gateway-system` to the application port ([ADR 0015](../adr/0015-exposure-and-tls.md)); egress to the tenant-scoped Prometheus API's Pod on TCP 8443 ([ADR 0020](../adr/0020-tenant-metrics.md)) | Cross-namespace application ingress and egress by default, including other Pods in `monitoring` and `envoy-gateway-system` |
| Platform cost data | The platform team reads OpenCost by port-forward; Prometheus scrapes it ([ADR 0018](../adr/0018-cost-attribution.md)) | Developers' service proxy, port-forward or Pod access in `opencost`; any tenant Pod, or Pod without network policy, connecting to OpenCost (checked in both tenants by `make test-cost`) |
| Scan reports | Developers read the vulnerability, configuration-audit and exposed-secret reports in their own namespace; reports name a secret's rule and file, never its value ([ADR 0019](../adr/0019-workload-scanning.md)) | Another tenant's reports; cluster-scoped reports; anything in `trivy-system`; any tenant Pod, or Pod without network policy, connecting to the operator or its Trivy server (checked in both tenants by `make test-scanning`) |
| Metrics | Developers and the `assistant` query their own namespace's series and cost through the tenant-scoped Prometheus API, with `get` on `namespaces/metrics` in their namespace; tenant Pods connect to that API's Pod only ([ADR 0020](../adr/0020-tenant-metrics.md)) | Another tenant's namespace, `monitoring`, several namespaces at once or a query naming another namespace; POST queries and label, rule, target, status and federation endpoints; tenant Pods connecting to Prometheus itself; Pods in non-tenant namespaces connecting to the API (checked in both tenants by `make test-tenant-metrics`) |
| Databases | Each application's database runs in its tenant's namespace; the tenant's Pods connect to it, and only the application's Pods mount its credentials. Developers and the `assistant` read the database's status and backups. Database Pods connect to the API server and the backup store, CloudNativePG's operator to them, and the platform Prometheus to their metrics port; their series carry the tenant's namespace, so each tenant reads only its own ([ADR 0021](../adr/0021-application-databases.md)) | Another tenant's Pods connecting to the database or its metrics port; developers reading its credentials or writing Clusters, Backups, ScheduledBackups or ObjectStores; a tenant's backup key listing or writing another tenant's bucket (checked by `make test-data` and `make test-isolation`) |
| Resource budget, per tenant | CPU requests ≤ 2 cores; memory requests ≤ 2Gi; CPU limits ≤ 4 cores; memory limits ≤ 4Gi; volume requests ≤ 10Gi in at most 6 PersistentVolumeClaims | Admission exceeding aggregate resource quotas |
| Object budget, per tenant | Up to 10 applications, 10 Services and 20 Pods | Further admissions above those limits |

NetworkPolicy permissions are additive. Platform administrators can grant explicit,
narrow cross-tenant paths; developers cannot change these policies. The suite
creates temporary grants solely to verify each boundary, then removes them.

## What the test demonstrates

1. DNS resolution over both UDP and TCP succeeds from each tenant.
2. Each tenant can reach its own healthy application through both Service DNS and
   direct Pod IP. Test clients run on the control-plane node and servers on the
   worker, exercising cross-node networking.
3. Cross-tenant HTTP connections time out in both directions, for both addresses.
   DNS failures, connection refusal, unexpected HTTP responses and exec failures
   do not count as a successful denial.
4. Narrow grants at both ends allow the identical cross-tenant requests. Revoking
   ingress alone blocks them; restoring it permits them; revoking egress alone
   blocks them. Bounded retries account for asynchronous policy propagation.
5. Developer impersonation verifies allowed and forbidden operations. Actual
   application creation succeeds in the developer's namespace and is forbidden
   in the other tenant.
6. A Pod requesting 3 CPU cores is rejected specifically by quota admission.
   Nine zero-replica applications fill the remaining application slots; another
   application is rejected. The other tenant's HTTP endpoint still works.
7. Uniquely named fixtures and temporary grants are removed on success or failure.
   Cleanup errors fail the test. A forcibly killed process may require manual
   fixture cleanup or recreating the disposable lab.

This proves bounded access and quota behavior in a local cooperative-tenant model.
It does not establish isolation against a compromised node/controller, kernel
exploits, host-network traffic, DNS exfiltration or resource contention under load.
CPU admission tests are not a noisy-neighbour performance benchmark. The controller
and cluster administrators remain trusted across namespaces. Developers can run
arbitrary container images within the restricted workload contract; image admission
and supply-chain policy remain separate milestones. Cloud/EKS enforcement must be
verified independently using its chosen CNI and identity setup.

## Troubleshooting

- Calico not ready: inspect `kubectl --context kind-aegis -n kube-system get pods`
  and Calico node logs. Do not proceed with a policy test on an unhealthy CNI.
- DNS or same-tenant control failure: investigate CoreDNS labels, CNI routing,
  workload readiness and the namespace's DNS egress rule before evaluating denial.
- Cross-tenant traffic unexpectedly allowed: inspect all NetworkPolicies in both
  namespaces for additional grants. Check that Calico, not kindnet, owns networking.
- Quota status missing: new CRDs require quota discovery/accounting; bootstrap
  waits for the custom-resource counter. Do not remove quota enforcement to bypass it.
- Test interrupted: inspect fixtures with label `aegis-test-run` in both namespaces,
  especially NetworkPolicies. `make local-down` removes the disposable cluster.
