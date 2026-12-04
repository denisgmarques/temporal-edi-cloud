# The lab is always deployed to us-east-1 with the CLI profile "lab", which
# scripts/iam-create.sh configures. State is local: there is no backend block.
provider "aws" {
  region  = "us-east-1"
  profile = "lab"

  # Every resource that supports tags gets the project tag. The IAM policies of
  # the lab user and `make check` rely on it.
  default_tags {
    tags = {
      Project = local.project
    }
  }
}

data "aws_caller_identity" "current" {}

locals {
  # Name prefix of every resource, and value of the Project tag.
  project = "temporal-edi-cloud"

  # The account id is resolved at run time only and never written to a file.
  account_id = data.aws_caller_identity.current.account_id

  # Created by scripts/iam-create.sh. The lab user may only create roles that
  # carry this permissions boundary.
  permissions_boundary_arn = "arn:aws:iam::${local.account_id}:policy/${local.project}-boundary"

  availability_zone = "us-east-1a"

  # Fixed, so that the Lambda finds Temporal again after the instance is replaced.
  instance_private_ip = "10.20.1.10"
  temporal_port       = 7233

  function_name = "${local.project}-router"

  # Built by scripts/build.sh. Every function that reads them is guarded with
  # fileexists, so that `terraform validate` works before the first build.
  bundle_path = "${path.module}/../dist/bundle.tar.gz"
  lambda_path = "${path.module}/../dist/lambda.zip"
  bundle_key  = "deploy/bundle.tar.gz"
}
