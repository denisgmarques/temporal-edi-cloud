# The single EC2 instance: Temporal, both workers and the panel run on it with
# Docker Compose. It terminates itself 4 hours after boot.

# Latest Amazon Linux 2023 image, from the public parameter that AWS maintains.
data "aws_ssm_parameter" "al2023" {
  name = "/aws/service/ami-amazon-linux-latest/al2023-ami-kernel-default-x86_64"
}

resource "aws_instance" "lab" {
  ami                  = data.aws_ssm_parameter.al2023.insecure_value
  instance_type        = var.instance_type
  subnet_id            = aws_subnet.public.id
  private_ip           = local.instance_private_ip
  iam_instance_profile = aws_iam_instance_profile.instance.name

  vpc_security_group_ids = [aws_security_group.instance.id]

  # For outbound traffic only (SSM, packages, images): no inbound rule admits the
  # internet. There is no key pair and no SSH.
  associate_public_ip_address = true

  # Shutting down from inside, as the boot timer does, removes the instance.
  instance_initiated_shutdown_behavior = "terminate"

  user_data = templatefile("${path.module}/templates/user_data.sh.tftpl", {
    aws_region                         = "us-east-1"
    bucket                             = aws_s3_bucket.lab.bucket
    dlq_url                            = aws_sqs_queue.dead_letter.url
    bundle_key                         = aws_s3_object.bundle.key
    bundle_sha256                      = fileexists(local.bundle_path) ? filesha256(local.bundle_path) : ""
    retailer_response_deadline_seconds = var.retailer_response_deadline_seconds
    retailer_reminder_after_seconds    = var.retailer_reminder_after_seconds
    supplier_decision_deadline_seconds = var.supplier_decision_deadline_seconds
    panel_refresh_seconds              = var.panel_refresh_seconds
  })
  # User data runs at first boot only: a new bundle or setting needs a new instance.
  user_data_replace_on_change = true

  # IMDSv2 only. A hop limit of 2 lets the containers use the instance role, so
  # that no access key is ever stored on the instance.
  metadata_options {
    http_endpoint               = "enabled"
    http_tokens                 = "required"
    http_put_response_hop_limit = 2
  }

  # No surplus CPU charges. Only burstable (t*) types have CPU credits.
  dynamic "credit_specification" {
    for_each = startswith(var.instance_type, "t") ? ["standard"] : []
    content {
      cpu_credits = credit_specification.value
    }
  }

  root_block_device {
    volume_type           = "gp3"
    volume_size           = 16
    delete_on_termination = true

    tags = {
      Name    = local.project
      Project = local.project
    }
  }

  tags = { Name = local.project }

  lifecycle {
    # A newer image alone must not replace a running lab.
    ignore_changes = [ami]
  }

  # The first boot needs the bundle, its permissions, the network and the
  # notifications to be in place.
  depends_on = [
    aws_s3_object.bundle,
    aws_s3_bucket_notification.edi,
    aws_iam_role_policy.instance,
    aws_route.public_internet,
    aws_route_table_association.public,
    aws_vpc_security_group_egress_rule.instance_outbound,
  ]
}
