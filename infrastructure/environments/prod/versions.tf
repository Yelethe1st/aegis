terraform {
  required_version = ">= 1.17.0, < 2.0.0"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.73.0" # roots pin exactly; the lock file records hashes
    }
  }

  # Partial configuration: bucket, region and kms_key_id come from
  # backend.hcl (copy backend.hcl.example), so no account-specific value is
  # committed. S3 native locking; no DynamoDB table.
  backend "s3" {
    key          = "aegis/prod/terraform.tfstate"
    encrypt      = true
    use_lockfile = true
  }
}

provider "aws" {
  region = var.region
  default_tags {
    tags = { project = "aegis", environment = "prod", "managed-by" = "terraform" }
  }
}
