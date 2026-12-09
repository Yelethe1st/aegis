# Scanning running workloads

An image is checked before it runs: the release workflow's Trivy gate and
Kyverno's admission policies ([admission policy](security/admission-policy.md))
both look at it. [Trivy Operator](https://aquasecurity.github.io/trivy-operator/)
keeps looking while it runs. It rescans each tenant workload and writes
three kinds of report next to it:

| Report | What it holds |
| --- | --- |
| `VulnerabilityReport` | Each container image's known vulnerabilities, with installed and fixed versions |
| `ConfigAuditReport` | Misconfigurations in each workload and in the namespace's Roles, NetworkPolicies, quotas and limit ranges |
| `ExposedSecretReport` | Secrets found inside each container image: rule, severity and file. Never the value |

Decisions: [ADR 0019](adr/0019-workload-scanning.md).

## In the Kind lab

```sh
make local-up monitoring-up scanning-up
make test-scanning
```

Reports appear within a few minutes of a workload starting, and are
refreshed daily. The lab scans tenant namespaces only. The lab's
`aegis.local/` images exist only on the Kind nodes, so they get
configuration audits but no vulnerability scan. Images from a registry,
such as a tenant's signed GHCR release, get all three reports.

## For tenants

Developers can read their own namespace's reports, and no one else's:

```sh
kubectl -n team-payments get vulnerabilityreports,configauditreports,exposedsecretreports
kubectl -n team-payments get vulnerabilityreport <name> -o jsonpath='{.report.summary}'
```

Reports are labelled with the workload they describe
(`trivy-operator.resource.kind`, `trivy-operator.resource.name`). For an
application, that is its current ReplicaSet, named after the application.

## Alerts

The platform Prometheus scrapes the operator's finding counts. Three alerts
([runbook](runbooks/scanning-alerts.md)):

| Alert | When |
| --- | --- |
| `AegisExposedSecret` | A running image contains a secret. Fires at once, critical |
| `AegisCriticalVulnerability` | A running image has critical vulnerabilities, for 15 minutes |
| `AegisScannerDown` | The operator has not been scraped for 15 minutes |

Each finding alert carries the tenant's namespace and the workload.

## What is not covered

- Images that are not running: scan those in the release workflow.
- Runtime behaviour (a process doing something unexpected): that needs a
  runtime security tool and is on the [roadmap](roadmap.md).
- Platform add-ons in the lab. A production cluster should scan every
  namespace; see ADR 0019.
