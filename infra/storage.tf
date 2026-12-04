# One bucket for the EDI files, the timeline events and the application bundle.
resource "aws_s3_bucket" "lab" {
  bucket = "${local.project}-${local.account_id}"

  # `make destroy` must also work with EDI files in the bucket.
  force_destroy = true
}

resource "aws_s3_bucket_public_access_block" "lab" {
  bucket = aws_s3_bucket.lab.id

  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_server_side_encryption_configuration" "lab" {
  bucket = aws_s3_bucket.lab.id

  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}

# What the instance downloads at first boot.
resource "aws_s3_object" "bundle" {
  bucket      = aws_s3_bucket.lab.id
  key         = local.bundle_key
  source      = local.bundle_path
  source_hash = fileexists(local.bundle_path) ? filemd5(local.bundle_path) : null
}
