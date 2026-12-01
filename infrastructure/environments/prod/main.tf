# The prod environment (ADR 0010): the EKS cluster that syncs
# gitops/environments/prod. Settings live in terraform.tfvars (copy
# terraform.tfvars.example); see infrastructure/README.md.
module "platform" {
  source = "../../modules/platform"

  environment                  = "prod"
  public_access_cidrs          = var.public_access_cidrs
  cluster_admin_principal_arns = var.cluster_admin_principal_arns
  budget_limit_usd             = var.budget_limit_usd
  budget_alert_emails          = var.budget_alert_emails
  create_github_oidc_provider  = var.create_github_oidc_provider
}
