variable "name" {
  description = "Name prefix for every resource (cluster, VPC, roles)."
  type        = string
  default     = "aegis"

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{1,20}$", var.name))
    error_message = "name must be 2-21 lowercase letters, digits or hyphens, starting with a letter."
  }
}

variable "environment" {
  description = "Environment name, as in gitops/environments (ADR 0010)."
  type        = string

  validation {
    condition     = contains(["staging", "prod"], var.environment)
    error_message = "environment must be staging or prod; dev is the Kind lab."
  }
}

variable "kubernetes_version" {
  description = "EKS Kubernetes minor version."
  type        = string
  default     = "1.35"

  validation {
    condition     = can(regex("^1\\.[0-9]+$", var.kubernetes_version))
    error_message = "kubernetes_version must be a minor version such as 1.35."
  }
}

variable "vpc_cidr" {
  description = "VPC CIDR. Split into three public and three private subnets, one pair per availability zone."
  type        = string
  default     = "10.40.0.0/16"

  validation {
    condition     = can(cidrnetmask(var.vpc_cidr)) && tonumber(split("/", var.vpc_cidr)[1]) <= 20
    error_message = "vpc_cidr must be a valid CIDR of /20 or larger."
  }
}

variable "single_nat_gateway" {
  description = "One NAT gateway for the whole VPC (cheaper) instead of one per availability zone (survives a zone outage)."
  type        = bool
  default     = true
}

variable "flow_log_retention_days" {
  description = "Retention of VPC flow logs and EKS control plane logs in CloudWatch."
  type        = number
  default     = 30
}

variable "public_access_cidrs" {
  description = "CIDRs allowed to reach the public EKS API endpoint, such as the maintainer's address. Never 0.0.0.0/0."
  type        = list(string)

  validation {
    condition     = length(var.public_access_cidrs) > 0 && alltrue([for c in var.public_access_cidrs : can(cidrnetmask(c))])
    error_message = "public_access_cidrs must list at least one valid CIDR."
  }

  validation {
    condition     = !anytrue([for c in var.public_access_cidrs : endswith(c, "/0")])
    error_message = "public_access_cidrs must not open the API endpoint to the whole internet."
  }
}

variable "cluster_admin_principal_arns" {
  description = "IAM role or user ARNs granted cluster admin through EKS access entries. The identity that runs Terraform gets no implicit access."
  type        = list(string)

  validation {
    condition = length(var.cluster_admin_principal_arns) > 0 && alltrue([
      for a in var.cluster_admin_principal_arns : can(regex("^arn:aws[a-z-]*:iam::[0-9]{12}:(role|user)/.+$", a))
    ])
    error_message = "cluster_admin_principal_arns must list at least one IAM role or user ARN."
  }
}

variable "node_instance_types" {
  description = "Managed node group instance types. Graviton (arm64) by default: Aegis images are multi-platform."
  type        = list(string)
  default     = ["t4g.large"]
}

variable "node_ami_type" {
  description = "Managed node group AMI type; must match the instance types' architecture."
  type        = string
  default     = "AL2023_ARM_64_STANDARD"
}

variable "node_capacity_type" {
  description = "ON_DEMAND or SPOT."
  type        = string
  default     = "ON_DEMAND"

  validation {
    condition     = contains(["ON_DEMAND", "SPOT"], var.node_capacity_type)
    error_message = "node_capacity_type must be ON_DEMAND or SPOT."
  }
}

variable "node_count" {
  description = "Minimum, desired and maximum size of the node group."
  type = object({
    min     = number
    desired = number
    max     = number
  })
  default = { min = 2, desired = 2, max = 3 }

  validation {
    condition     = var.node_count.min >= 2 && var.node_count.min <= var.node_count.desired && var.node_count.desired <= var.node_count.max
    error_message = "node_count needs min >= 2 (the controller runs two replicas) and min <= desired <= max."
  }
}

variable "ecr_repositories" {
  description = "ECR repositories for the controller and the tenant releases."
  type        = list(string)
  default     = ["aegis-controller", "aegis-payments-hello", "aegis-orders-hello"]
}

variable "github_repository" {
  description = "owner/name of the repository whose release workflows may push to ECR."
  type        = string
  default     = "Yelethe1st/aegis"

  validation {
    condition     = can(regex("^[A-Za-z0-9-]+/[A-Za-z0-9._-]+$", var.github_repository))
    error_message = "github_repository must be owner/name."
  }
}

variable "create_github_oidc_provider" {
  description = "Create the account's GitHub Actions OIDC provider. An account has at most one; set false if it already exists."
  type        = bool
  default     = true
}

variable "budget_limit_usd" {
  description = "Monthly cost budget for the account, in USD."
  type        = number

  validation {
    condition     = var.budget_limit_usd > 0
    error_message = "budget_limit_usd must be positive."
  }
}

variable "budget_alert_emails" {
  description = "Addresses notified at 80% of actual and 100% of forecast monthly spend."
  type        = list(string)

  validation {
    condition     = length(var.budget_alert_emails) > 0 && alltrue([for e in var.budget_alert_emails : can(regex("^[^@\\s]+@[^@\\s]+\\.[^@\\s]+$", e))])
    error_message = "budget_alert_emails must list at least one email address."
  }
}

variable "allow_destroy" {
  description = "Let terraform destroy remove the cluster and non-empty ECR repositories. True while the environment is created for test runs and torn down afterwards."
  type        = bool
  default     = true
}

variable "tags" {
  description = "Extra tags for every resource."
  type        = map(string)
  default     = {}
}

variable "tenants" {
  description = "Tenant namespaces, each with a role that reads its own secrets (<tenant>/*) from Secrets Manager. Must match config/tenants."
  type        = list(string)
  default     = ["team-payments", "team-orders"]

  validation {
    condition     = length(var.tenants) > 0 && alltrue([for t in var.tenants : can(regex("^[a-z0-9]([-a-z0-9]*[a-z0-9])?$", t)) && length(t) <= 40])
    error_message = "tenants must be DNS labels of at most 40 characters (the role name adds the cluster name)."
  }
}
