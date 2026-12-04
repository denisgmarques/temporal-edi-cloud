output "bucket_name" {
  description = "Bucket of the EDI files, events and boot status."
  value       = aws_s3_bucket.lab.bucket
}

output "instance_id" {
  description = "The lab instance."
  value       = aws_instance.lab.id
}

output "inbound_queue_url" {
  description = "Queue of the S3 notifications."
  value       = aws_sqs_queue.inbound.url
}

output "dead_letter_queue_url" {
  description = "Queue of the unusable messages."
  value       = aws_sqs_queue.dead_letter.url
}
