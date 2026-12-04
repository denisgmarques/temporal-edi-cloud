# S3 -> SQS -> router Lambda. A message that keeps failing is received 5 times,
# 30 seconds apart, and then moved to the dead-letter queue.
resource "aws_sqs_queue" "dead_letter" {
  name = "${local.project}-dlq"
}

resource "aws_sqs_queue" "inbound" {
  name                       = "${local.project}-inbound"
  visibility_timeout_seconds = 30

  redrive_policy = jsonencode({
    deadLetterTargetArn = aws_sqs_queue.dead_letter.arn
    maxReceiveCount     = 5
  })
}

# Only the lab bucket may send to the queue.
resource "aws_sqs_queue_policy" "inbound" {
  queue_url = aws_sqs_queue.inbound.id

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "LabBucketNotifications"
      Effect    = "Allow"
      Principal = { Service = "s3.amazonaws.com" }
      Action    = "sqs:SendMessage"
      Resource  = aws_sqs_queue.inbound.arn
      Condition = {
        ArnEquals = { "aws:SourceArn" = aws_s3_bucket.lab.arn }
      }
    }]
  })
}

# Only the two EDI prefixes notify: events/ and deploy/ never reach the queue.
resource "aws_s3_bucket_notification" "edi" {
  bucket = aws_s3_bucket.lab.id

  queue {
    id            = "purchase-orders"
    queue_arn     = aws_sqs_queue.inbound.arn
    events        = ["s3:ObjectCreated:*"]
    filter_prefix = "to-supplier/"
  }

  queue {
    id            = "acknowledgments"
    queue_arn     = aws_sqs_queue.inbound.arn
    events        = ["s3:ObjectCreated:*"]
    filter_prefix = "to-retailer/"
  }

  # S3 checks that it may send to the queue when the notification is configured.
  depends_on = [aws_sqs_queue_policy.inbound]
}
