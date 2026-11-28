# Image and source security gates

The delivery checks scan the final controller and hello images, emit CycloneDX
SBOMs, and reject detected secrets in the working source tree. They run locally
and in the GitHub Actions `security` job. They do not publish images or configure
repository branch protection.

## Run locally

Requirements: Docker, Python 3.11+, curl, shasum and OpenSSL. The scanner installer
supports macOS/Linux on arm64/x86_64 and writes only to `bin/trivy`.

```sh
make security-tools
make test-security
make security-check
```

Trivy 0.76.2 archives are checked against pinned SHA-256 values from the official
release. No remote install script or third-party scanner Action is executed.
The scanner updates its vulnerability database normally; a download/scan error
fails the command instead of silently skipping the gate. Scanner cache and reports
live under ignored `.local/` paths.

## Policy and evidence

- All High and Critical image vulnerabilities block, whether or not a fix exists.
  Lower severities remain in the complete report. No vulnerability ignore list,
  ignored-unfixed filter or severity suppression is configured.
- The image report must contain a Go binary package inventory. An empty or
  unsupported scan is an error, not a clean bill of health.
- Scanner errors, malformed reports, mismatched image identities and missing SBOM
  inventories fail closed. CLI exit 1 means a policy rejection; exit 2 means the
  check could not complete. Both fail CI.
- Source secret findings at every severity block. Reports retain only target,
  rule, severity and line number. Matching text and code excerpts are removed
  before writing artifacts or printing findings. Raw reports are temporary.
- Source scans exclude `.git`, `bin`, `.local` and Python cache directories. They
  inspect the current source tree, not Git history. Cached/deployed third-party
  platform components and lab Git-server/probe images are outside this release gate.
- Caller `TRIVY_*` environment settings and implicit local scanner/ignore configs
  cannot weaken the configured scan. Policy changes require editing reviewed code.

Images are exported by Docker's content-addressed image ID. Docker can report a
manifest or index ID, while Trivy reports the image config digest. The check reads
the native config from the exported archive and verifies that digest against the
scan. It records both IDs and the archive hash without confusing them with a
published registry digest. No registry digest is invented for an unpublished image.

For each release image, `.local/security/` contains:

| File | Contents |
| --- | --- |
| `*.vulnerabilities.json` | Full package inventory and vulnerability findings |
| `*.cdx.json` | CycloneDX SBOM of the final image |
| `*.gate.json` | Decision, image/config/archive identities, architecture, scanner/DB metadata and report/SBOM hashes |
| `repository.secrets.json` | Redacted source secret findings |

Before rescanning, matching prior results are removed so an incomplete scan cannot
leave a stale passing gate result. Reports are observations against the database
available at scan time, not proof that an image has no vulnerabilities. SBOM hashes
are integrity references, not signatures or provenance attestations.

## Negative controls

`make test-security` runs policy unit tests, then builds a deliberately obsolete
Go 1.20 fixture image and requires the real scanner to reject it. This image is
**never run, deployed or published**. The test also generates a temporary private
key that is not registered with any service, requires secret detection, verifies
artifact redaction and deletes the key. Negative-control artifacts are named
`negative-*`; their blocked decisions are expected. The test succeeds only when
the scanner rejects both fixtures for the intended reasons.

## Build and CI controls

Release Go images use Go 1.27.3 pinned to a multi-platform builder digest. The
module now requires Go 1.26 because the patched `x/net` dependency set requires it.
CI reads the Go toolchain from go.mod (1.27.3). The obsolete negative fixture is deliberately excluded
from dependency-update automation; upgrading it would defeat its purpose.

All GitHub Actions are pinned to commit SHAs. Checkout does not persist credentials,
and workflow permissions remain `contents: read`. Integration depends on both
verification and the security job passing. JSON reports are uploaded even when a
gate fails, with 14-day retention; image archives and raw secrets are not uploaded.
Dependabot configuration covers Actions, Go dependencies and normal Dockerfiles.
A repository administrator still needs to configure required checks and branch
protection after hosting the project. A PR can change workflow code, so review of
those changes is part of the trust boundary.

The architecture actually built on the runner is scanned: local validation uses
arm64; GitHub's Ubuntu job builds amd64. Neither substitutes for scanning every
platform in a future multi-platform release.

## Remaining delivery milestones

ECR/OIDC publishing, Cosign/provenance, signed admission and environment promotion
are not configured. Admission already requires digest-pinned images from the
project registry in tenant namespaces; see [tenant admission policy](admission-policy.md).
The security job needs no publishing credentials. Add publishing only after the
registry, repository and identity configuration are concrete, and publish the
exact tested image rather than rebuilding after the gate.

Official references:

- [Trivy reporting](https://trivy.dev/docs/latest/configuration/reporting/)
- [Trivy 0.76.2 release](https://github.com/aquasecurity/trivy/releases/tag/v0.76.2)
- [Go release history and support policy](https://go.dev/doc/devel/release)
