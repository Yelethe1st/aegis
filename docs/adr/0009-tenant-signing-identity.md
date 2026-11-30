# ADR 0009: Tenant release workflow and per-team signing identity

Status: accepted.

## Context

[ADR 0008](0008-admission-policy.md) admits tenant images only from
`ghcr.io/yelethe1st/` and only by digest. It does not say who built an image.
Any digest in the registry passes, including another team's image, the
platform's own controller image, or anything pushed by hand.

The standard answer is signed admission:

- each team releases through a shared, platform-owned build (a "paved road");
- the build signs its output keylessly with Sigstore, so the signing
  certificate names the workflow that built it;
- each tenant's admission policy accepts only that team's identity.

In a real organisation, each team has its own repository. The Fulcio
certificate then carries the team's repository (`githubWorkflowRepository`,
or the newer Source Repository URI extension), which identifies the team.
The reusable workflow appears as the certificate SAN, which identifies the
paved road.

Aegis is one repository. Both teams' images come from it, so the repository
cannot tell the teams apart.

## Decision

1. **One reusable release workflow**, `.github/workflows/tenant-release.yaml`
   (`on: workflow_call`). It runs the platform's Trivy gate, pushes exactly
   the scanned image, signs it with keyless Cosign on public Sigstore, and
   attaches SLSA provenance and the SBOM (the same steps as the controller
   release in `ci.yaml`). Teams cannot skip or reorder these steps.
2. **One caller workflow per team**, `payments-release.yaml` and
   `orders-release.yaml`. The team is identified by the caller's workflow
   `name:` (`payments-release`, `orders-release`).
3. **A `NamespacedImageValidatingPolicy` in each tenant namespace**
   (`config/tenants/team-*.yaml`), on Pods, for images under
   `ghcr.io/yelethe1st/`. It requires a keyless signature with:
   - SAN `https://github.com/Yelethe1st/aegis/.github/workflows/tenant-release.yaml@refs/heads/main`;
   - issuer `https://token.actions.githubusercontent.com`;
   - Kyverno `additionalExtensions`: `githubWorkflowName` set to the team's
     caller name, `githubWorkflowRepository: Yelethe1st/aegis`, and
     `githubWorkflowRef: refs/heads/main`.

   `additionalExtensions` is in the Kyverno v1.20 CRD but not yet in the
   ImageValidatingPolicy docs. Its keys were taken from the v1.20.0 source
   (`pkg/image/verifiers/ivpol/cosign/opts.go`). They are cosign's GitHub
   extension names, and Kyverno rejects unknown keys.
4. **Negative control:** `unsigned-fixture.yaml` (manual dispatch only, with
   no `id-token` permission) publishes a gated but unsigned image. The e2e
   suite requires each tenant to admit its own image and deny the other
   team's, the controller's and the unsigned one.

## Why this departs from the standard

The workflow-name extension (`1.3.6.1.4.1.57264.1.3`) is the stand-in for a
per-team repository, and it is weaker:

- A workflow's `name:` is not unique. Anyone who can push to `main` could add
  a workflow named `payments-release`. In this repository, though, everyone
  who can push to `main` can already change the policies, so the stand-in adds
  no new trust boundary.
- Fulcio marks the extension deprecated, though it still issues it. Its
  replacements (Build Config URI, Source Repository URI) are not keys in
  Kyverno v1.20's `additionalExtensions`.

## Migration

When teams move to their own repositories:

- drop `githubWorkflowName`;
- set `githubWorkflowRepository` to the team's repository;
- keep the SAN, pinned to the platform's `tenant-release.yaml` at a released
  ref (for example a tag) rather than `main`;
- once Kyverno supports Source Repository URI or Build Config URI matching,
  use those (non-deprecated) extensions instead.

In the AWS milestone the registry moves to ECR. The signature identity stays
the same, and only `matchImageReferences` and the registry rule change, as
patches in the EKS overlay ([environments](../environments.md)).

## Consequences

- A second policy per tenant, `aegis-signed-applications`, checks the same
  identity on `PlatformApplication.spec.image` through a custom `images`
  extractor, so a declaration naming another team's or an unsigned image is
  rejected at admission (and an Argo CD sync of it fails) instead of
  producing Pods that are denied later. It runs only on create or when the
  image changes, only for digest-pinned images (undigested ones are denied by
  ADR 0008's policy, so the message never depends on webhook order), and is
  admission-only: background scanning would need
  Kyverno read access to the custom resource, as in ADR 0008. Kyverno's
  built-in extractors cover Pods and Pod controllers only, so the identity is
  written twice per tenant; `config/tenants/tenants_test.go` fails if the two
  copies differ.
- Admission needs network access to GHCR, and to Sigstore's TUF root at
  Kyverno startup. With `failurePolicy: Fail`, an outage blocks new tenant Pods
  that use project-registry images. Lab `aegis.local/` images are not matched.
- `validationConfigurations.mutateDigest` is off. Images are already
  digest-pinned (ADR 0008), and rewriting Pods would cause GitOps drift.
- Developers and Argo CD have no RBAC on `policies.kyverno.io`, so a team
  cannot weaken its own policies. The e2e suite checks this.
- The e2e suite depends on real, public GHCR releases, listed by digest in
  `test/e2e/testdata/signed-images.json`. Signatures do not expire, but the
  file must be updated if those images are deleted.
