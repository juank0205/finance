output "endpoint" {
  description = "IOT_ENDPOINT for the Pi's uploader"
  value       = data.aws_iot_endpoint.data.endpoint_address
}

output "topic" {
  description = "IOT_TOPIC for the Pi's uploader"
  value       = local.topic
}

output "device_certificate_pem" {
  description = "The device certificate, for edge/secrets/iot-device.crt; null until device_csr is set"
  value       = one(aws_iot_certificate.pi[*].certificate_pem)
  sensitive   = true # the provider marks it so; it is a public certificate, read it with -raw
}

output "repository_url" {
  description = "Where to push the cloud-ingest image"
  value       = aws_ecr_repository.cloud_ingest.repository_url
}

output "dead_letter_queue" {
  value = aws_sqs_queue.dlq.url
}

output "deploy_role_arn" {
  description = "GitHub variable AWS_INGEST_DEPLOY_ROLE_ARN"
  value       = aws_iam_role.deploy.arn
}
