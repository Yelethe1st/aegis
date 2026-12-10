# Workload scanning validation — 9 December 2026

## Environment

- macOS arm64, Docker 28.5.1, Kind 0.31.0, Kubernetes 1.35.0, Calico, two
  nodes sharing one Docker VM of 11 vCPUs and about 12GiB.
- The scanning shard's lab: `make local-up monitoring-up scanning-up`.
- Trivy Operator 0.36.1 from chart 0.38.1, Trivy 0.76.1 as the built-in
  server and the scan jobs' client.
- Docker shared the host with an unrelated project's containers.
- No cloud resources were used.

Decisions: [ADR 0019](adr/0019-workload-scanning.md).

## Passed

| Check | Result |
| --- | --- |
| `make test-scanning` | 4 of 4 specs, 85 seconds on a lab with the operator already running |
| `make test-alerts` | The 3 scanning alerts: checked and unit-tested, with the rescan gap |
| `make manifests` | 127 resources valid, the scanning namespace, policy and rule included |
| `go test ./config/tenants` | Both tenants' policies still agree |

The e2e checks:

| Check | Result |
| --- | --- |
| The operator's Pod | Restricted namespace; non-root, read-only root filesystem |
| Each tenant's signed release, running | A vulnerability report for its GHCR repository |
| What Aegis rendered for it | A configuration audit with no high or critical findings |
| The planted key (`secret-fixture`) | An exposed-secret report: rule `private-key`, HIGH, `etc/aegis/deploy-key.pem` |
| The key's value | In neither the report nor any Prometheus series for the namespace |
| `AegisExposedSecret` | Active for the fixture's namespace |
| Developers of both tenants | Read their own namespace's three report kinds; denied the other tenant's, the probe namespace's, cluster-scoped reports and `trivy-system` |
| Network | No connection to the operator's metrics or the Trivy server from a Pod in either tenant, or from a namespace without network policy |

The promtool tests cover:
- an exposed secret firing at once, for one workload and not another
  tenant's clean one;
- the alert staying active while a report is replaced;
- critical vulnerabilities firing after 15 minutes, summed over containers,
  and high ones never;
- the scanner-down alert, including when its target is gone.

## Lab measurements

| Measure | Value |
| --- | --- |
| Operator memory (working set, peak) and CPU | 167MiB, about 16 millicores while scanning |
| Trivy server memory and CPU | 59MiB, about 13 millicores |
| Scan job memory (client mode) | 4MiB to 71MiB |
| Trivy database download, once, by the server | About 40 seconds |
| Series the operator exports | 2,218 before keeping only `trivy_*`, 78 after |
| The tenants' signed hello release, scanned with today's database | Go standard library only: 1 medium, 6 unknown |
| Configuration findings on the sample `hello` | `KSV-0125` medium (the `aegis.local/` lab registry is not trusted) and, before `runAsGroup` was set, `KSV-0021` low (group ID 10000 or below) |

## Issues found and fixed

- **Scan jobs were OOM-killed unpacking Trivy's database.** In Standalone
  mode each job downloads the database (147MiB compressed) and unpacks it,
  which exceeded the chart's 500MB job limit. The job was killed with its
  download log showing 100%; with the lab under load it looked like a
  stalled download. The lab now runs the chart's built-in Trivy server,
  which downloads the database once.
- **The operator's own controller metrics dominated its series.** 97% of
  what it exported was controller-runtime and work-queue series. The
  ServiceMonitor now keeps only `trivy_*`.
- **The long-running lab broke under host load** (load average 141, API
  server, scheduler and controller-manager restarts, Kyverno crash loops)
  while another project's Gradle containers ran. The lab was recreated
  with only the scanning shard's add-ons.

- **Two timing races in other stages showed up in CI** (not part of this
  stage). The secrets spec read the mounted file before the kubelet had
  written it, and found it empty; it now polls. The gateway spec counted
  requests as soon as the promoted weights were set, before Envoy had them,
  and saw 17 requests reach v1; it now waits 15 seconds, as it already did
  at the 10% step.

## Fixed after this stage

- `KSV-0021`: Aegis set `runAsUser: 10001` but no `runAsGroup`, so the
  group was the image's. Rendered Pods now also set `runAsGroup: 10001`;
  the envtest suite checks it, and the scanning e2e fails if a tenant
  application's configuration audit reports `KSV-0021` again.

## Not validated

- Scanning every namespace, and the Trivy server with a volume, on EKS.
- A vulnerability published after a workload started being picked up by
  the daily rescan: the lab ran for under an hour.
- The critical-vulnerability alert against a real finding: no running
  image had one. It is covered by the promtool tests.
