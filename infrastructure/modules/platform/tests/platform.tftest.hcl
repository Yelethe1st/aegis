# Offline tests: every provider is mocked, so no AWS account or credentials
# are needed (make infra-check). They check the configuration Aegis sets and
# the input validations; they cannot show that AWS accepts it, which needs a
# real plan (infrastructure/README.md).

mock_provider "aws" {
  mock_data "aws_availability_zones" {
    defaults = { names = ["eu-west-2a", "eu-west-2b", "eu-west-2c"] }
  }
  mock_data "aws_partition" {
    defaults = { partition = "aws", dns_suffix = "amazonaws.com" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012", arn = "arn:aws:iam::123456789012:role/terraform" }
  }
  mock_data "aws_region" {
    defaults = { region = "eu-west-2", name = "eu-west-2" }
  }
  # The community modules decode these documents.
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{\"Version\":\"2012-10-17\",\"Statement\":[]}" }
  }
  # The provider still validates ARN-shaped arguments, so resources whose
  # ARNs feed other resources need ARN-shaped mock values.
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws:iam::123456789012:role/mock" }
  }
  mock_resource "aws_iam_policy" {
    defaults = { arn = "arn:aws:iam::123456789012:policy/mock" }
  }
  mock_resource "aws_cloudwatch_log_group" {
    defaults = { arn = "arn:aws:logs:eu-west-2:123456789012:log-group:mock" }
  }
  mock_resource "aws_kms_key" {
    defaults = { arn = "arn:aws:kms:eu-west-2:123456789012:key/00000000-0000-0000-0000-000000000000" }
  }
  mock_data "aws_eks_addon_version" {
    defaults = { version = "v1.0.0-eksbuild.1" }
  }
  mock_resource "aws_eks_cluster" {
    defaults = {
      arn                   = "arn:aws:eks:eu-west-2:123456789012:cluster/aegis-prod"
      endpoint              = "https://mock.eks.eu-west-2.amazonaws.com"
      certificate_authority = [{ data = "bW9jaw==" }]
      identity              = [{ oidc = [{ issuer = "https://oidc.eks.eu-west-2.amazonaws.com/id/MOCK" }] }]
    }
  }
  mock_resource "aws_launch_template" {
    defaults = { id = "lt-0123456789abcdef0", arn = "arn:aws:ec2:eu-west-2:123456789012:launch-template/lt-0123456789abcdef0" }
  }
  mock_resource "aws_iam_openid_connect_provider" {
    defaults = { arn = "arn:aws:iam::123456789012:oidc-provider/token.actions.githubusercontent.com" }
  }
  mock_resource "aws_ecr_repository" {
    defaults = { arn = "arn:aws:ecr:eu-west-2:123456789012:repository/mock" }
  }
}

mock_provider "tls" {}
mock_provider "time" {}

variables {
  environment                  = "prod"
  public_access_cidrs          = ["203.0.113.10/32"]
  cluster_admin_principal_arns = ["arn:aws:iam::123456789012:role/platform-admin"]
  budget_limit_usd             = 150
  budget_alert_emails          = ["alerts@example.com"]
}

run "network" {
  command = apply

  assert {
    condition     = module.vpc.private_subnets_cidr_blocks == tolist(["10.40.0.0/20", "10.40.16.0/20", "10.40.32.0/20"])
    error_message = "nodes need one private /20 per availability zone"
  }
  assert {
    condition     = module.vpc.public_subnets_cidr_blocks == tolist(["10.40.48.0/24", "10.40.49.0/24", "10.40.50.0/24"])
    error_message = "public subnets must not overlap the private ones"
  }
  assert {
    condition     = length(module.vpc.natgw_ids) == 1
    error_message = "single_nat_gateway = true must create one NAT gateway"
  }
  assert {
    condition     = module.vpc.vpc_flow_log_id != null
    error_message = "VPC flow logs must be enabled"
  }
}

run "cluster" {
  command = apply

  assert {
    condition     = module.eks.cluster_name == "aegis-prod"
    error_message = "the cluster is named <name>-<environment>"
  }
  assert {
    condition     = toset(keys(module.eks.cluster_addons)) == toset(["vpc-cni", "eks-pod-identity-agent", "kube-proxy", "coredns"])
    error_message = "the cluster needs the VPC CNI, Pod Identity agent, kube-proxy and CoreDNS add-ons"
  }
  assert {
    condition     = jsondecode(module.eks.cluster_addons["vpc-cni"].configuration_values).enableNetworkPolicy == "true"
    error_message = "the VPC CNI must enforce NetworkPolicy, which tenant isolation depends on"
  }
  assert {
    condition = [for e in values(module.eks.access_entries) : e.principal_arn] == [
      "arn:aws:iam::123456789012:role/platform-admin",
    ]
    error_message = "only the listed principals get cluster access"
  }
}

run "registry" {
  command = apply

  assert {
    condition     = toset(keys(aws_ecr_repository.release)) == toset(["aegis-controller", "aegis-payments-hello", "aegis-orders-hello"])
    error_message = "one repository per release"
  }
  assert {
    condition = alltrue([for r in aws_ecr_repository.release :
      r.image_tag_mutability == "IMMUTABLE"
      && r.image_scanning_configuration[0].scan_on_push
      && r.encryption_configuration[0].encryption_type == "KMS"
    ])
    error_message = "release tags must be immutable, scanned on push and KMS-encrypted"
  }
}

run "github_release_role" {
  command = apply

  assert {
    condition = jsondecode(aws_iam_role.github_release.assume_role_policy).Statement[0].Condition.StringLike["token.actions.githubusercontent.com:sub"] == [
      "repo:Yelethe1st/aegis:ref:refs/heads/main",
      "repo:Yelethe1st/aegis:ref:refs/tags/v*",
    ]
    error_message = "only main and v* tags of this repository may assume the release role"
  }
  assert {
    condition     = jsondecode(aws_iam_role.github_release.assume_role_policy).Statement[0].Condition.StringEquals["token.actions.githubusercontent.com:aud"] == "sts.amazonaws.com"
    error_message = "the role must require the STS audience"
  }
  assert {
    condition     = jsondecode(aws_iam_role_policy.github_release_ecr.policy).Statement[1].Resource == [for r in aws_ecr_repository.release : r.arn]
    error_message = "push permissions must be limited to the release repositories"
  }
}

run "budget" {
  command = apply

  assert {
    condition     = aws_budgets_budget.monthly.limit_amount == "150.00" && aws_budgets_budget.monthly.time_unit == "MONTHLY"
    error_message = "the monthly budget is the given limit"
  }
  assert {
    condition     = length(aws_budgets_budget.monthly.notification) == 2
    error_message = "the budget alerts on actual and forecast spend"
  }
}

run "rejects_open_api_endpoint" {
  command = plan
  variables {
    public_access_cidrs = ["0.0.0.0/0"]
  }
  expect_failures = [var.public_access_cidrs]
}

run "rejects_missing_admin" {
  command = plan
  variables {
    cluster_admin_principal_arns = []
  }
  expect_failures = [var.cluster_admin_principal_arns]
}

run "rejects_dev_environment" {
  command = plan
  variables {
    environment = "dev"
  }
  expect_failures = [var.environment]
}

run "rejects_single_node" {
  command = plan
  variables {
    node_count = { min = 1, desired = 1, max = 1 }
  }
  expect_failures = [var.node_count]
}

run "rejects_zero_budget" {
  command = plan
  variables {
    budget_limit_usd = 0
  }
  expect_failures = [var.budget_limit_usd]
}

run "tenant_secrets" {
  command = apply

  assert {
    condition     = toset(keys(aws_iam_role.tenant_secrets)) == toset(["team-payments", "team-orders"])
    error_message = "every tenant needs its own secret role"
  }
  assert {
    condition = alltrue([for t, r in aws_iam_role.tenant_secrets :
    jsondecode(r.assume_role_policy).Statement[0].Condition.StringEquals["aws:RequestTag/esoNamespace"] == t])
    error_message = "a tenant's secret role must require a session tagged with that tenant's namespace"
  }
  assert {
    condition = alltrue([for t, p in aws_iam_role_policy.tenant_secrets :
    jsondecode(p.policy).Statement[0].Resource == "arn:aws:secretsmanager:eu-west-2:123456789012:secret:${t}/*"])
    error_message = "a tenant's secret role must read only the tenant's own prefix"
  }
  assert {
    condition     = aws_eks_pod_identity_association.external_secrets.namespace == "external-secrets" && aws_eks_pod_identity_association.external_secrets.service_account == "external-secrets"
    error_message = "the operator's Pod Identity must be bound to its own ServiceAccount"
  }
  assert {
    condition     = jsondecode(aws_iam_role_policy.external_secrets.policy).Statement[0].Action == ["sts:AssumeRole", "sts:TagSession"]
    error_message = "the operator's own identity may only assume the tenant roles"
  }
}

run "rejects_bad_tenant_name" {
  command = plan
  variables {
    tenants = ["Team_Payments"]
  }
  expect_failures = [var.tenants]
}
