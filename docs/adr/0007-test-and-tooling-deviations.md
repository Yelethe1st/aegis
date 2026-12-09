# ADR 0007: Documented departures from the Kubebuilder test and tooling defaults

Status: accepted.

## Context

CLAUDE.md requires the standard Kubernetes/Go tool or pattern unless an ADR
explains why it does not fit. The test layers, CLI and schema validation
follow Kubebuilder, Cobra and kubeconform conventions. Three choices differ
from the defaults those projects scaffold or document.

## Decision

1. **setup-envtest is pinned to a commit, not a release branch.** The
   Kubebuilder Makefile runs setup-envtest at `release-X.Y` of
   controller-runtime. Aegis pins the last `tools/setup-envtest` commit on
   that branch (see the Makefile), so a moving branch cannot change test
   tooling between runs. `ENVTEST_K8S_VERSION` is still derived from
   `k8s.io/api`, as in the scaffold. Bump the commit with controller-runtime.

2. **The e2e suite runs against a pre-provisioned lab, not a cluster it
   builds.** The Kubebuilder e2e scaffold builds and deploys the manager
   in BeforeSuite. Aegis' e2e needs Calico, two tenants, and, for the GitOps
   stage, Argo CD and a Git server, so `make local-up` and `make gitops-up`
   provision the lab and the suite verifies it in ordered stages selected by
   Ginkgo labels (`lifecycle`, `isolation`, `gitops`). Specs still drive the
   cluster through kubectl, as the scaffold's `test/utils` does.

   CI splits the stages into shards, one Kind cluster each, that run in
   parallel as a GitHub Actions matrix (`scripts/ci/e2e.sh`). Each shard
   provisions only the add-ons its suites need. Because shards cannot catch
   add-ons that interfere with each other, the nightly schedule, manual runs
   (`workflow_dispatch`) and release tags run every stage on one cluster.

3. **kubeconform skips `CustomResourceDefinition`.** Neither the default
   schema registry nor the CRDs-catalog publishes a schema for the CRD kind
   itself. The generated CRD is instead installed into a real API server on
   every envtest run, which is a stricter check than a JSON schema.

## Consequences

Revisit (1) if Kubebuilder starts pinning setup-envtest more tightly, (2) if
the lab can be provisioned quickly enough for BeforeSuite, and (3) if a CRD
schema becomes available upstream.
