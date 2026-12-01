# The AWS foundations of one Aegis environment (ADR 0010, ADR 0011): a VPC,
# an EKS cluster with a managed node group, ECR repositories, a GitHub
# Actions role that may push to them, and a monthly cost budget.
#
# The VPC and cluster use the community terraform-aws-modules, configured to
# the EKS Best Practices Guide. Their security-relevant defaults are relied on
# and pinned by the module version: secrets encrypted with a module-created
# KMS key, IMDSv2 required with a hop limit of 1 on nodes, and the api, audit
# and authenticator control plane logs enabled.

data "aws_availability_zones" "available" {
  state = "available"
  filter {
    name   = "opt-in-status"
    values = ["opt-in-not-required"]
  }
}

locals {
  cluster_name = "${var.name}-${var.environment}"
  azs          = slice(data.aws_availability_zones.available.names, 0, 3)
  tags = merge(var.tags, {
    "aegis.platform/environment" = var.environment
  })
}

module "vpc" {
  source  = "terraform-aws-modules/vpc/aws"
  version = "6.8.0"

  name = local.cluster_name
  cidr = var.vpc_cidr
  azs  = local.azs

  # Nodes and Pods live in private subnets; public subnets hold only NAT
  # gateways and internet-facing load balancers.
  private_subnets = [for i in range(3) : cidrsubnet(var.vpc_cidr, 4, i)]
  public_subnets  = [for i in range(3) : cidrsubnet(var.vpc_cidr, 8, 48 + i)]

  enable_nat_gateway     = true
  single_nat_gateway     = var.single_nat_gateway
  one_nat_gateway_per_az = !var.single_nat_gateway
  enable_dns_hostnames   = true

  map_public_ip_on_launch       = false
  manage_default_security_group = true # strips all rules from the default group

  enable_flow_log                                 = true
  create_flow_log_cloudwatch_log_group            = true
  create_flow_log_cloudwatch_iam_role             = true
  flow_log_max_aggregation_interval               = 60
  flow_log_cloudwatch_log_group_retention_in_days = var.flow_log_retention_days

  # Subnet discovery for the AWS Load Balancer Controller.
  public_subnet_tags  = { "kubernetes.io/role/elb" = "1" }
  private_subnet_tags = { "kubernetes.io/role/internal-elb" = "1" }

  tags = local.tags
}

# Accepted Trivy findings, with reasons (ADR 0011):
# - AVD-AWS-0040: the public API endpoint is limited to public_access_cidrs,
#   whose validation rejects 0.0.0.0/0. A private-only endpoint would need a
#   VPN or bastion, which an environment created per test run does not justify.
# - AVD-AWS-0104: nodes need egress through the NAT gateway to pull images
#   from GHCR and reach Sigstore for signature verification.
#trivy:ignore:AVD-AWS-0040
#trivy:ignore:AVD-AWS-0104
module "eks" {
  source  = "terraform-aws-modules/eks/aws"
  version = "21.30.2"

  name               = local.cluster_name
  kubernetes_version = var.kubernetes_version

  vpc_id     = module.vpc.vpc_id
  subnet_ids = module.vpc.private_subnets

  # Nodes reach the API privately; people reach it publicly only from the
  # listed addresses.
  endpoint_private_access      = true
  endpoint_public_access       = true
  endpoint_public_access_cidrs = var.public_access_cidrs

  # Access entries only (no aws-auth ConfigMap), and no implicit admin for
  # whoever runs Terraform.
  authentication_mode                      = "API"
  enable_cluster_creator_admin_permissions = false
  access_entries = {
    for i, arn in var.cluster_admin_principal_arns : "admin-${i}" => {
      principal_arn = arn
      policy_associations = {
        admin = {
          policy_arn   = "arn:aws:eks::aws:cluster-access-policy/AmazonEKSClusterAdminPolicy"
          access_scope = { type = "cluster" }
        }
      }
    }
  }

  cloudwatch_log_group_retention_in_days = var.flow_log_retention_days
  deletion_protection                    = !var.allow_destroy

  addons = {
    # The VPC CNI enforces Kubernetes NetworkPolicy (the tenants' isolation
    # policies), which Calico does in the Kind lab.
    vpc-cni = {
      before_compute       = true
      configuration_values = jsonencode({ enableNetworkPolicy = "true" })
    }
    eks-pod-identity-agent = { before_compute = true }
    kube-proxy             = {}
    coredns                = {}
  }

  eks_managed_node_groups = {
    default = {
      ami_type       = var.node_ami_type
      instance_types = var.node_instance_types
      capacity_type  = var.node_capacity_type
      min_size       = var.node_count.min
      desired_size   = var.node_count.desired
      max_size       = var.node_count.max
    }
  }

  tags = local.tags
}
