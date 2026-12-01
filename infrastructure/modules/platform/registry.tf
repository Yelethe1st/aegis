# ECR repositories for the controller and tenant releases. Every tag is
# immutable, so a digest a cluster admitted cannot be replaced under the same
# tag. Releases to ECR therefore push only immutable tags (sha-<commit>,
# v<version> and their -<arch> variants), never the moving main tag GHCR
# carries; clusters deploy by digest either way.

resource "aws_ecr_repository" "release" {
  for_each = toset(var.ecr_repositories)

  name                 = each.value
  image_tag_mutability = "IMMUTABLE"

  image_scanning_configuration {
    scan_on_push = true
  }

  encryption_configuration {
    encryption_type = "KMS"
  }

  force_delete = var.allow_destroy
  tags         = local.tags
}

resource "aws_ecr_lifecycle_policy" "release" {
  for_each   = aws_ecr_repository.release
  repository = each.value.name
  policy = jsonencode({
    rules = [{
      rulePriority = 1
      description  = "Expire untagged images (superseded platform manifests) after 14 days"
      selection = {
        tagStatus   = "untagged"
        countType   = "sinceImagePushed"
        countUnit   = "days"
        countNumber = 14
      }
      action = { type = "expire" }
    }]
  })
}
