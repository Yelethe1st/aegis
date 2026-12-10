# Tenant metrics validation — 10 December 2026

## Environment

- macOS arm64, Docker 28.5.1, Kind 0.31.0, Kubernetes 1.35.0, Calico, two
  nodes sharing one Docker VM of 11 vCPUs and about 12GiB.
- The lab: `make local-up monitoring-up cost-up scaling-up tenant-metrics-up`,
  on a cluster that also ran the scanning stage.
- kube-rbac-proxy 0.23.1, prom-label-proxy 0.16.2, cert-manager 1.21.3.
- No cloud resources were used.

Decisions: [ADR 0020](adr/0020-tenant-metrics.md).

## Passed

| Check | Result |
| --- | --- |
| `make test-tenant-metrics` | 5 of 5 specs, 56 seconds |
| `make test-isolation` | 9 of 9 specs: the tenants' new egress rule and Role grant did not open anything else |
| `make test-policies` | 32 of 32 |
| `make manifests` | 135 resources valid, the proxy, its policy and the lab CA included |
| `go test ./internal/cli` | `aegisctl mcp` sends the token over HTTPS only, verifies the server's name, never sends a POST |

The e2e checks, for both tenants:

| Check | Result |
| --- | --- |
| The proxy's Pod | Restricted namespace, non-root, read-only root filesystems; only kube-rbac-proxy mounts a token |
| Developer and assistant, own namespace | Series from that namespace only |
| Another tenant's namespace, `monitoring`, an empty namespace, own plus another | 403 |
| A query naming the other tenant's namespace | 400, not rewritten |
| No `namespace` parameter | 400 |
| `/api/v1/series` | Own namespace only |
| POST | 403 |
| Labels, label values, `/federate`, status, targets, rules | 404 |
| No token; the proxy's own service account token | 401; 403 |
| Cost per application | Own namespace only; cluster-wide idle cost not shown |
| `aegisctl mcp` right-sizing with the assistant's token | "Prometheus: 95th percentile over 10m", normal confidence |
| Network | Tenant Pods connect to the proxy and not to Prometheus; a Pod in a namespace that is not a tenant's cannot connect to the proxy |

**Mutation check:** pointing kube-rbac-proxy straight at Prometheus,
bypassing prom-label-proxy, failed the own-namespace check. The test catches
a lost label enforcement, not only a lost authorization.

## Lab measurements

| Measure | Value |
| --- | --- |
| kube-rbac-proxy | 10MiB, about 6 millicores during the e2e |
| prom-label-proxy | 2MiB, under 1 millicore |

## Issues found and fixed

- None in the stage itself. cert-manager and the lab CA moved from the
  Gateway stage to `scripts/cert-manager-up.sh` and `config/lab-ca`, so
  `make gateway-up` now calls the shared script; the delivery CI shard
  covers it.

## Not validated

- The API exposed outside the cluster, through the platform Gateway on EKS.
- Tokens bound to a dedicated audience (ADR 0020, Deviations).
- A tenant dashboard.
