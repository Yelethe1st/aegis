# ADR 0019: Scanning running workloads with Trivy Operator

Status: accepted.

## Context

Aegis checks an image before it runs:
- `make security-check` and the release workflows gate images on Trivy;
- Kyverno admits only digest-pinned images from approved registries, signed
  by the tenant's own release workflow (ADR 0008, ADR 0009).

After admission, nothing looks at the image again. A vulnerability
published next week, or a credential that slipped into an image another way,
stays unseen while the workload runs. Tenants also have no view of findings
in their own workloads.

Trivy Operator is the Kubernetes-native answer from the same scanner the
gates use. It watches workloads and writes reports as custom resources next
to each one:
- `VulnerabilityReport`, per container image;
- `ConfigAuditReport`, per workload and per namespaced object;
- `ExposedSecretReport`, per container image.

It also exports finding counts as Prometheus metrics.

## Decision

1. **Trivy Operator from its Helm chart, pinned and checksummed.** The lab
   installs chart 0.38.1 (Trivy Operator 0.36.1, Trivy 0.76.1) with
   `make scanning-up`. The chart's digest is checked against the chart
   repository's index (`deploy/trivy-operator/release.env`). The chart pins
   its images by tag only, so the values pin the operator and the Trivy
   scanner image by digest.
2. **Reports live next to the workload, and tenants read only their own.**
   Each tenant's `developer` Role can get, list and watch
   `vulnerabilityreports`, `configauditreports` and `exposedsecretreports`
   in its own namespace. It gets nothing cluster-scoped and nothing in
   `trivy-system`.
3. **Secret values are never shown.** Trivy masks a secret's matched text
   in its reports, so an `ExposedSecretReport` names the rule, severity and
   file only. The operator's per-finding info metrics for exposed secrets
   stay off; only counts are exported. The e2e suite plants a known fake key
   and checks that its value appears in neither the report nor any
   Prometheus series.
4. **Scan jobs run in `trivy-system`, under the restricted profile.** Image
   mode pulls each image from its registry, so the jobs need no host access
   and no root. Running them in `trivy-system`, not in the tenant's
   namespace, keeps them out of the tenant's quota and network policy. The
   namespace enforces the "restricted" profile, and the values set the
   operator's, the server's and the jobs' security contexts to meet it.
5. **One Trivy server holds the vulnerability database** (the chart's
   built-in server, ClientServer mode). The scan jobs send it what they
   find in an image and it matches against the database, so the database
   is downloaded once, not by every job. In Standalone mode each job
   downloads and unpacks the database (about 150MiB compressed) itself;
   in the lab that was OOM-killed at the chart's 500MB job limit. The
   server has no token: an ingress NetworkPolicy admits only Pods in
   `trivy-system` to it, and only the platform Prometheus to the
   operator's metrics port.
6. **Alerts** (`config/scanning`), unit-tested with promtool:

   | Alert | When | Severity |
   | --- | --- | --- |
   | `AegisExposedSecret` | Any exposed secret in a running workload's image, at once | critical |
   | `AegisCriticalVulnerability` | Critical vulnerabilities in a running workload's image, for 15 minutes | warning |
   | `AegisScannerDown` | The operator not scraped for 15 minutes, so findings cannot alert | warning |

   Each finding alert names the tenant's namespace and the workload. The
   ServiceMonitor keeps only the `trivy_*` series: the operator's own
   controller-runtime metrics were 97% of what it exported. Both
   keep firing for 30 minutes after their series disappears, so a daily
   rescan does not resolve and refire them.
7. **Cluster-wide assessments are off.** Node infrastructure assessment and
   cluster compliance need the node collector's host mounts, which the
   restricted profile forbids. Cluster RBAC assessment is off with them.
   Configuration audit still covers each namespace's Roles, NetworkPolicies,
   quotas and limit ranges.

## Deviations

- **The lab scans tenant workloads only.** `excludeNamespaces` lists the
  platform's add-on namespaces (Calico, Kyverno, monitoring, Argo CD and so
  on) and `aegis-system`. Scanning each add-on image in every lab and CI
  cluster would cost more CPU and network than the lab has. The add-ons
  are third-party images scanned by their projects. The Aegis controller
  image is gated by `make security-check` before every release. A
  production cluster should scan every namespace.
- **`aegis.local/` lab images are not vulnerability-scanned.** They exist
  only on the Kind nodes (ADR 0008), and image mode pulls from a registry.
  `excludeImages` skips them; their configuration is still audited. The
  e2e suite scans the tenants' signed GHCR releases instead.
- **The Trivy server keeps its database in an `emptyDir`.** A restarted
  server downloads it again (about 40 seconds in the lab). Production
  should give it a volume, as the chart does by default.
- **The fixture image is published unsigned and ungated.** Its purpose is
  to contain a fake secret, so the Trivy gate would refuse it.
  `.github/workflows/secret-fixture.yaml` publishes it by hand. Tenants
  cannot run it (it is unsigned), so the e2e suite runs it in a throwaway
  namespace. The key is fake and opens nothing. The Dockerfile assembles
  its PEM header at build time, so the repository's own secret scan does
  not match the source.
- **The chart's report-viewing ClusterRoles aggregate to `view`, `edit`
  and `admin`.** Anyone bound to those built-in roles in a namespace can
  read that namespace's reports. Aegis's tenants are bound to their own
  `developer` Role, not to the built-in roles, and reports hold no secret
  values.

## Accepted limitations

- A report is as current as Trivy's database when the workload was last
  scanned. Reports expire after 24 hours, which triggers a rescan.
- Vulnerability findings depend on the image having package metadata. The
  example images are a static Go binary on `scratch`, so Trivy reports
  only the Go module and standard library versions compiled in.
- The operator watches workloads, not images in a registry. An image that
  is not running is not scanned.

## Consequences

- `make test-alerts` unit-tests the three alerts with promtool, including
  the rescan gap.
- `make test-scanning` runs in Kind, as its own CI shard. It checks:
  - the operator's hardening: the restricted profile, non-root and a
    read-only root filesystem;
  - in both tenants, a vulnerability report for the running signed release,
    and a configuration audit of what Aegis rendered with no high or
    critical findings;
  - an exposed-secret report for the planted key, by rule and file, without
    its value in the report or in Prometheus, and the alert firing;
  - that each tenant's developer can read its own reports and not the
    other tenant's, nor cluster-scoped reports or `trivy-system`;
  - that neither a tenant Pod nor a Pod in a namespace without network
    policy can connect to the operator or the Trivy server.
