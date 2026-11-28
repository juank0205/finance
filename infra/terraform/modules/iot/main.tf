# The Pi's way into AWS: an IoT Core thing with its own X.509 certificate, allowed to publish to one
# topic only, and a topic rule that invokes cloud-ingest for every message.
#
#   Pi uploader --HTTPS + device cert--> IoT Core topic --rule--> cloud-ingest Lambda --> DynamoDB
#                                                           \--(rule or Lambda failure)--> dead-letter queue
#
# The device key never leaves the device: Terraform registers a certificate for the CSR it is given
# (device_csr), so neither the key nor anything secret is in the state. The rule invokes the function
# asynchronously; Lambda retries a failed message twice and then moves it to the dead-letter queue,
# whose alarm emails the security-alerts address.
#
# Cost: IoT Core has no always-free tier. Publishing over HTTPS keeps no connection open (no
# connectivity minutes); messages are about $1.20 and rule runs about $0.18 per million, so a few
# hundred payments a month cost a fraction of a cent. Lambda, SQS and the alarm stay inside their
# always-free allowances; ECR storage for the ~6 MB image is about $0.001/month.
#
# The first deploy is two steps, like cloud-api: apply (repository, queue, thing, policy and, once
# device_csr is set, the certificate), push the image, then apply again with image_digest set to
# create the function and the rule. After that CI deploys every change on main (the deploy role at
# the end) and Terraform no longer tracks the image.

data "aws_partition" "current" {}
data "aws_caller_identity" "current" {}
data "aws_region" "current" {}

data "aws_iot_endpoint" "data" {
  endpoint_type = "iot:Data-ATS"
}

locals {
  partition     = data.aws_partition.current.partition
  account       = data.aws_caller_identity.current.account_id
  region        = data.aws_region.current.region
  function_name = "${var.name}-cloud-ingest"
  function_arn  = "arn:${local.partition}:lambda:${local.region}:${local.account}:function:${local.function_name}"
  topic         = "finance/${var.thing_name}/events"
  deploy        = var.image_digest != ""
}

# --- Device identity ------------------------------------------------------------------------------

resource "aws_iot_thing" "pi" {
  name = var.thing_name
}

# Publish to the Pi's own topic, nothing else: no subscribing, no other topics, no shadows or jobs.
# The HTTPS publish API needs no iot:Connect.
data "aws_iam_policy_document" "device" {
  statement {
    actions   = ["iot:Publish"]
    resources = ["arn:${local.partition}:iot:${local.region}:${local.account}:topic/${local.topic}"]
  }
}

resource "aws_iot_policy" "device" {
  name   = "${var.name}-pi-publish"
  policy = data.aws_iam_policy_document.device.json
}

resource "aws_iot_certificate" "pi" {
  count  = var.device_csr != "" ? 1 : 0
  csr    = var.device_csr
  active = true
}

resource "aws_iot_policy_attachment" "pi" {
  count  = var.device_csr != "" ? 1 : 0
  policy = aws_iot_policy.device.name
  target = aws_iot_certificate.pi[0].arn
}

resource "aws_iot_thing_principal_attachment" "pi" {
  count     = var.device_csr != "" ? 1 : 0
  thing     = aws_iot_thing.pi.name
  principal = aws_iot_certificate.pi[0].arn
}

# --- Dead-letter queue ----------------------------------------------------------------------------

resource "aws_sqs_queue" "dlq" {
  name                      = "${var.name}-ingest-dlq"
  message_retention_seconds = 1209600 # 14 days, the maximum
  sqs_managed_sse_enabled   = true
}

resource "aws_cloudwatch_metric_alarm" "dlq" {
  alarm_name          = "${var.name}-ingest-dlq-not-empty"
  alarm_description   = "An upload from the Pi could not be booked; it is waiting in ${aws_sqs_queue.dlq.name}."
  namespace           = "AWS/SQS"
  metric_name         = "ApproximateNumberOfMessagesVisible"
  dimensions          = { QueueName = aws_sqs_queue.dlq.name }
  statistic           = "Maximum"
  period              = 300
  evaluation_periods  = 1
  threshold           = 0
  comparison_operator = "GreaterThanThreshold"
  treat_missing_data  = "notBreaching"
  alarm_actions       = [var.alerts_topic_arn]
}

# --- Image repository -----------------------------------------------------------------------------

resource "aws_ecr_repository" "cloud_ingest" {
  name                 = "${var.name}/cloud-ingest"
  image_tag_mutability = "IMMUTABLE"
  image_scanning_configuration {
    scan_on_push = true # basic scanning, free
  }
}

resource "aws_ecr_lifecycle_policy" "cloud_ingest" {
  repository = aws_ecr_repository.cloud_ingest.name
  policy = jsonencode({
    rules = [{
      rulePriority = 1
      description  = "Keep the last 3 images (current + rollbacks)"
      selection = {
        tagStatus   = "any"
        countType   = "imageCountMoreThan"
        countNumber = 3
      }
      action = { type = "expire" }
    }]
  })
}

# --- Function -------------------------------------------------------------------------------------

resource "aws_cloudwatch_log_group" "cloud_ingest" {
  name              = "/aws/lambda/${local.function_name}"
  retention_in_days = 30
}

data "aws_iam_policy_document" "lambda_trust" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["lambda.amazonaws.com"]
    }
  }
}

resource "aws_iam_role" "cloud_ingest" {
  name               = local.function_name
  assume_role_policy = data.aws_iam_policy_document.lambda_trust.json
}

# Read accounts, categories and earlier entries; add entries and review items. No delete, no scan.
data "aws_iam_policy_document" "cloud_ingest" {
  statement {
    sid       = "Ledger"
    actions   = ["dynamodb:GetItem", "dynamodb:PutItem", "dynamodb:Query"]
    resources = [var.table_arn, "${var.table_arn}/index/*"]
  }
  statement {
    sid       = "Logs"
    actions   = ["logs:CreateLogStream", "logs:PutLogEvents"]
    resources = ["${aws_cloudwatch_log_group.cloud_ingest.arn}:*"]
  }
  statement {
    sid       = "DeadLetter" # the on-failure destination below sends with the function's role
    actions   = ["sqs:SendMessage"]
    resources = [aws_sqs_queue.dlq.arn]
  }
}

resource "aws_iam_role_policy" "cloud_ingest" {
  role   = aws_iam_role.cloud_ingest.id
  policy = data.aws_iam_policy_document.cloud_ingest.json
}

resource "aws_lambda_function" "cloud_ingest" {
  count         = local.deploy ? 1 : 0
  function_name = local.function_name
  role          = aws_iam_role.cloud_ingest.arn
  package_type  = "Image"
  image_uri     = "${aws_ecr_repository.cloud_ingest.repository_url}@${var.image_digest}"
  architectures = ["arm64"]
  memory_size   = 128
  timeout       = 30 # an exchange-rate lookup plus a few DynamoDB calls

  environment {
    variables = {
      FINANCE_TABLE = var.table_name
    }
  }

  logging_config {
    log_format = "Text"
    log_group  = aws_cloudwatch_log_group.cloud_ingest.name
  }

  depends_on = [aws_iam_role_policy.cloud_ingest]

  # Like cloud-api: image_digest picks the first image; later deploys move the function themselves.
  lifecycle {
    ignore_changes = [image_uri]
  }
}

resource "aws_lambda_function_event_invoke_config" "cloud_ingest" {
  count                        = local.deploy ? 1 : 0
  function_name                = aws_lambda_function.cloud_ingest[0].function_name
  maximum_retry_attempts       = 2
  maximum_event_age_in_seconds = 21600 # 6 hours
  destination_config {
    on_failure {
      destination = aws_sqs_queue.dlq.arn
    }
  }
}

# --- Topic rule -----------------------------------------------------------------------------------

resource "aws_iot_topic_rule" "ingest" {
  count       = local.deploy ? 1 : 0
  name        = "${replace(var.name, "-", "_")}_ingest" # rule names allow letters, digits, _
  description = "Every message from the Pi to cloud-ingest"
  enabled     = true
  sql         = "SELECT * FROM '${local.topic}'"
  sql_version = "2016-03-23"

  lambda {
    function_arn = aws_lambda_function.cloud_ingest[0].arn
  }

  # When the rule cannot invoke the function at all (throttled, missing), the message goes to the
  # dead-letter queue too.
  error_action {
    sqs {
      queue_url  = aws_sqs_queue.dlq.url
      role_arn   = aws_iam_role.rule_errors.arn
      use_base64 = false
    }
  }
}

resource "aws_lambda_permission" "iot" {
  count          = local.deploy ? 1 : 0
  statement_id   = "AllowIotRule"
  action         = "lambda:InvokeFunction"
  function_name  = aws_lambda_function.cloud_ingest[0].function_name
  principal      = "iot.amazonaws.com"
  source_arn     = aws_iot_topic_rule.ingest[0].arn
  source_account = local.account
}

data "aws_iam_policy_document" "iot_trust" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["iot.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "aws:SourceAccount"
      values   = [local.account]
    }
  }
}

resource "aws_iam_role" "rule_errors" {
  name               = "${var.name}-iot-rule-errors"
  assume_role_policy = data.aws_iam_policy_document.iot_trust.json
}

resource "aws_iam_role_policy" "rule_errors" {
  role = aws_iam_role.rule_errors.id
  policy = jsonencode({
    Version   = "2012-10-17"
    Statement = [{ Effect = "Allow", Action = "sqs:SendMessage", Resource = aws_sqs_queue.dlq.arn }]
  })
}

# --- Deploy role for GitHub Actions ---------------------------------------------------------------

data "aws_iam_policy_document" "deploy_trust" {
  statement {
    actions = ["sts:AssumeRoleWithWebIdentity"]
    principals {
      type        = "Federated"
      identifiers = [var.github_oidc_provider_arn]
    }
    condition {
      test     = "StringEquals"
      variable = "token.actions.githubusercontent.com:aud"
      values   = ["sts.amazonaws.com"]
    }
    # Only workflows running on main may deploy; pull requests and other branches may not.
    condition {
      test     = "StringEquals"
      variable = "token.actions.githubusercontent.com:sub"
      values   = ["repo:${var.github_repo}:ref:refs/heads/main"]
    }
  }
}

resource "aws_iam_role" "deploy" {
  name                 = "${var.name}-github-deploy-ingest"
  assume_role_policy   = data.aws_iam_policy_document.deploy_trust.json
  max_session_duration = 3600
}

# Push to this one repository, move this one function to a new image and invoke it for the smoke
# test (a message it refuses, so nothing is written). It cannot change the function's role,
# settings, rule or queue, and cannot touch the table.
data "aws_iam_policy_document" "deploy" {
  statement {
    sid       = "EcrLogin"
    actions   = ["ecr:GetAuthorizationToken"]
    resources = ["*"] # the action has no resource-level permissions
  }
  statement {
    sid = "PushImage"
    actions = [
      "ecr:BatchCheckLayerAvailability",
      "ecr:InitiateLayerUpload",
      "ecr:UploadLayerPart",
      "ecr:CompleteLayerUpload",
      "ecr:PutImage",
      "ecr:DescribeImages",
      # Lambda pulls the image with the caller's permissions when the code is updated.
      "ecr:BatchGetImage",
      "ecr:GetDownloadUrlForLayer",
    ]
    resources = [aws_ecr_repository.cloud_ingest.arn]
  }
  statement {
    sid = "UpdateFunction"
    actions = [
      "lambda:UpdateFunctionCode",
      "lambda:GetFunction",
      "lambda:GetFunctionConfiguration",
      "lambda:InvokeFunction",
    ]
    resources = [local.function_arn]
  }
}

resource "aws_iam_role_policy" "deploy" {
  name   = "deploy-cloud-ingest"
  role   = aws_iam_role.deploy.id
  policy = data.aws_iam_policy_document.deploy.json
}
