# The two roles of the lab. Both carry the permissions boundary and have inline
# policies only. No user and no access key is created here.

# --- instance -----------------------------------------------------------------
resource "aws_iam_role" "instance" {
  name                 = "${local.project}-instance"
  permissions_boundary = local.permissions_boundary_arn

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "ec2.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_iam_role_policy" "instance" {
  name = "${local.project}-instance"
  role = aws_iam_role.instance.id

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        # What the SSM agent needs for port forwarding sessions.
        Sid    = "SessionManagerAgent"
        Effect = "Allow"
        Action = [
          "ssm:UpdateInstanceInformation",
          "ssm:ListAssociations",
          "ssm:ListInstanceAssociations",
          "ssmmessages:CreateControlChannel",
          "ssmmessages:CreateDataChannel",
          "ssmmessages:OpenControlChannel",
          "ssmmessages:OpenDataChannel",
          "ec2messages:AcknowledgeMessage",
          "ec2messages:DeleteMessage",
          "ec2messages:FailMessage",
          "ec2messages:GetEndpoint",
          "ec2messages:GetMessages",
          "ec2messages:SendReply",
        ]
        Resource = "*"
      },
      {
        # Also makes S3 answer "no such key" instead of "access denied".
        Sid      = "ListLabBucket"
        Effect   = "Allow"
        Action   = "s3:ListBucket"
        Resource = aws_s3_bucket.lab.arn
      },
      {
        Sid    = "ReadLabObjects"
        Effect = "Allow"
        Action = "s3:GetObject"
        Resource = [
          "${aws_s3_bucket.lab.arn}/to-supplier/*",
          "${aws_s3_bucket.lab.arn}/to-retailer/*",
          "${aws_s3_bucket.lab.arn}/events/*",
          "${aws_s3_bucket.lab.arn}/${local.bundle_key}",
        ]
      },
      {
        Sid    = "WriteLabObjects"
        Effect = "Allow"
        Action = "s3:PutObject"
        Resource = [
          "${aws_s3_bucket.lab.arn}/to-supplier/*",
          "${aws_s3_bucket.lab.arn}/to-retailer/*",
          "${aws_s3_bucket.lab.arn}/events/*",
          "${aws_s3_bucket.lab.arn}/deploy/status/*",
        ]
      },
      {
        # The panel only looks at the dead letters: it cannot delete them.
        Sid      = "PeekDeadLetters"
        Effect   = "Allow"
        Action   = "sqs:ReceiveMessage"
        Resource = aws_sqs_queue.dead_letter.arn
      },
    ]
  })
}

resource "aws_iam_instance_profile" "instance" {
  name = "${local.project}-instance"
  role = aws_iam_role.instance.name
}

# --- router Lambda ------------------------------------------------------------
resource "aws_iam_role" "router" {
  name                 = local.function_name
  permissions_boundary = local.permissions_boundary_arn

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "lambda.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_iam_role_policy" "router" {
  name = local.function_name
  role = aws_iam_role.router.id

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Sid    = "ConsumeInboundQueue"
        Effect = "Allow"
        Action = [
          "sqs:ReceiveMessage",
          "sqs:DeleteMessage",
          "sqs:GetQueueAttributes",
        ]
        Resource = aws_sqs_queue.inbound.arn
      },
      {
        Sid    = "ReadEdiFiles"
        Effect = "Allow"
        Action = "s3:GetObject"
        Resource = [
          "${aws_s3_bucket.lab.arn}/to-supplier/*",
          "${aws_s3_bucket.lab.arn}/to-retailer/*",
        ]
      },
      {
        Sid      = "WriteEvents"
        Effect   = "Allow"
        Action   = "s3:PutObject"
        Resource = "${aws_s3_bucket.lab.arn}/events/*"
      },
      {
        # The log group itself is a Terraform resource: the role cannot create one.
        Sid    = "WriteLogs"
        Effect = "Allow"
        Action = [
          "logs:CreateLogStream",
          "logs:PutLogEvents",
        ]
        Resource = "${aws_cloudwatch_log_group.router.arn}:*"
      },
      {
        # Network interfaces of a Lambda in a VPC. These actions cannot be
        # limited to resources known in advance.
        Sid    = "VpcNetworkInterfaces"
        Effect = "Allow"
        Action = [
          "ec2:CreateNetworkInterface",
          "ec2:DescribeNetworkInterfaces",
          "ec2:DescribeSubnets",
          "ec2:DeleteNetworkInterface",
          "ec2:AssignPrivateIpAddresses",
          "ec2:UnassignPrivateIpAddresses",
        ]
        Resource = "*"
      },
    ]
  })
}
