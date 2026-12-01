# ADR 0011: AWS foundations with Terraform

Status: accepted. Not yet applied to an AWS account.

## Context

[ADR 0001](0001-ownership-and-api.md) gives Terraform ownership of the AWS
foundations, and [ADR 0003](0003-platform-scope-and-architecture.md) reserves
`infrastructure/` for its modules and environments. The `prod` environment
([ADR 0010](0010-environments-and-promotion.md)) needs an EKS cluster, and the
EKS overlay ([environments](../environments.md)) needs ECR repositories and a
cluster that enforces NetworkPolicy.

No AWS account has been chosen yet, so everything here must be buildable and
testable without one.

## Decision

1. **Terraform 1.17**, as ADR 0003 names, installed pinned and
   checksum-verified into `./bin` (`make infra-tools`). Terraform is licensed
   under the BSL; using it to provision infrastructure is permitted. OpenTofu
   is the open-source fork if that ever matters.
2. **Community modules.** `terraform-aws-modules/vpc` and
   `terraform-aws-modules/eks` are the standard building blocks, pinned by
   version and configured to the EKS Best Practices Guide. Their
   security-relevant defaults are relied on: Secrets encrypted with a
   module-created KMS key, IMDSv2 required with a hop limit of 1, and the api,
   audit and authenticator control plane logs. Root configurations pin the
   AWS provider exactly; lock files record hashes for Linux and macOS on
   amd64 and arm64.
3. **Layout.** `infrastructure/modules/platform` holds everything for one
   environment; `infrastructure/environments/prod` is a thin root that sets
   its inputs; `infrastructure/bootstrap` creates the state bucket once per
   account.
4. **State.** One S3 bucket (versioned, KMS-encrypted, public access blocked,
   TLS-only) with S3 native locking (`use_lockfile`), no DynamoDB table. The
   bucket, region and key come from a git-ignored `backend.hcl`, so no
   account-specific value is committed.
5. **Cluster.**
   - Nodes in private subnets across three availability zones, with one NAT
     gateway by default (`single_nat_gateway`; one per zone survives a zone
     outage).
   - A private API endpoint for nodes, and a public one limited to listed
     CIDRs. A validation rule rejects `0.0.0.0/0`.
   - Access entries only (`authentication_mode = "API"`). Admins are listed
     explicitly; whoever runs Terraform gets no implicit access.
   - The VPC CNI enforces NetworkPolicy. This differs from the Kind lab's
     Calico, but it enforces the same tenant isolation policies.
   - Graviton (arm64) nodes by default, since Aegis images are multi-platform.
6. **ECR.** One repository per release. Every tag is immutable; images are
   scanned on push and KMS-encrypted. Releases to ECR will push only
   immutable tags, never the moving `main` tag GHCR carries.
7. **CI identity.** A GitHub Actions OIDC role, limited to this repository's
   `main` branch and `v*` tags and to pushing to the release repositories. No
   AWS keys are stored.
8. **Cost control.** A monthly AWS Budget alerts at 80% of actual and 100% of
   forecast spend. `allow_destroy` (default true) lets `terraform destroy`
   remove the cluster and non-empty repositories, assuming the environment
   is created for test runs and torn down afterwards. That is pending the
   maintainer's decision.
9. **Checks without an account** (`make infra-check`, CI job
   `infrastructure`): `terraform fmt`, `validate`, `terraform test` with
   mocked providers (asserting subnets, add-ons, access, ECR, the OIDC trust
   policy and the budget, and that each input validation rejects bad
   values), and a Trivy misconfiguration scan that fails on any HIGH or
   CRITICAL finding without a reasoned ignore.

## Accepted findings

Two findings are ignored in `modules/platform/main.tf`, with reasons:

- **AVD-AWS-0040** (public API endpoint): it is limited to
  `public_access_cidrs`. A private-only endpoint needs a VPN or bastion,
  which an environment created per test run doesn't justify. Revisit if the
  environment becomes always-on.
- **AVD-AWS-0104** (unrestricted node egress): nodes need egress through the
  NAT gateway to pull images from GHCR and reach Sigstore for signature
  verification. A restrictive egress allow-list (VPC endpoints plus a proxy)
  is a later hardening step.

## Consequences

- Nothing here has been planned against real AWS. The mocked tests show
  Aegis's intended configuration, not that AWS accepts it. The first
  `terraform plan` in a real account is the next evidence.
- Installing cluster software (Kyverno via its Helm chart, Argo CD,
  `config/overlays/eks`, `gitops/argocd/prod`) is not in this Terraform. It
  is the next step after the cluster exists.
- The release workflows still publish to GHCR only. Publishing to ECR, with
  the role above, comes with the ECR changes in the EKS overlay.
