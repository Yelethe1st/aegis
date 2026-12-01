output "state_bucket" {
  description = "Use as bucket in environments/<env>/backend.hcl."
  value       = aws_s3_bucket.state.id
}

output "state_kms_key_arn" {
  description = "Use as kms_key_id in environments/<env>/backend.hcl."
  value       = aws_kms_key.state.arn
}
