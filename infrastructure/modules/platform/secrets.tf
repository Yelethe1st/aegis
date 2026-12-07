# Tenant secrets from AWS Secrets Manager (ADR 0016), following the External
# Secrets Operator's "managed SecretStore per namespace" pattern:
# - the operator runs with its own EKS Pod Identity, which may do nothing but
#   assume the tenants' secret roles;
# - each tenant's SecretStore (config/secrets/eks) names its tenant's role,
#   and the operator assumes it with sessionTagsPolicy Simple, which tags the
#   session with the ExternalSecret's namespace (esoNamespace);
# - a tenant's role trusts only the operator, only for a session tagged with
#   that tenant's namespace, and reads only secrets named <tenant>/*.

locals {
  external_secrets_namespace       = "external-secrets"
  external_secrets_service_account = "external-secrets"
}

data "aws_region" "current" {}

resource "aws_iam_role" "external_secrets" {
  name        = "${local.cluster_name}-external-secrets"
  description = "The External Secrets Operator's Pod Identity: assumes the tenants' secret roles."
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "pods.eks.amazonaws.com" }
      Action    = ["sts:AssumeRole", "sts:TagSession"]
    }]
  })
  tags = local.tags
}

resource "aws_iam_role_policy" "external_secrets" {
  name = "assume-tenant-secret-roles"
  role = aws_iam_role.external_secrets.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["sts:AssumeRole", "sts:TagSession"]
      Resource = [for r in aws_iam_role.tenant_secrets : r.arn]
    }]
  })
}

resource "aws_eks_pod_identity_association" "external_secrets" {
  cluster_name    = module.eks.cluster_name
  namespace       = local.external_secrets_namespace
  service_account = local.external_secrets_service_account
  role_arn        = aws_iam_role.external_secrets.arn
  tags            = local.tags
}

resource "aws_iam_role" "tenant_secrets" {
  for_each    = toset(var.tenants)
  name        = "${local.cluster_name}-secrets-${each.key}"
  description = "Reads ${each.key}'s secrets (${each.key}/*) for its SecretStore."
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { AWS = aws_iam_role.external_secrets.arn }
      Action    = ["sts:AssumeRole", "sts:TagSession"]
      # The operator tags every session with the namespace of the
      # ExternalSecret it serves: another tenant's ExternalSecret, even one
      # naming this role, cannot assume it.
      Condition = { StringEquals = { "aws:RequestTag/esoNamespace" = each.key } }
    }]
  })
  max_session_duration = 3600
  tags                 = merge(local.tags, { "aegis.platform/tenant" = each.key })
}

resource "aws_iam_role_policy" "tenant_secrets" {
  for_each = aws_iam_role.tenant_secrets
  name     = "read-tenant-secrets"
  role     = each.value.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect = "Allow"
      Action = ["secretsmanager:GetSecretValue", "secretsmanager:DescribeSecret"]
      # Secrets Manager appends a random suffix to every secret's ARN.
      Resource = "arn:${data.aws_partition.current.partition}:secretsmanager:${data.aws_region.current.region}:${data.aws_caller_identity.current.account_id}:secret:${each.key}/*"
    }]
  })
}
