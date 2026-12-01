# Environments

The platform's own resources are Kustomize bases. Each environment is an
overlay that composes them, so moving Aegis to another cluster means writing
a new overlay, not changing code. Tenant applications are not part of this:
they come from Git through Argo CD ([gitops/](../gitops/README.md)), one
environment per cluster: `gitops/environments/dev` for Kind and
`gitops/environments/prod` for EKS ([ADR 0010](adr/0010-environments-and-promotion.md)).

| Base | Contents |
| --- | --- |
| [config/default](../config/default) | CRD, controller Deployment and namespace, RBAC (the Kubebuilder layout) |
| [config/policies](../config/policies) | Tenant image admission policies ([ADR 0008](adr/0008-admission-policy.md)), with no lab registry |
| [config/tenants](../config/tenants) | The two sample tenants: namespace, quota, limits, network policy, developer RBAC and signed-image admission ([ADR 0009](adr/0009-tenant-signing-identity.md)) |
| [config/components/lab-registry](../config/components/lab-registry) | Kustomize component that admits `aegis.local/` lab images. Kind only |

## Overlays

| | [kind](../config/overlays/kind) | [eks](../config/overlays/eks) |
| --- | --- | --- |
| Controller image | `aegis-controller:dev`, built and loaded by `make local-up` | The signed GHCR release (`v0.2.0`, amd64 and arm64), pinned by index digest |
| Controller replicas | 1 | 2, spread across zones and nodes, with a PodDisruptionBudget |
| Tenant images | Digest-pinned and signed images from `ghcr.io/yelethe1st/`, or `aegis.local/` lab images | Digest-pinned and signed images from `ghcr.io/yelethe1st/` only |
| Status | Applied by `make local-up`, tested end to end | Rendered, schema-checked and policy-tested in CI; not yet applied to a real EKS cluster |

Each overlay's `policies/` directory holds the admission policies for that
environment on their own. `make test-policies` renders both and runs the same
Kyverno CLI cases against them, so a lab image is admitted under `kind` and
denied under `eks`.

## Applying an overlay

Kyverno must be installed first, because the overlay contains Kyverno
policies. The cluster also needs a CNI that enforces NetworkPolicy. Then:

```sh
kubectl apply --server-side --field-manager=aegis-bootstrap -k config/overlays/<env>
kubectl wait --for=condition=Established crd/platformapplications.platform.aegishq.dev
kubectl get validatingpolicies.policies.kyverno.io   # READY must be true
```

`make local-up` runs this for `kind`, retrying while Kyverno's webhook starts.
For `eks`, install Kyverno with its Helm chart and the HA settings from
Kyverno's installation guide, not the lab's `install.yaml`.

## Releasing the controller to an overlay

The `eks` overlay names the controller release by digest in its `images:`
entry; it currently runs `v0.2.0`. Shared clusters run tagged releases, not
`main` builds. To promote a release, take the digest from the tag's
`release-controller` job summary (or the GitHub Release notes), verify it, and
change it in a reviewed commit. A tagged release is signed by `ci.yaml` at
that tag:

```sh
tag=v0.2.0
digest=sha256:8e8fe74bc1b4c793f1e4e476307c4f7b527d93e464611c2198e4a2bb0a0de958
cosign verify "ghcr.io/yelethe1st/aegis-controller@$digest" \
  --certificate-identity "https://github.com/Yelethe1st/aegis/.github/workflows/ci.yaml@refs/tags/$tag" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify "oci://ghcr.io/yelethe1st/aegis-controller@$digest" --repo Yelethe1st/aegis \
  --source-ref "refs/tags/$tag"
```

## The AWS milestone

The AWS resources themselves (VPC, EKS, ECR, the release role and the budget)
are Terraform in [infrastructure/](../infrastructure/README.md)
([ADR 0011](adr/0011-aws-foundations.md)). These changes stay in
`config/overlays/eks` (or a copy of it per cluster):

- **ECR:** set the controller `images:` entry to the ECR repository, and patch
  the approved registry in the two image policies and the tenants'
  `matchImageReferences`, with matching cases under
  `config/policies/tests/eks`. The signing identity does not change
  (ADR 0009).
- **Workload identity:** the controller calls no AWS API, so it needs none.
  Tenant workloads that do get it through EKS Pod Identity or IRSA, set up
  outside this overlay.

## Limits

- The `eks` overlay has not been applied to a real EKS cluster. Its evidence
  is the CI render, kubeconform, the Kyverno CLI cases, and a server-side dry
  run against the Kind lab.
- The sample tenants are the same in both overlays. Onboarding other tenants
  is a roadmap item.
- Nothing yet checks the controller's own image signature at admission. Its
  namespace is outside the tenant policies.

References: [Kustomize: bases and overlays](https://kubectl.docs.kubernetes.io/references/kustomize/glossary/#overlay),
[Kustomize components](https://kubectl.docs.kubernetes.io/guides/config_management/components/),
[Kubebuilder project layout](https://book.kubebuilder.io/cronjob-tutorial/basic-project),
[EKS Best Practices: reliability](https://docs.aws.amazon.com/eks/latest/best-practices/reliability.html),
[Kubernetes: Pod topology spread constraints](https://kubernetes.io/docs/concepts/scheduling-eviction/topology-spread-constraints/),
[Kubernetes: PodDisruptionBudget](https://kubernetes.io/docs/tasks/run-application/configure-pdb/).
