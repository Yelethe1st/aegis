# Tenant admission policy

Kyverno enforces where tenant images may come from. The decision and the
alternatives are in [ADR 0008](../adr/0008-admission-policy.md).

## Enforced rule

In every namespace labelled `platform.aegishq.dev/tenant`, an image must be one of:

| Allowed | Example |
| --- | --- |
| From `ghcr.io/yelethe1st/`, pinned by digest (a tag may also be present) | `ghcr.io/yelethe1st/hello:v1@sha256:4f2a…` |
| In the Kind lab only: an image under the reserved host `aegis.local/` | `aegis.local/hello:dev` |

Two `ValidatingPolicy` resources in [config/policies](../../config/policies)
apply it. That base has no lab registry; the Kind overlay adds `aegis.local`
through the [lab-registry component](../../config/components/lab-registry),
and the EKS overlay does not (see [environments](../environments.md)):

- **`aegis-application-images`** checks `PlatformApplication.spec.image` at
  admission. Developers, `kubectl apply` and Argo CD syncs are all rejected
  before the controller sees the declaration.
- **`aegis-pod-images`** checks every container, init container and ephemeral
  container of every Pod in a tenant namespace, including Pods created by an
  administrator. It also runs in background mode, so Kyverno's policy reports
  list Pods that existed before the policy did.

Both policies deny the request (`validationActions: [Deny]`) and fail closed
(`failurePolicy: Fail`). The messages name the image and the rule it broke:

```text
spec.image ghcr.io/yelethe1st/hello:v1 must be pinned by digest (@sha256:...)
spec.image nginx:1.27 is not from an approved registry: use ghcr.io/yelethe1st/ or aegis.local/
```

Images under `aegis.local/` exist only in the Kind lab. They are built by
`make local-up`, loaded into the nodes with `kind load`, and no registry can
serve them. Shared clusters deny them like any other unapproved registry.
Unqualified names such as `hello:dev` are rejected, because
Kubernetes resolves them to Docker Hub.

## Signed images per team

Each tenant namespace also has two `NamespacedImageValidatingPolicy`
resources, `aegis-signed-images` and `aegis-signed-applications`, defined in [config/tenants](../../config/tenants).
Every Pod image under `ghcr.io/yelethe1st/` needs a keyless Cosign signature
from the tenant release workflow (`tenant-release.yaml` on `main`), called by
that team's own workflow (`payments-release` or `orders-release`). The design,
and why a workflow name stands in for a per-team repository, is in
[ADR 0009](../adr/0009-tenant-signing-identity.md).

| In `team-payments` | Result |
| --- | --- |
| `ghcr.io/yelethe1st/aegis-payments-hello@sha256:…` released by `payments-release` | admitted |
| `ghcr.io/yelethe1st/aegis-orders-hello@sha256:…` released by `orders-release` | denied |
| `ghcr.io/yelethe1st/aegis-controller@sha256:…` signed by the platform's `ci.yaml` | denied |
| `ghcr.io/yelethe1st/aegis-unsigned-fixture@sha256:…` | denied |

```text
images must be signed by the team-payments release workflow (tenant-release.yaml via payments-release on main)
```

To release, a team pushes to `main` (or dispatches its workflow). The job
summary prints the signed digest, and that digest goes in the team's
`PlatformApplication`. Verify an image yourself with the `cosign verify`
command in the [supply-chain guide](supply-chain.md#tenant-releases).

`aegis-signed-images` checks Pods (and, through Kyverno's autogen, Pod
templates). A second policy, `aegis-signed-applications`, requires the same
signature on `PlatformApplication.spec.image`, so a declaration naming another
team's or an unsigned image is rejected when it is created or when its image
changes, before the controller acts on it:

```text
spec.image must be signed by the team-payments release workflow (tenant-release.yaml via payments-release on main)
```

It is admission-only, like `aegis-application-images`, and skips updates that
leave the image unchanged (finalizers, labels). It also skips images without a
digest: `aegis-application-images` denies those, and leaving them to one policy
keeps the message the same whichever webhook answers first.

## In the GitOps flow

A commit with a denied image does not reach the cluster. Argo CD's sync for
that revision fails with the policy message, the application stays
`OutOfSync`, and the previous declaration and Deployment keep running:

```sh
kubectl --context kind-aegis -n argocd get application aegis-payments-dev \
  -o jsonpath='{.status.operationState.message}'
```

Fix the image in Git, or `git revert` the commit. Do not change the policy to
let a release through.

## Reproduce

```sh
make test-policies     # Kyverno CLI cases (no cluster), Kind and EKS policies
make local-up          # installs Kyverno v1.20.0 and the policies
make test-isolation    # denials in both tenants, for developers and administrators,
                       # and signed admission against real GHCR releases
make gitops-up && make test-gitops   # denied commit fails the Argo CD sync
```

`make test-policies` installs the checksum-pinned Kyverno CLI into `./bin` and
renders each overlay's policies (`config/overlays/<env>/policies`), then runs
the shared cases in [config/policies/tests](../../config/policies/tests)
against each: `kind/kyverno-test.yaml` admits lab images, `eks/kyverno-test.yaml`
denies them. The cases include look-alike owners (`ghcr.io/yelethe1st-evil/`), look-alike
lab hosts (`aegis.local.attacker.example/`), unqualified names, invalid
references, and namespaces outside the tenant selector. CI runs it in the
`verify` job, and the Kind suites in the `integration` job.

## Changing the policy

- Add a registry, for example ECR in the AWS milestone, as a patch in the
  overlay that needs it, with passing and failing cases in
  `config/policies/tests/<env>`.
- Keep `labRegistries` the first variable in both policies: the lab-registry
  component's JSON patch tests for it there and fails the build otherwise.
- Exceptions use Kyverno `PolicyException` (`policies.kyverno.io/v1`) and are
  administrator-only. Tenants have no RBAC for policies or exceptions.
- Check `kubectl --context kind-aegis get validatingpolicies`: `READY` must be
  `true`, or the webhook is not registered and nothing is enforced.

## Limits

- Kyverno runs as a single replica in the lab. With `failurePolicy: Fail`,
  tenant Pods cannot be created while its admission controller is down.
- This rule controls where images come from. Who built them is checked by
  the signed-image policy above; what they contain is checked by the Trivy
  gate before release.
- Platform namespaces (`aegis-system`, `argocd`, `kyverno`, `kube-system`)
  are outside the tenant selector.

References: [Kyverno ValidatingPolicy](https://kyverno.io/docs/policy-types/validating-policy/),
[Kyverno CEL libraries (image)](https://kyverno.io/docs/policy-types/cel-libraries/),
[Kyverno CLI test](https://kyverno.io/docs/kyverno-cli/reference/kyverno_test/),
[Kustomize components](https://kubectl.docs.kubernetes.io/guides/config_management/components/),
[Kyverno releases and compatibility](https://kyverno.io/docs/installation/releases/),
[Kubernetes ValidatingAdmissionPolicy](https://kubernetes.io/docs/reference/access-authn-authz/validating-admission-policy/),
[Kubernetes images: image names](https://kubernetes.io/docs/concepts/containers/images/#image-names).
