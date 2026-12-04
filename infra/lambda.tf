# The router: turns S3 notifications into Temporal workflow starts and signals.

# Created here so that `make destroy` removes it with everything else.
resource "aws_cloudwatch_log_group" "router" {
  name              = "/aws/lambda/${local.function_name}"
  retention_in_days = 7
}

resource "aws_lambda_function" "router" {
  function_name = local.function_name
  role          = aws_iam_role.router.arn

  filename         = local.lambda_path
  source_code_hash = fileexists(local.lambda_path) ? filebase64sha256(local.lambda_path) : null

  runtime       = "provided.al2023"
  handler       = "bootstrap"
  architectures = ["x86_64"]
  memory_size   = 256
  timeout       = 20

  vpc_config {
    subnet_ids         = [aws_subnet.private.id]
    security_group_ids = [aws_security_group.router.id]
  }

  environment {
    variables = {
      LAB_BUCKET       = aws_s3_bucket.lab.bucket
      TEMPORAL_ADDRESS = "${local.instance_private_ip}:${local.temporal_port}"
    }
  }

  # On destroy the function goes first, while its permissions and network rules
  # still exist.
  depends_on = [
    aws_cloudwatch_log_group.router,
    aws_iam_role_policy.router,
    aws_route_table_association.private,
    aws_vpc_security_group_egress_rule.router_to_s3,
    aws_vpc_security_group_egress_rule.router_to_temporal,
  ]
}

# Lambda polls the queue and reports failures per message: only the failed ones
# are delivered again.
resource "aws_lambda_event_source_mapping" "inbound" {
  event_source_arn        = aws_sqs_queue.inbound.arn
  function_name           = aws_lambda_function.router.arn
  batch_size              = 5
  function_response_types = ["ReportBatchItemFailures"]

  depends_on = [aws_iam_role_policy.router]
}
