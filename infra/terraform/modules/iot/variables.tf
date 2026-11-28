variable "name" {
  description = "Prefix for resource names"
  type        = string
}

variable "thing_name" {
  description = "The Pi's IoT thing; its topic is finance/<thing_name>/events"
  type        = string
  default     = "finance-pi"
}

variable "device_csr" {
  description = "PEM certificate request made on the device (its key stays there); empty = no certificate yet"
  type        = string
  default     = ""
}

variable "image_digest" {
  description = "sha256:... digest of the cloud-ingest image in the repository; empty = no function or rule yet"
  type        = string
  default     = ""
}

variable "table_name" {
  description = "Ledger table (modules/data)"
  type        = string
}

variable "table_arn" {
  description = "Ledger table ARN (modules/data)"
  type        = string
}

variable "alerts_topic_arn" {
  description = "SNS topic the dead-letter alarm notifies (modules/security-baseline)"
  type        = string
}

variable "github_repo" {
  description = "The repo as GitHub's OIDC subject names it: owner@owner_id/name@repo_id"
  type        = string
}

variable "github_oidc_provider_arn" {
  description = "The account's GitHub Actions OIDC provider (modules/github)"
  type        = string
}
