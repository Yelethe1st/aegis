# Image and source security gates

The delivery checks scan the final controller and hello images, emit CycloneDX
SBOMs, and reject detected secrets in the working source tree. They run locally
and in the GitHub Actions `security` job. The `release-controller` job reuses the
image gate before publishing; see [signed controller release](#signed-controller-release).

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
| `*.cdx.json` | CycloneDX SBOM of the final image (one per platform for releases, e.g. `controller-arm64.cdx.json`) |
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
and workflow permissions default to `contents: read` (`{}` in the release
workflows). Only the publishing jobs (`release-controller` and `tenant-release`)
get `packages`, `id-token`, `attestations` and `artifact-metadata` write. Integration depends on both
verification and the security job passing. JSON reports are uploaded even when a
gate fails, with 14-day retention; image archives and raw secrets are not uploaded.
Dependabot configuration covers Actions, Go dependencies and normal Dockerfiles.
A repository administrator still needs to configure required checks and branch
protection after hosting the project. A PR can change workflow code, so review of
those changes is part of the trust boundary.

`make security-check` scans the host's own architecture: local validation uses
arm64, and GitHub's Ubuntu job amd64. Releases scan every published platform
separately (below). The Dockerfiles cross-compile in a build stage that runs on
the build host's platform (`FROM --platform=$BUILDPLATFORM`), so building
arm64 on an amd64 runner needs no emulation.

## Signed controller release

On a push to `main` or a `v*` tag, after `verify`, `security` and `integration`
pass, the `release-controller` job publishes the controller image to
`ghcr.io/yelethe1st/aegis-controller`. Pull requests never publish and never
get registry, OIDC or attestation permissions.

1. `scripts/release/publish-image.sh` builds the image separately for
   `linux/amd64` and `linux/arm64`, each a single image manifest (no BuildKit
   attestation index). It runs the same Trivy gate on each platform
   (`controller-amd64`, `controller-arm64`), pushes each as
   `<first tag>-<arch>`, reads it back from the registry by digest and fails
   unless its config digest is the one the gate scanned for that platform.
2. It then publishes a multi-platform index of exactly those two manifests
   under `sha-<12-char commit>` and `main` (or the tag name), and fails unless
   the index lists exactly the verified manifests and every tag resolves to
   the index digest.
3. `cosign sign --recursive` signs the index and each platform image keylessly
   on the public Sigstore instance (Fulcio certificate from the job's GitHub
   OIDC token, Rekor log entry). No key material exists to store or rotate.
4. `actions/attest` attaches a SLSA v1 build-provenance attestation to the
   index, and each platform's CycloneDX SBOM from the gate to that platform's
   image, all pushed to the registry.
5. The job verifies the signatures and attestations as a consumer would, bound
   to this repository and `ci.yaml`, and fails the release otherwise.

Tags are conveniences; deploy and admit by the index digest. The container
runtime picks the platform image from the index. To verify a release:

```sh
INDEX=ghcr.io/yelethe1st/aegis-controller@sha256:<index digest>
cosign verify "$INDEX" \
  --certificate-identity https://github.com/Yelethe1st/aegis/.github/workflows/ci.yaml@refs/heads/main \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify "oci://$INDEX" --repo Yelethe1st/aegis \
  --predicate-type https://slsa.dev/provenance/v1
# SBOMs are per platform: list the index, then verify a platform image.
docker buildx imagetools inspect "$INDEX"
gh attestation verify oci://ghcr.io/yelethe1st/aegis-controller@sha256:<platform digest> \
  --repo Yelethe1st/aegis --predicate-type https://cyclonedx.org/bom
```

For a tag release, the identity ends in `@refs/tags/<tag>`. Releases up to and
including `v0.1.0` are `linux/amd64` only, with a single image manifest.

## Tenant releases

Teams release through the reusable workflow
`.github/workflows/tenant-release.yaml`, which runs the same steps as the
controller release (gate each platform, publish the scanned images under a
multi-platform index, sign, attest, verify).
Each team has a caller workflow: `payments-release.yaml` and
`orders-release.yaml`. They run on pushes to `main` that touch the app or the
release tooling, or by manual dispatch, and publish
`ghcr.io/yelethe1st/aegis-<team>-<app>`. The signature identity is the
reusable workflow (SAN) plus the caller's workflow name, which each tenant's
admission policy requires ([ADR 0009](../adr/0009-tenant-signing-identity.md)):

```sh
IMAGE=ghcr.io/yelethe1st/aegis-payments-hello@sha256:<digest>
cosign verify "$IMAGE" \
  --certificate-identity https://github.com/Yelethe1st/aegis/.github/workflows/tenant-release.yaml@refs/heads/main \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-github-workflow-name payments-release \
  --certificate-github-workflow-repository Yelethe1st/aegis \
  --certificate-github-workflow-ref refs/heads/main
```

`unsigned-fixture.yaml` (manual dispatch only) publishes a gated, unsigned
negative-control image for the e2e suite. Its job has no `id-token`
permission, so it cannot sign.

Limits: releases cover `linux/amd64` and `linux/arm64` only. GitHub artifact attestations need a public repository on the Free plan. The Kind
lab still runs a locally built `aegis-controller:dev`. Tenant signing and signed
admission are described under [tenant releases](#tenant-releases).

Official references:

- [Trivy reporting](https://trivy.dev/docs/latest/configuration/reporting/)
- [Trivy 0.76.2 release](https://github.com/aquasecurity/trivy/releases/tag/v0.76.2)
- [Sigstore cosign: signing containers](https://docs.sigstore.dev/cosign/signing/signing_with_containers/)
- [GitHub: using artifact attestations](https://docs.github.com/en/actions/security-for-github-actions/using-artifact-attestations/using-artifact-attestations-to-establish-provenance-for-builds)
- [SLSA provenance v1](https://slsa.dev/spec/v1.0/provenance)
- [Docker: multi-platform builds (including cross-compilation with `BUILDPLATFORM`)](https://docs.docker.com/build/building/multi-platform/)
- [Go release history and support policy](https://go.dev/doc/devel/release)
