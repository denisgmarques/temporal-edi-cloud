# A small VPC without NAT gateway, load balancer or interface endpoint. The
# instance sits in the public subnet, only to reach the internet; the router
# Lambda sits in the private subnet, which has no default route.
resource "aws_vpc" "lab" {
  cidr_block           = "10.20.0.0/16"
  enable_dns_support   = true
  enable_dns_hostnames = true

  tags = { Name = local.project }
}

resource "aws_subnet" "public" {
  vpc_id            = aws_vpc.lab.id
  cidr_block        = "10.20.1.0/24"
  availability_zone = local.availability_zone

  tags = { Name = "${local.project}-public" }
}

resource "aws_subnet" "private" {
  vpc_id            = aws_vpc.lab.id
  cidr_block        = "10.20.2.0/24"
  availability_zone = local.availability_zone

  tags = { Name = "${local.project}-private" }
}

resource "aws_internet_gateway" "lab" {
  vpc_id = aws_vpc.lab.id

  tags = { Name = local.project }
}

resource "aws_route_table" "public" {
  vpc_id = aws_vpc.lab.id

  tags = { Name = "${local.project}-public" }
}

resource "aws_route" "public_internet" {
  route_table_id         = aws_route_table.public.id
  destination_cidr_block = "0.0.0.0/0"
  gateway_id             = aws_internet_gateway.lab.id
}

resource "aws_route_table_association" "public" {
  subnet_id      = aws_subnet.public.id
  route_table_id = aws_route_table.public.id
}

resource "aws_route_table" "private" {
  vpc_id = aws_vpc.lab.id

  tags = { Name = "${local.project}-private" }
}

resource "aws_route_table_association" "private" {
  subnet_id      = aws_subnet.private.id
  route_table_id = aws_route_table.private.id
}

# The gateway endpoint is free of charge and lets the Lambda reach S3 without a
# route to the internet.
resource "aws_vpc_endpoint" "s3" {
  vpc_id            = aws_vpc.lab.id
  service_name      = "com.amazonaws.us-east-1.s3"
  vpc_endpoint_type = "Gateway"
  route_table_ids   = [aws_route_table.private.id]

  tags = { Name = "${local.project}-s3" }
}

# --- security groups ----------------------------------------------------------
# Nothing on the internet can connect to the lab: the only inbound rule admits
# the router Lambda to Temporal. The panel and the Web UI are reached through SSM
# port forwarding, which needs no inbound rule.

resource "aws_security_group" "instance" {
  name        = "${local.project}-instance"
  description = "Lab instance"
  vpc_id      = aws_vpc.lab.id

  tags = { Name = "${local.project}-instance" }
}

resource "aws_security_group" "router" {
  name        = "${local.project}-router"
  description = "Router Lambda"
  vpc_id      = aws_vpc.lab.id

  tags = { Name = "${local.project}-router" }

  # On destroy this group is deleted before the role policy. Lambda needs the
  # policy to release its network interfaces, which block the deletion.
  depends_on = [aws_iam_role_policy.router]
}

resource "aws_vpc_security_group_ingress_rule" "temporal_from_router" {
  security_group_id            = aws_security_group.instance.id
  description                  = "Temporal frontend, from the router Lambda only"
  referenced_security_group_id = aws_security_group.router.id
  ip_protocol                  = "tcp"
  from_port                    = local.temporal_port
  to_port                      = local.temporal_port
}

# Outbound for SSM, S3, SQS, packages and container images.
resource "aws_vpc_security_group_egress_rule" "instance_outbound" {
  security_group_id = aws_security_group.instance.id
  description       = "All outbound traffic"
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "-1"
}

resource "aws_vpc_security_group_egress_rule" "router_to_temporal" {
  security_group_id            = aws_security_group.router.id
  description                  = "Temporal frontend on the lab instance"
  referenced_security_group_id = aws_security_group.instance.id
  ip_protocol                  = "tcp"
  from_port                    = local.temporal_port
  to_port                      = local.temporal_port
}

resource "aws_vpc_security_group_egress_rule" "router_to_s3" {
  security_group_id = aws_security_group.router.id
  description       = "S3 through the gateway endpoint"
  prefix_list_id    = aws_vpc_endpoint.s3.prefix_list_id
  ip_protocol       = "tcp"
  from_port         = 443
  to_port           = 443
}
