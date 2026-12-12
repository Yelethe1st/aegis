# Cost attribution validation — 8 December 2026

## Environment

- macOS arm64, Docker 28.5.1, Kind 0.31.0, Kubernetes 1.35.0, Calico, two
  nodes of 11 vCPU and about 12GiB each (both share one Docker VM).
- The cost shard's lab: `make local-up monitoring-up cost-up`.
- OpenCost 1.121.4 from chart 2.5.34, at the lab prices: $0.031611 per
  vCPU-hour and $0.004237 per GiB-hour.
- Docker shared the host with an unrelated project's containers.
- No cloud resources were used.

Decisions: [ADR 0018](adr/0018-cost-attribution.md).

## Passed

| Check | Result |
| --- | --- |
| `make test-cost` | 4 of 4 specs |
| `make test-alerts` | Controller alerts and the 5 cost recording rules: checked and unit-tested |
| `make test` | Cost estimate and price flags of `aegisctl mcp` |

The e2e checks:

| Check | Result |
| --- | --- |
| OpenCost's Pod | Restricted namespace; non-root, read-only root filesystem; one container exposing only port 9003 (no UI, no MCP server) |
| `hello` in each tenant, recorded | 0.1 vCPU and 64Mi at the lab prices: $0.0034259 an hour, $2.50 a month, within 1% |
| Allocation API, by tenant and application | `team-payments/hello` and `team-orders/hello` apart, each with its 0.1 vCPU and 64Mi requests and a cost above zero |
| Developers of both tenants | Denied the service proxy, port-forward and Pods in `opencost` |
| Network | No connection to OpenCost from a Pod in either tenant, or from a namespace without network policy |

The promtool test covers:
- each Pod's cost;
- each tenant's cost, including a Pod that belongs to no application;
- the same application name in two tenants, kept apart;
- idle cost.

## Lab measurements

| Measure | Value |
| --- | --- |
| OpenCost's memory (working set) and CPU | 54MiB, about 5 millicores (request 10m, 55Mi) |
| Prometheus series, whole lab | 1,641: 734 cAdvisor, 537 OpenCost, 335 controller, 35 recorded |
| Nodes, per month at lab prices | $581 |
| Allocated to Pods / idle, per month | $59 / $522 |
| Largest namespaces, per month | kube-system $35, kyverno $10, monitoring $6, each tenant $2.50 |

The nodes look expensive and mostly idle because each Kind node reports the
whole Docker VM's 11 vCPUs.

## Issues found and fixed

- **An application's cost left out its database** (found 12 December
  2026). Database Pods carry `platform.aegishq.dev/database`, not the application label
  the per-application rule matched (ADR 0021), so only the tenant's total
  included them. The rule now counts both; promtool covers a database Pod.
  Checked in the lab with `make cost-up` and a `notes` application with a
  database: its cost was its Pod's $0.00076 per hour plus its database's
  $0.00492, $0.00568 in all, where before it would have been the $0.00076
  alone; the tenant's total equals the sum of its applications.
- **The kubelet ServiceMonitor was never selected.** kube-prometheus-stack
  labels it `part-of: kube-prometheus-stack` and ignores an added
  `part-of` label. The lab Prometheus's selector now admits that value.
- **Kind imported OpenCost's image unnamed.** The chart pins images as
  `repo:tag@sha256:…`, and `docker save` drops that name, so the kubelet
  could not find the image. `scripts/kind-preload.sh` now pulls digest
  references on each node. On the already-broken lab, containerd's cache
  kept the unnamed record until containerd was restarted. A new cluster
  does not have that record.
- **An e2e cleanup deadlocked.** Ginkgo runs cleanups in reverse order, so
  waiting for the port-forward ran before stopping it. One cleanup now does
  both, in order.
- **CI's core shard raced the Vault Pod** (not part of this stage). `make
  secrets-up` waited for `pod/vault-0` before its StatefulSet had created
  it, and `kubectl wait` fails at once on a missing Pod. The shorter shard
  reached that point sooner than the serial run had. The script now waits
  for the Pod to exist first.
- **Host load broke the long-running lab** (API server TLS timeouts after
  22 hours with every add-on installed). The lab was recreated with only
  the cost shard's add-ons.

## Not validated

- AWS prices on EKS, spot prices and billed costs (CUR).
- Cost over days: the lab Prometheus keeps one day, and this lab ran for
  less than an hour.
- A tenant-facing cost view, which was not built in this stage (ADR 0018); ADR 0020 later added tenants' API access to their cost series.
