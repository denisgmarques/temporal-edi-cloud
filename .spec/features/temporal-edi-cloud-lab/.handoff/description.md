# Temporal EDI cloud lab (confirmed by developer)

All project content (code, docs, UI, spec) is in English. Greenfield monorepo; unrelated to any previous lab.

Goal: didactic, simple, cloud-only lab. The developer is a senior Java/Camunda engineer, new to Temporal, Go and X12. Avoid unnecessary abstraction.

## Confirmed acceptance criteria
1. Monorepo: apps/retailer (Go), apps/supplier (Java 25, Maven), apps/panel (Go, one HTML page, no frontend framework), apps/lambda (Go), infra (Terraform), scripts, Makefile, README.
2. Retailer workflow: creates a purchase order, writes an X12 850 to S3, waits for the 855 via Signal with deadline; outcomes confirmed / rejected / needs review / cancelled without response (with a reminder alert before cancelling).
3. Supplier workflow: started from an incoming 850, validates, reserves in a simulated ERP, waits for accept/reject from the panel with deadline, writes the 855 to S3.
4. S3 -> SQS (with DLQ) -> Lambda (Go, inside the VPC) starts the supplier workflow or signals the retailer workflow; duplicate deliveries are idempotent; unusable messages end in the DLQ.
5. One EC2 instance with Docker Compose: Temporal dev server + Web UI, both workers, panel. Nothing runs locally for the lab itself.
6. Panel: retailer side and supplier side, buttons to send an 850, accept, reject, send a broken file, resend the same file; timeline of what happens; view EDI files; auto refresh; link to Temporal Web UI.
7. No inbound ports open to the internet; panel and Web UI reached through SSM port forwarding.
8. make up / panel / destroy / check (leftover resources); EC2 terminates itself after 4 hours; every resource tagged.
9. Scripts that create a least-privilege IAM user (with permissions boundary) as CLI profile "lab", and remove user, keys and policies afterwards; secrets never printed. The user running the removal is an administrator.
10. Safe for a public GitHub repo: no keys, account id, emails or credit data; state and tfvars ignored; secret scan of content and history before first push.
11. Automated tests run without AWS (Temporal test environments, in-memory fakes); terraform validate passes.
12. README: architecture, how to run, costs, cleanup.

## Environment facts
Region us-east-1. AWS free plan account (limited credits, ends in about 7 weeks): no EKS, NAT Gateway, load balancer, RDS or Transfer Family; check allowed instance types. Available locally: terraform, aws CLI v2, Docker, Go 1.25.5 (auto toolchain), JDK 25, Maven 3.6.3. SSM session manager plugin availability unknown.
No email alerting (alerts show in the panel).
Implementation and planning must never create AWS resources; terraform apply and IAM scripts are run only after the developer reviews and authorizes.
