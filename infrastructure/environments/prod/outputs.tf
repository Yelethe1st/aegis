output "cluster_name" {
  description = "aws eks update-kubeconfig --name <this>"
  value       = module.platform.cluster_name
}

output "ecr_repository_urls" {
  description = "Release repositories."
  value       = module.platform.ecr_repository_urls
}

output "github_release_role_arn" {
  description = "Role for the release workflows."
  value       = module.platform.github_release_role_arn
}

output "tenant_secret_role_arns" {
  description = "Role each tenant's SecretStore assumes; set in config/secrets/eks."
  value       = module.platform.tenant_secret_role_arns
}
