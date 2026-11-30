# ADR 0008: Tenant admission policy with Kyverno

Status: accepted.

## Context

[ADR 0004](0004-capability-inventory-and-priorities.md) requires a demonstration
of both a rejected vulnerable build and a denied policy-violating application,
using Kyverno or OPA Gatekeeper. The Trivy gate covers the first. Without
admission policy, a tenant could declare any image, from any registry, by a
mutable tag. Nothing would record which build was running, and the Trivy scan
would not cover it.

Three standard options exist:

- **Kubernetes ValidatingAdmissionPolicy** is built in (GA since 1.30), but it
  cannot verify image signatures, which the next milestone needs.
- **OPA Gatekeeper** uses Rego, a second policy language next to the CEL that
  the CRD validation rules already use.
- **Kyverno `ValidatingPolicy`** (`policies.kyverno.io/v1`) is a superset of
  ValidatingAdmissionPolicy that also uses CEL. Kyverno's
  `ImageValidatingPolicy` verifies Cosign signatures and attestations.

## Decision

1. **Kyverno v1.20**, the release with community patch support, tested on
   Kubernetes 1.34–1.37. It is installed in the Kind lab from the checksummed
   release `install.yaml` (`scripts/install-kyverno.sh`), the way Calico and
   Argo CD are installed. Kyverno documents this manifest for non-production
   clusters and its Helm chart for production; a shared cluster uses the chart.
2. **Two CEL `ValidatingPolicy` resources** in `config/policies`, scoped to
   namespaces labelled `platform.aegishq.dev/tenant`, with `Deny` and
   `failurePolicy: Fail`:
   - `aegis-application-images` checks `PlatformApplication.spec.image`, so a
     developer or Argo CD sync is rejected before the controller acts on it.
     It is admission-only, so Kyverno needs no read access to the custom
     resource.
   - `aegis-pod-images` applies the same rules to every container of every
     Pod in a tenant namespace, whoever creates it.
3. **Image rule:** an image must be from `ghcr.io/yelethe1st/` and pinned by
   digest, or be a lab image under `aegis.local/`.
4. **`aegis.local/` lab images (the non-standard part).** Images built by
   `make local-up` and loaded into Kind are named `aegis.local/<name>:dev`.
   `.local` is reserved for link-local names (RFC 6762), so no public
   registry can serve them, and a missing image fails rather than pulling
   something else. Unqualified names such as `hello:dev` resolve to Docker
   Hub, so a policy could not tell them apart from a public pull. There is no
   ecosystem-wide convention for this. Kind's own docs load images under any
   name, and `kind.local` is a ko convention rather than a Kubernetes one. A
   shared cluster's policy has no `aegis.local` branch at all: the base
   policies have an empty `labRegistries` variable, and only the Kind overlay
   sets it to `aegis.local`, through a Kustomize component
   ([environments](../environments.md)).
5. **Tests:** Kyverno CLI unit tests (`make test-policies`), as Kyverno
   recommends, and Ginkgo e2e on Kind, as CLAUDE.md requires for admission
   behaviour. Kyverno's Chainsaw e2e tool is not added; the existing Ginkgo
   suite covers both tenants and the Argo CD sync path.

## Consequences

- With `failurePolicy: Fail`, tenant Pods cannot be created while Kyverno's
  admission controller is unavailable. That is the secure default for an
  enforcing policy. The lab runs one replica; the production Helm values need
  the HA settings from Kyverno's installation guide.
- The registry allow-list names one GitHub owner. A second registry (ECR, in
  the AWS milestone) is patched into both policies by the EKS overlay, with
  matching tests.
- Kyverno's images are referenced by tag in the release manifest. The
  manifest checksum fixes which images are referenced, not their content.
  Pinning by digest needs the Helm chart's image values.
- Signed admission per team is added by
  [ADR 0009](0009-tenant-signing-identity.md).
