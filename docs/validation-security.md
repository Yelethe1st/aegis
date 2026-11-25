# Security pipeline validation — 18 November 2026

Validated locally on macOS arm64 with Docker, Trivy 0.76.2 and Go 1.26.11.
The vulnerability database used for the final image reports was updated at
2026-11-18 13:03:23 UTC. Reports record the full database metadata and image
identities under `.local/security/`.

## Findings and remediation

The original controller image contained High-severity findings in the Go standard
library, `golang.org/x/net` and `golang.org/x/text`. No exceptions were added.
Release builders were changed to Go 1.26.11 with a pinned multi-platform digest.
The module was upgraded to `x/net` 0.62.0 and its compatible patched `x/text` 0.43.0
and related dependency set. That set raises the module minimum to Go 1.26.0;
CI and release builds use the patched 1.26.11 version.

The initial identity assertion exposed a Docker containerd distinction: Docker's
image ID was a manifest/index ID while Trivy reported the image config digest.
The final gate independently hashes the native config in the exported archive,
checks it against the report, and records both identities.

## Results

| Check | Observed result |
| --- | --- |
| Source secret scan | Zero findings |
| Controller final image | Zero High/Critical findings; CycloneDX inventory with 59 components |
| Hello final image | Zero High/Critical findings; CycloneDX inventory with 2 components |
| Deliberately obsolete Go image | 43 High/Critical findings; rejected by the real scanner; never run |
| Throwaway private-key fixture | One finding; rejected; no key material retained in the artifact |
| Missing image | Exit 2; stale passing result removed |
| Policy tests | Six tests passed, including unfixed vulnerabilities and malformed/empty reports |
| Go checks | Race tests, vet, controller/CLI builds and Kustomize rendering passed |
| API generation | Generated deepcopy code and CRD unchanged under Go 1.26.11 |
| CI syntax | actionlint passed; Dependabot YAML parsed |
| Patched hello runtime | HTTP 200 with expected response, read-only filesystem and dropped capabilities |

The temporary runtime container and private key were removed. No Kubernetes
cluster or cloud deployment was performed during this milestone. Local JSON
reports/SBOMs remain available; image archives used for scanning were temporary.

CI now has a security job with negative controls and real image scans. Integration
requires verification and security jobs to pass. Commit-pinned Actions upload only
JSON reports with 14-day retention, even on failure. Checkout credentials are not
persisted and workflow permissions remain read-only.

Hosted CI has not run: this workspace currently has no Git repository/remote.
Required branch checks, ECR/OIDC publishing, signatures/provenance, admission policy
and scans of every release architecture are still unverified future work. Local
arm64 results do not establish amd64 results; the configured Ubuntu CI job will
build and scan its own images.

Reproduce with `make security-tools`, `make test-security`, and
`make security-check`. See the [gate policy and artifact guide](security/supply-chain.md).
