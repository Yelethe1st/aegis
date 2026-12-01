# Aegis AWS foundations

Terraform for the `prod` environment's AWS resources: a VPC, an EKS cluster,
ECR repositories, a GitHub Actions role and a cost budget. The decisions are in
[ADR 0011](../docs/adr/0011-aws-foundations.md), and the environment model in
[ADR 0010](../docs/adr/0010-environments-and-promotion.md).

**Status:** this has been built and tested offline, but not yet applied to an
AWS account.

| Directory | Purpose |
| --- | --- |
| `bootstrap/` | The state bucket and its KMS key. Applied once per account, with local state. |
| `modules/platform/` | Everything for one environment: VPC, EKS, ECR, the GitHub OIDC role and the budget. |
| `environments/prod/` | The prod root: provider, S3 backend and the module's inputs. |

## Checks without an account

```sh
make infra-check   # fmt, validate, mocked terraform test, Trivy scan
```

This needs no AWS credentials. It runs in CI as the `infrastructure` job.

## First use in an account

You need `bin/terraform` (`make infra-tools`), AWS credentials for an
administrator in the target account, and preferably a dedicated account, so
teardown can't touch anything else.

1. **State bucket** (once per account):

   ```sh
   cd infrastructure/bootstrap
   ../../bin/terraform init
   ../../bin/terraform apply -var region=<region> -var state_bucket_name=<globally unique name>
   ```

   This step keeps its own small state locally (`terraform.tfstate`,
   git-ignored). Keep that file: it's the only record of the bucket.
2. **Prod settings:** in `infrastructure/environments/prod`, copy
   `backend.hcl.example` to `backend.hcl`, using the bootstrap outputs. Then copy
   `terraform.tfvars.example` to `terraform.tfvars`. Both are git-ignored.
3. **Plan and apply:**

   ```sh
   cd infrastructure/environments/prod
   ../../../bin/terraform init -backend-config=backend.hcl
   ../../../bin/terraform plan -out=prod.tfplan
   ../../../bin/terraform apply prod.tfplan
   aws eks update-kubeconfig --name "$(../../../bin/terraform output -raw cluster_name)" --region <region>
   ```

4. **Install the cluster software**, which isn't in Terraform: Kyverno (Helm
   chart), Argo CD, `config/overlays/eks` and `gitops/argocd/prod`. See
   [environments](../docs/environments.md).

## Teardown

```sh
cd infrastructure/environments/prod
../../../bin/terraform destroy
```

With `allow_destroy = true` (the default), this removes the cluster, the
VPC and the ECR repositories, including their images. The bootstrap state
bucket stays, so the next environment can reuse it. Check afterwards that no
EKS cluster, NAT gateway or load balancer is left in the region.

## Cost

These are approximate us-east-1 list prices while the environment exists.
Check the AWS Pricing Calculator for your region.

| Item | Approximate cost |
| --- | --- |
| EKS control plane (standard support) | $0.10/hour, about $73/month |
| One NAT gateway | $0.045/hour plus data processing, about $33/month |
| Two t4g.large on-demand nodes | about $0.13/hour, about $98/month |
| KMS keys, CloudWatch logs, ECR storage | a few dollars a month |

Running all the time costs about $200 a month. Created for a test run and
destroyed afterwards, it costs about $0.30 an hour. The budget alert warns at
80% of `budget_limit_usd` but doesn't stop spending; tearing the environment
down does.
