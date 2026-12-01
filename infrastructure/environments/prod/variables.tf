variable "region" {
  description = "AWS region."
  type        = string
}

variable "public_access_cidrs" {
  description = "CIDRs allowed to reach the EKS API (validated by the platform module)."
  type        = list(string)
}

variable "cluster_admin_principal_arns" {
  description = "IAM roles or users given cluster admin through access entries."
  type        = list(string)
}

variable "budget_limit_usd" {
  description = "Monthly cost budget, in USD."
  type        = number
}

variable "budget_alert_emails" {
  description = "Budget alert recipients."
  type        = list(string)
}

variable "create_github_oidc_provider" {
  description = "False if the account already has a GitHub Actions OIDC provider."
  type        = bool
  default     = true
}
