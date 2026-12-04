# Temporal EDI Cloud Lab

A didactic, cloud-only lab that exchanges X12 850 (purchase order) and 855
(purchase order acknowledgment) documents between a Go retailer and a Java
supplier, orchestrated by [Temporal](https://temporal.io) on AWS.

It creates real AWS resources that can cost money. Read [How to run](#how-to-run),
[Costs](#costs) and [Cleanup](#cleanup) before the first `make up`.

## Architecture

```mermaid
flowchart LR
  Dev["Developer machine"] -->|"SSM port forwarding"| Panel
  Dev -->|"SSM port forwarding"| WebUI["Temporal Web UI"]
  subgraph EC2["One EC2 instance, Docker Compose"]
    Panel["Panel (Go)"]
    WebUI
    Temporal["Temporal dev server"]
    Retailer["Retailer worker (Go)"]
    Supplier["Supplier worker (Java) with simulated ERP"]
  end
  Panel -->|"new order, decision"| Temporal
  Temporal --- Retailer
  Temporal --- Supplier
  Retailer -->|"850"| S3[("S3 bucket")]
  Supplier -->|"855"| S3
  Panel -->|"view, resend, broken file"| S3
  S3 -->|"object created"| SQS["SQS queue"]
  SQS --> Lambda["Router Lambda (Go, in the VPC)"]
  SQS -->|"after 5 receives"| DLQ["Dead-letter queue"]
  Panel -->|"peek"| DLQ
  Lambda -->|"start or signal"| Temporal
```

### Flow of one order

1. The panel starts a retailer workflow, which writes the 850 to
   `to-supplier/<instanceId>/<po>-850.x12` and waits for the 855.
2. S3 notifies SQS, and the router Lambda starts the supplier workflow.
3. The supplier validates the order, reserves stock in a simulated ERP and waits
   for a decision from the panel. A failed validation or a refused reservation is
   rejected at once, without a decision.
4. The supplier writes the 855 to `to-retailer/<instanceId>/<po>-855.x12`.
5. The same S3, SQS and Lambda path signals the retailer workflow, which ends in
   one outcome.

| Outcome | When |
|---------|------|
| `confirmed` | The 855 accepts the order unchanged |
| `rejected` | The 855 rejects the order |
| `needs review` | The 855 changes the order or carries an unknown code |
| `cancelled without response` | No 855 arrives before the retailer deadline |

| Timer | Default | Effect |
|-------|---------|--------|
| Retailer reminder | 5 minutes | A `REMINDER` alert in the panel |
| Supplier decision deadline | 8 minutes | The reservation is released and a rejecting 855 is written |
| Retailer response deadline | 10 minutes | The order is `cancelled without response` |

There is no database. Every component writes its timeline entries as JSON objects
under `events/<instanceId>/`, and the panel builds its page from them. The X12
documents are a small 004010 subset with exactly one order line.

### Temporal for a Camunda developer

| Temporal | Closest Camunda idea |
|----------|----------------------|
| Workflow function | Process definition, written as code |
| Workflow execution, with the order number in its id | Process instance with a business key |
| Activity | Service task; technical errors are retried, and no incident is raised |
| Worker polling a task queue | External task worker |
| Signal | Message correlated to a running instance |
| Timer next to a signal wait | Timer boundary event on a receive task |
| Selector | Event-based gateway |
| Workflow id reuse rejected | Unique business key, also after the instance ended |
| History replay | No persisted variables: the code is run again, so it must be deterministic |

### Network and security

The instance sits in a public subnet only to reach the internet. No inbound rule
admits the internet; the only inbound rule lets the router Lambda reach Temporal
on port 7233. There is no SSH key, and the panel and the Web UI are reached
through SSM port forwarding. The Lambda runs in a private subnet and reaches S3
through a gateway endpoint. There is no NAT gateway or load balancer. The
instance uses an IAM role, so no access key is stored on it.

### Layout

| Path | Content |
|------|---------|
| `apps/retailer` | Retailer worker (Go) |
| `apps/supplier` | Supplier worker (Java 25, Maven) |
| `apps/panel` | Web panel (Go, one HTML page) |
| `apps/lambda` | Router Lambda (Go) |
| `internal` | Go code shared by the applications |
| `deploy` | Docker Compose file of the instance |
| `infra` | Terraform configuration |
| `scripts` | Scripts behind the `make` targets, IAM scripts and policies |
| `testdata` | Sample documents shared by the Go and Java tests |

## How to run

### Prerequisites

The scripts are written for Linux (GNU `bash` and `tar`). macOS ships older and
different tools, so expect to install GNU versions there.

- Go 1.25 or later, with the automatic toolchain download enabled (the default)
- JDK 25 and Maven 3.6.3 or later
- Terraform 1.9 or later
- AWS CLI v2
- `make`, `git`, `zip`, `jq` and `python3`
- Docker, for `make secrets` (some tests are skipped without it)
- The AWS Session Manager plugin, for `make panel`

A command that misses a required tool exits with an error that names it.

### Install the Session Manager plugin

Debian or Ubuntu, x86_64:

```bash
curl "https://s3.amazonaws.com/session-manager-downloads/plugin/latest/ubuntu_64bit/session-manager-plugin.deb" -o session-manager-plugin.deb
sudo dpkg -i session-manager-plugin.deb
```

Fedora, RHEL or another RPM-based Linux, x86_64:

```bash
sudo dnf install -y https://s3.amazonaws.com/session-manager-downloads/plugin/latest/linux_64bit/session-manager-plugin.rpm
```

macOS (use `mac` instead of `mac_arm64` on an Intel machine):

```bash
curl "https://s3.amazonaws.com/session-manager-downloads/plugin/latest/mac_arm64/session-manager-plugin.pkg" -o session-manager-plugin.pkg
sudo installer -pkg session-manager-plugin.pkg -target /
sudo ln -s /usr/local/sessionmanagerplugin/bin/session-manager-plugin /usr/local/bin/session-manager-plugin
```

Check it with `session-manager-plugin --version`. Other systems are covered by
the AWS documentation, "Install the Session Manager plugin for the AWS CLI".

### Test offline

```bash
make test
```

The tests run offline: they use no AWS credentials and call no AWS API. The first
run downloads the Go toolchain, the Go and Maven dependencies and the Terraform
provider.

### Review, then authorize

Nothing touches AWS until you run these steps yourself, in this order.

1. **Review** the IAM policies in `scripts/iam/`, the scripts
   `scripts/iam-create.sh` and `scripts/iam-remove.sh`, and the Terraform files
   in `infra/`.
2. **Create the lab user**, with administrator credentials:

   ```bash
   AWS_PROFILE=your-admin-profile bash scripts/iam-create.sh
   ```

   It asks you to type a confirmation, creates a least-privilege user with a
   permissions boundary and stores its access key in the local AWS CLI profile
   `lab`. It never prints the secret key.
3. **Deploy**:

   ```bash
   make up
   ```

   It builds the applications, checks that the instance type is eligible for the
   free plan, runs Terraform (which shows its plan and asks before it creates
   anything) and waits up to 15 minutes for the instance to report that it is
   ready. The default type is `t3.small`. If it is not eligible or 2 GiB is not
   enough, use `TF_VAR_instance_type=c7i-flex.large make up`.
4. **Open the lab**:

   ```bash
   make panel
   ```

   While it runs, the panel is at <http://localhost:8080> and the Temporal Web UI
   at <http://localhost:8233>. Ctrl+C closes both sessions.

The instance terminates itself 4 hours after boot. Run `make up` again to get a
new one.

### Demo script

The simulated ERP knows these products. It lives in the memory of the supplier
worker, so reservations of accepted orders add up until that worker restarts.

| SKU | Stock | Behavior |
|-----|-------|----------|
| `WIDGET-1` | 100 | Normal |
| `GADGET-2` | 10 | Normal, easy to exceed |
| `BLOCKED-9` | 50 | The ERP refuses the reservation |
| `FLAKY-7` | 50 | A technical error on the first two attempts of each order, then success |

| Try | Do | Expect |
|-----|----|--------|
| Happy path | Send 850 for 5 `WIDGET-1`, then Accept | `confirmed` |
| Rejection | Send an order, then Reject | `rejected`, reservation released |
| Change | Send 5 `WIDGET-1`, Accept with changes, quantity 3 | `needs review` |
| Automatic rejection | Send 11 `GADGET-2`, quantity 0, an unknown SKU or `BLOCKED-9` | `rejected` without a decision |
| Retries | Send `FLAKY-7`; look at the activity in the Web UI | The order still reaches the decision |
| No decision | Send an order and wait | Reminder after 5 minutes, `rejected` after 8 |
| Duplicate | Select an applied 850 or 855 and Resend same file | A duplicate entry, no second effect |
| Unusable message | Send broken file | `DEAD-LETTERED` after about 3 minutes |

An order of quantity 1 cannot be accepted with changes.

### Configure the timers

| Terraform variable | Default (seconds) |
|--------------------|-------------------|
| `retailer_response_deadline_seconds` | 600 |
| `retailer_reminder_after_seconds` | 300 |
| `supplier_decision_deadline_seconds` | 480 |
| `panel_refresh_seconds` | 3 |

Set them with `TF_VAR_<name>` on `make up`. The reminder must come before the
retailer deadline. A changed value **replaces the instance**, and so does a later
`make up` without it, which returns to the default.

### Produce `cancelled without response`

With the default timers the supplier always answers first: its decision deadline
(8 minutes) rejects the order before the retailer deadline (10 minutes). Make the
retailer deadline shorter than the supplier's:

```bash
TF_VAR_retailer_response_deadline_seconds=120 TF_VAR_retailer_reminder_after_seconds=60 make up
```

This replaces the instance. Then run `make panel`, send an order and make no
decision: the reminder shows after 1 minute and the order is
`cancelled without response` after 2. The rejecting 855 that the supplier writes
at 8 minutes is ignored and does not change the outcome.

### Dead-letter queue and recovery

A message that cannot be processed is delivered **5 times, 30 seconds apart**, and
then moved to the dead-letter queue, after about 3 minutes in total (the spacing
can be slightly longer). Unusable messages are, for example, a broken X12 file or
an 855 for an unknown purchase order. They start and signal no workflow, and the
other messages of the same batch are processed normally. The panel marks the file
as dead-lettered. It only looks at the queue and never deletes from it.

A valid file can also end there, for example when Temporal was unreachable for
those 3 minutes. **Recover it by resending**: select the file in the panel and use
Resend same file, which writes identical content to the same key and so sends a
new notification. The old message stays in the dead-letter queue, and the mark in
the panel stays too; follow the timeline to see the new delivery. Resending a
broken file only dead-letters it again.

Repeated deliveries are harmless: an 850 delivered again starts nothing, and an
855 for an order that has already ended is consumed and ignored.

### What is lost when the instance is replaced

A replaced instance (after self-termination, or after a code or setting change)
starts empty. **Temporal history and the simulated ERP state are lost**: orders in
progress do not continue. EDI files written earlier remain in the bucket, but the
panel lists and resends only the files of the current instance, and the guarantee
against duplicates covers only those.

### Queued notifications from an earlier instance

Notifications that are still in the queue when the instance changes are outside
that guarantee:

| Left-over notification | What happens |
|------------------------|--------------|
| 850, delivered once the new instance answers | It may start a supplier workflow on the new instance, which shows on the Supplier side. The 855 it produces is for an order the new retailer does not know, so it is dead-lettered. |
| 855 | The order is unknown to the new instance, so it is dead-lettered. The panel does not show it, because the file belongs to the earlier instance. |
| Either one, delivered while no instance exists | The delivery fails and the message is dead-lettered. |

### Before the first push

```bash
make secrets
```

It scans the content and the whole git history with gitleaks (through Docker) for
keys, tokens, email addresses and AWS account ids, and exits non-zero on any
finding. Email addresses in commit metadata are not findings.

A scanner cannot recognize credit data, so also **check manually** that no file
and no commit holds information about your AWS credits, such as balances, billing
screenshots or promotional codes. `git log --all -p` shows everything that a push
would publish.

## Costs

All figures are **estimates** in US dollars for `us-east-1`, written in December
2026 without a bill to compare with. Verify them against the current AWS pricing
pages before you rely on them. The free plan period of the account that this lab
was written for ends about 7 weeks from the start of December 2026, that is,
around late January 2027. Check the exact date and the remaining credits in the
AWS Billing console.

| Resource | Estimated price | Estimate for this lab |
|----------|-----------------|-----------------------|
| EC2 `t3.small` | 0.021 per hour | 0.08 per 4-hour session (`c7i-flex.large`: about 0.085 per hour, 0.34 per session) |
| Public IPv4 address | 0.005 per hour | 0.02 per session |
| EBS gp3 root volume, 16 GiB | 0.08 per GB-month | Under 0.01 per session; deleted with the instance |
| S3 storage and requests | 0.023 per GB-month; 0.005 per 1,000 PUT or LIST; 0.0004 per 1,000 GET | A few cents per session; most of it is the open panel listing the bucket every 3 seconds |
| SQS | 1 million requests per month free, then about 0.40 per million | 0 expected. Lambda polls the queue even when idle: about 650,000 requests per month with five pollers, as long as the lab is deployed |
| Lambda | 0.20 per million requests; 0.0000166667 per GB-second | About 0: a few short runs at 256 MB, within the monthly free allowance |
| CloudWatch Logs | 0.50 per GB ingested; 0.03 per GB-month stored | About 0; kept for 7 days |
| VPC, internet gateway, S3 gateway endpoint, SSM port forwarding | No charge | 0 |

A 4-hour session on `t3.small` comes to roughly 0.20. The instance and its public
address stop costing when it terminates. The bucket, the queues (with their idle
polling) and the logs stay until `make destroy`. The instance runs with standard
CPU credits, so there are no surplus CPU charges.

## Cleanup

The instance terminates itself 4 hours after boot, but **self-termination leaves
all other resources in place** (bucket, queues, Lambda, network, roles) until you
remove them. Clean up in this order.

1. Remove the lab, including the files in the bucket and the messages in the
   queues:

   ```bash
   make destroy
   ```

   Terraform lists what it removes and asks first. AWS can take a long time to
   release the network interfaces of a Lambda in a VPC, so this step can be slow
   or fail once. Run it again if it does.
2. Confirm that nothing is left:

   ```bash
   make check
   ```

   It only reads. It passes when no lab resource remains, lists every leftover
   otherwise, and also fails when a query fails.
3. Remove the IAM user, its access keys, its policies, the permissions boundary
   and the local `lab` profile, with administrator credentials:

   ```bash
   AWS_PROFILE=your-admin-profile bash scripts/iam-remove.sh
   ```

   It refuses while lab roles still exist, verifies its own result and is safe to
   run again. `make check` needs the `lab` profile, so run it before this step.
4. **Left-over state file**: Terraform keeps its state locally in `infra/`
   (`terraform.tfstate` and its backup). Do not delete it before `make destroy`
   has succeeded, because Terraform then no longer knows what it created. After a
   clean `make check` you may delete it. It is ignored by git and can hold account
   details, so never publish it.
