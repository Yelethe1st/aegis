terraform {
  required_version = ">= 1.17.0, < 2.0.0"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.73.0" # roots pin exactly; the lock file records hashes
    }
  }
}

provider "aws" {
  region = var.region
  default_tags {
    tags = { project = "aegis", "managed-by" = "terraform", component = "terraform-state" }
  }
}
