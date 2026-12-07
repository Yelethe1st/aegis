output "cluster_name" {
  description = "EKS cluster name, for aws eks update-kubeconfig."
  value       = module.eks.cluster_name
}

output "cluster_endpoint" {
  description = "EKS API endpoint."
  value       = module.eks.cluster_endpoint
}

output "vpc_id" {
  description = "VPC ID."
  value       = module.vpc.vpc_id
}

output "private_subnet_ids" {
  description = "Private subnets, where the nodes run."
  value       = module.vpc.private_subnets
}

output "ecr_repository_urls" {
  description = "Release repository URLs by name."
  value       = { for k, r in aws_ecr_repository.release : k => r.repository_url }
}

output "github_release_role_arn" {
  description = "Role for the release workflows (aws-actions/configure-aws-credentials role-to-assume)."
  value       = aws_iam_role.github_release.arn
}

output "tenant_secret_role_arns" {
  description = "Role each tenant's SecretStore assumes (config/secrets/eks), by tenant."
  value       = { for t, r in aws_iam_role.tenant_secrets : t => r.arn }
}
