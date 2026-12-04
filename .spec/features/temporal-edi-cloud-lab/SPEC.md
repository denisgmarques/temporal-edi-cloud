# SPEC: temporal-edi-cloud-lab

## Metadata
- Source: developer description via /plan
- Service: temporal-edi-cloud (greenfield monorepo)
- Tier: complete
- Version: 1.2
- Architecture references: missing (accepted by developer); no repository architecture rule is cited in this SPEC.

## Context
A didactic, cloud-only lab that exchanges X12 EDI documents (850 purchase order, 855 purchase order acknowledgment) between a retailer and a supplier, orchestrated by Temporal. The developer is a senior Java/Camunda engineer who is new to Temporal, Go and X12, so simplicity and readability take priority and unnecessary abstraction is to be avoided. The lab is unrelated to any previous lab.

The repository is greenfield: it contains only `.spec/` (checked by listing the repository root). All project content (code, documentation, UI, specification) is in English.

Environment facts:
- AWS region `us-east-1`.
- AWS free plan account with limited credits that ends in about 7 weeks from the description date. EKS, NAT Gateway, load balancers, RDS and Transfer Family are not to be used. Allowed instance types have to be checked.
- Available locally: Terraform, AWS CLI v2, Docker, Go 1.25.5 (automatic toolchain), JDK 25, Maven 3.6.3.
- The SSM Session Manager plugin was not found on the development machine's `PATH` when this SPEC was written.
- There is no email alerting; alerts appear in the panel.
- Implementation and planning create no AWS resources. `terraform apply` and the IAM scripts run only after the developer reviews and authorizes them.

## AS IS — Estado atual

_AS IS not applicable — greenfield feature._

## TO BE — Estado proposto

```mermaid
flowchart LR
  Dev["Developer (new)"] -->|"make targets (new)"| NEW_Ops["Makefile, scripts, Terraform (new)"]
  NEW_Ops -->|"provisions, destroys, checks (new)"| NEW_Cloud["Tagged AWS resources (new)"]
  Dev -->|"SSM port forwarding (new)"| NEW_Panel["Panel, Go (new)"]
  Dev -->|"SSM port forwarding (new)"| NEW_WebUI["Temporal Web UI (new)"]
  subgraph NEW_EC2["EC2 instance with Docker Compose (new)"]
    NEW_Panel
    NEW_WebUI
    NEW_Temporal["Temporal dev server (new)"]
    NEW_Retailer["Retailer worker, Go (new)"]
    NEW_Supplier["Supplier worker, Java 25, with in-memory simulated ERP (new)"]
  end
  NEW_Panel -->|"create order, accept, accept with changes, reject (new)"| NEW_Temporal
  NEW_Temporal -->|"retailer tasks (new)"| NEW_Retailer
  NEW_Temporal -->|"supplier tasks (new)"| NEW_Supplier
  NEW_Retailer -->|"writes 850 (new)"| NEW_S3[("S3 EDI bucket (new)")]
  NEW_Supplier -->|"writes 855 (new)"| NEW_S3
  NEW_Panel -->|"views files, sends broken or repeated file (new)"| NEW_S3
  NEW_S3 -->|"object created (new)"| NEW_SQS["SQS queue (new)"]
  NEW_SQS -->|"batch (new)"| NEW_Lambda["Router Lambda in VPC, Go (new)"]
  NEW_SQS -->|"exhausted receives (new)"| NEW_DLQ["Dead-letter queue (new)"]
  NEW_Lambda -->|"start supplier or signal retailer (new)"| NEW_Temporal
```

Every element is new. Makefile, scripts and Terraform realize RF-17 to RF-24, CT-06 and CT-07; the EC2 instance and its access paths realize RF-15, RF-16, RF-20 and CT-05; the panel realizes UI-01 to UI-09; the Temporal server, workers and simulated ERP realize RF-02 to RF-10, RF-31, CT-01 and CT-04; S3, SQS, the dead-letter queue and the Lambda realize RF-11 to RF-14, CT-02 and CT-03.

## Scope
- **In**: monorepo with retailer worker (Go), supplier worker (Java 25, Maven), panel (Go, single HTML page), router Lambda (Go), Terraform infrastructure, scripts, Makefile and README; X12 850 and 855 exchange; one EC2 instance running Temporal dev server, Web UI, both workers and panel; S3, SQS, DLQ and Lambda integration; IAM bootstrap and removal scripts; cost and cleanup safeguards; public-repository hygiene; automated tests without AWS.
- **Out**: EKS, NAT Gateway, load balancers, RDS, Transfer Family; email or other out-of-panel alerting; frontend frameworks; a real ERP; EDI transaction sets other than 850 and 855; running the lab itself on the developer's machine; creation of AWS resources during planning or implementation; reuse of any previous lab; non-English content.

## RIGID (Non-Negotiable)

### Functional Requirements

#### Repository
- RF-01 [Ubiquitous]: The repository shall be a monorepo containing `apps/retailer` (Go), `apps/supplier` (Java 25, Maven), `apps/panel` (Go, one HTML page, no frontend framework), `apps/lambda` (Go), `infra` (Terraform), `scripts`, a `Makefile` and a `README` (all paths new).
  - AC: All listed paths exist; `apps/supplier` builds with Maven targeting Java 25; the three Go applications build; the panel contains exactly one HTML page and declares no frontend framework dependency.

#### Retailer workflow
- RF-02 [Event-Driven]: When a purchase order is requested, the retailer workflow shall create the purchase order and write it as an X12 850 document to S3.
  - AC: One request results in one retailer workflow and one 850 object in S3 carrying that order's purchase order number. Purchase order numbers are unique across EC2 instances: an order created on a recreated instance never reuses a number issued on an earlier one.
- RF-03 [State-Driven]: While the 850 is unanswered, the retailer workflow shall wait for the 855 as a Temporal Signal, bounded by a deadline.
  - AC: A Signal delivered before the deadline ends the wait and determines the outcome; without a Signal, the wait ends at the deadline. The deadline defaults to 10 minutes and is configurable.
- RF-04 [Event-Driven]: When an 855 is received, the retailer workflow shall end in exactly one of the outcomes `confirmed`, `rejected` or `needs review`.
  - AC: An 855 accepting the order unchanged yields `confirmed`; an 855 rejecting the order yields `rejected`; an 855 carrying any change to the order, or an unknown acknowledgment code, yields `needs review`; the outcome is visible in the panel timeline. In the running lab, `needs review` is produced by the supplier's "accept with changes" action (UI-03).
- RF-05 [State-Driven]: While no 855 has been received and the reminder point has been reached, the retailer workflow shall raise a reminder alert that is shown in the panel, before any cancellation.
  - AC: In a time-skipping test with no 855, exactly one reminder alert is recorded, strictly before the cancellation; when the 855 arrives before the reminder point, no reminder alert is recorded. The reminder point defaults to 5 minutes and is configurable.
- RF-06 [Unwanted]: If the deadline expires without an 855, then the retailer workflow shall end with the outcome `cancelled without response`.
  - AC: In a time-skipping test with no 855, the workflow completes with `cancelled without response`; an 855 arriving afterwards does not change that outcome. With default timers the supplier decision expiry (RF-08) answers before this deadline, so this outcome is not expected in the normal live flow; it stays reachable in the running lab (for example through configured timers or an unavailable supplier worker), and the README documents how to produce it.

#### Supplier workflow
- RF-07 [Event-Driven]: When an incoming 850 is routed to the supplier, the supplier workflow shall start, validate the order and reserve it in a simulated ERP.
  - AC: For a valid 850, the workflow records a validation step followed by a reservation step and then waits for a decision.
  - AC: Validation checks that the SKU is known and that the quantity is greater than 0 and within the simulated stock. The simulated ERP is an in-memory fake inside the Java supplier worker. Failures are handled per RF-31.
- RF-31 [Unwanted]: If a readable 850 fails validation or the simulated ERP refuses the reservation, then the supplier workflow shall write a rejecting 855 to S3 without waiting for a panel decision.
  - AC: An unknown SKU, a quantity of 0 or less, a quantity above the simulated stock, and an ERP refusal each produce exactly one rejecting 855, leave no reserved quantity for the order and send nothing to the DLQ. A technical ERP error is retried through Temporal retries and does not by itself produce a rejecting 855.
- RF-08 [State-Driven]: While a reservation is held, the supplier workflow shall wait for an accept, accept-with-changes or reject decision from the panel, bounded by a deadline; if the deadline expires without a decision, then it shall release the reservation and write a rejecting 855 to S3.
  - AC: A decision submitted before the deadline ends the wait; the wait does not remain open past the deadline. The deadline defaults to 8 minutes and is configurable. On expiry, the simulated ERP holds no reserved quantity for the order, exactly one rejecting 855 is written, and a retailer workflow still waiting ends `rejected` on receiving it. An accept with changes keeps a reservation only for the accepted quantity.
- RF-09 [Event-Driven]: When the panel user accepts, accepts with changes or rejects, the supplier workflow shall write an X12 855 reflecting that decision to S3.
  - AC: Accept produces exactly one accepting 855; accept with changes, where the user enters a quantity strictly greater than 0 and strictly less than the ordered one, produces exactly one 855 marked as changed and carrying the accepted quantity (an accepted quantity of zero is expressed by reject, so an order of quantity 1 cannot be accepted with changes); reject produces exactly one rejecting 855. Each references the purchase order number of the 850.
- RF-10 [Event-Driven]: When the panel user rejects an order, the supplier workflow shall release the simulated ERP reservation for that order.
  - AC: After a rejection, the simulated ERP holds no reserved quantity for that order. After an accept with changes, it holds exactly the accepted quantity and the remainder is released.

#### Event routing
- RF-11 [Event-Driven]: When an 850 object is created in S3, the system shall deliver the notification through SQS to a Go Lambda running inside the VPC, which shall start the supplier workflow.
  - AC: One new valid 850 object results in one supplier workflow execution without any manual step.
- RF-12 [Event-Driven]: When an 855 object is created in S3, the same delivery path shall make the Lambda signal the retailer workflow of the referenced purchase order.
  - AC: One new valid 855 object results in the corresponding retailer workflow, and no other, receiving the Signal.
- RF-13 [Unwanted]: If a notification or file is delivered more than once, then the system shall produce no additional business effect.
  - AC: Delivering the same 850 twice, including after the supplier workflow has completed, yields one supplier workflow execution, one reservation and at most one 855; delivering the same 855 twice yields one outcome transition in the retailer workflow; the duplicate message is removed from the queue without reaching the DLQ. An 855 for a retailer workflow that has already ended, and an 850 reusing an already used purchase order number (even with different content), are consumed and ignored: no business effect, no DLQ, and a timeline entry.
  - AC: The guarantee in this requirement, and resend (UI-05), are limited to files of the current EC2 instance, with no additional storage of knowledge about earlier orders: the panel lists and resends only files of the current instance. Notifications for files of an earlier instance that are still in the queue after the instance is recreated are outside the guarantee, and the README documents their behavior.
- RF-14 [Unwanted]: If a message is unusable, then the system shall move it to the dead-letter queue after a finite number of delivery attempts, without starting or signaling a workflow.
  - AC: A syntactically broken X12 file and an 855 for an unknown purchase order each end in the DLQ, start no workflow and deliver no Signal; other valid messages received in the same batch are still processed. A message is moved to the DLQ after 5 delivery attempts spaced 30 seconds apart. Recovery of a dead-lettered valid file is by resending it (UI-05). Readable documents covered by RF-13 (ended workflow, reused order number) and RF-31 (failed validation) are not unusable.

#### Runtime and operations
- RF-15 [Ubiquitous]: The system shall run the Temporal dev server with Web UI, both workers and the panel with Docker Compose on a single EC2 instance, so that no lab component runs on the developer's machine.
  - AC: After `make up`, those components are running as Compose services on exactly one EC2 instance; operating the lab requires no local container or local application process other than the port-forwarding session.
- RF-16 [Event-Driven]: When the developer runs `make panel`, the system shall make the panel and the Temporal Web UI reachable on the developer's machine through SSM port forwarding.
  - AC: With the Session Manager plugin installed, both pages load on local ports while the command runs.
- RF-17 [Unwanted]: If the SSM Session Manager plugin or another required local tool is missing, then the command that needs it shall exit with a non-zero status and a message naming the missing tool, and the README shall describe how to install the plugin.
  - AC: Running `make panel` without the plugin on `PATH` prints a message naming it and exits non-zero; the README contains the installation instruction.
- RF-18 [Event-Driven]: When the developer runs `make up`, the system shall provision the infrastructure with Terraform and deploy the applications.
  - AC: From a clean account state with the `lab` profile configured, `make up` ends with the lab usable through `make panel`, with no manual console step. Run after the instance has self-terminated (RF-20), `make up` recreates it and the lab is usable again; EDI files written earlier remain in the bucket.
- RF-19 [Event-Driven]: When the developer runs `make destroy`, the system shall remove the lab resources; when the developer runs `make check`, the system shall report leftover lab resources.
  - AC: After `make destroy` (including with EDI files present in the bucket and messages in the queues), `make check` reports no leftover resources and exits 0; with any lab resource remaining, `make check` lists it and exits non-zero. `make check` covers everything `make up` creates, including items created at runtime such as log groups.
- RF-20 [State-Driven]: While the EC2 instance has been running for 4 hours, the system shall terminate it without developer action.
  - AC: The instance is configured to reach the `terminated` state (not `stopped`) 4 hours after launch, even if the developer's machine is off; its root volume is deleted with it.
- RF-21 [Ubiquitous]: The system shall tag every AWS resource it creates that supports tags.
  - AC: Every taggable resource in the Terraform plan, plus the EC2 root volume and the IAM resources created by the scripts, carries the tag `Project=temporal-edi-cloud`.

#### IAM bootstrap
- RF-22 [Event-Driven]: When an administrator runs the IAM creation script, the script shall create a least-privilege IAM user with a permissions boundary and configure its credentials as the AWS CLI profile `lab`.
  - AC: The created user has a permissions boundary attached; none of its policies grants `Action: "*"` or the `AdministratorAccess` managed policy; it cannot remove or alter its own boundary or create IAM principals without that boundary; `aws sts get-caller-identity --profile lab` succeeds.
- RF-23 [Event-Driven]: When an administrator runs the IAM removal script, the script shall remove the lab user, its access keys, its policies including the permissions boundary, and the local `lab` profile credentials.
  - AC: After the script, the user, keys and lab policies no longer exist and the `lab` profile no longer holds credentials; the script verifies this result itself and exits non-zero if any of these remains; running the script a second time exits 0.
- RF-24 [Unwanted]: If any script or Make target handles credentials, then it shall not print secret values to the terminal or to log files.
  - AC: The output of the IAM creation and removal scripts contains no secret access key or session token.

#### Safety, testing and documentation
- RF-25 [Ubiquitous]: The repository shall be safe to publish: it shall contain no access keys, AWS account id, email addresses or credit data, and shall ignore Terraform state files and tfvars files.
  - AC: `.gitignore` excludes Terraform state (including backups) and `*.tfvars`; no tracked file contains any of the listed data. This applies to file contents: commit metadata may carry the developer's own email address, no noreply address is required and commit metadata is not checked for email addresses.
- RF-26 [Conditional]: Where the repository is about to be pushed for the first time, the project shall provide a secret scan covering both working content and git history.
  - AC: A documented command scans content and full history and exits non-zero on a finding; it is run and passes before the first push. Email addresses in commit metadata are not findings.
- RF-27 [Ubiquitous]: The project shall provide automated tests that run without AWS, using Temporal test environments and in-memory fakes.
  - AC: With no AWS credentials configured, the test command exits 0 and covers: each of the four retailer outcomes, the reminder alert, supplier accept and reject, duplicate delivery of 850 and 855, and an unusable message.
- RF-28 [Ubiquitous]: The Terraform configuration shall pass validation.
  - AC: `terraform validate` in `infra` exits 0 after an initialization that needs no AWS credentials.
- RF-29 [Ubiquitous]: The README shall document architecture, how to run, costs and cleanup.
  - AC: The README, in English, has a section for each of the four topics; cleanup covers `make destroy`, `make check` and IAM removal. The README also documents the DLQ behavior (5 attempts, 30 seconds apart) with recovery by resend, how to produce the `cancelled without response` outcome (RF-06), and the behavior of queued notifications left over from an earlier instance (RF-13).
- RF-30 [Unwanted]: If work is part of planning or implementation, then it shall not create AWS resources; `terraform apply` and the IAM scripts shall run only after the developer reviews and authorizes them.
  - AC: No test, build or validation command invokes `terraform apply` or an IAM-mutating call.

### UI Requirements
- UI-01 [Ubiquitous]: The panel shall present a retailer side and a supplier side on its single HTML page.
  - AC: Both sides are visible and labeled on the one page.
- UI-02 [Event-Driven]: When the user activates the send-850 button, the panel shall request a new purchase order that results in an 850.
  - AC: One activation produces one new order that appears in the timeline.
- UI-09 [Ubiquitous]: The panel shall provide a minimal order form with SKU and quantity, used by the send-850 button.
  - AC: The SKU and quantity entered appear in the 850 of the resulting order.
- UI-03 [Event-Driven]: When the user activates accept, accept with changes or reject (three buttons) for an order awaiting decision, the panel shall deliver that decision to the supplier workflow of that order.
  - AC: Accept with changes lets the user enter a quantity strictly greater than 0 and strictly less than the ordered one, and that quantity is delivered with the decision; any other quantity is not delivered as a decision. An order of quantity 1 cannot be accepted with changes. The decision is reflected in the timeline and in the resulting 855; orders not awaiting a decision cannot be accepted, accepted with changes or rejected.
- UI-04 [Event-Driven]: When the user activates send-broken-file, the panel shall place a syntactically invalid EDI file on the same S3 delivery path as real documents.
  - AC: Each activation writes a new broken file on the 850 path; the file ends in the DLQ and the panel shows that it was sent and that it was dead-lettered.
- UI-05 [Event-Driven]: When the user activates resend-same-file for a selected 850 or 855 of the current EC2 instance, the panel shall redeliver it by rewriting identical content to the same S3 key.
  - AC: Any selected 850 or 855 of the current instance can be resent. Files of earlier instances remain in the bucket (RF-18) but the panel neither lists them nor offers to resend them. When the file had already been applied, the timeline shows the duplicate delivery and shows no second business effect.
- UI-06 [State-Driven]: While the page is open, the panel shall show a timeline of what happens and refresh it automatically.
  - AC: Order creation, file writes, routing, decisions, decision expiries, automatic rejections, reminder alerts, outcomes, duplicates, ignored messages (RF-13) and dead-lettered messages appear in time order without a manual page reload. The refresh interval defaults to 3 seconds and is configurable.
- UI-07 [Event-Driven]: When the user selects an EDI file, the panel shall display its content.
  - AC: The 850 and 855 of an order can both be opened and the displayed text equals the S3 object content.
- UI-08 [Ubiquitous]: The panel shall provide a link to the Temporal Web UI and show reminder alerts in the page.
  - AC: With `make panel` active, the link opens the Temporal Web UI; a reminder alert is visually identified with its order, using text and not color alone.

### Contracts
- CT-01 Workflow interaction (new): the supplier workflow is started by the router Lambda on an 850 (implemented in Java, started from Go); the retailer workflow receives the 855 as a Signal from the router Lambda; the supplier workflow receives accept, accept with changes (with the accepted quantity) or reject from the panel. Workflow identity is derived deterministically from the purchase order number, one per side, and cross-language payloads use JSON.
- CT-02 EDI documents (new): X12 850 and 855, each with `ISA`/`GS`/`ST` ... `SE`/`GE`/`IEA` envelopes. The 850 carries a unique purchase order number and at least one line item; the 855 references that purchase order number and states accept, reject, or accept with changes (marked as changed, with the accepted quantity). Both applications that produce or consume a document follow the same documented X12 version.
- CT-03 File delivery (new): S3 object-created notification to an SQS queue with a dead-letter queue, consumed by the Lambda. The S3 object key or location distinguishes direction (850 to supplier, 855 to retailer). The Lambda reports failures per message.
- CT-04 Retailer outcomes (new): `confirmed`, `rejected`, `needs review`, `cancelled without response`.
- CT-05 Operator access (new): panel and Temporal Web UI are reached only through SSM port forwarding.
- CT-06 Make targets (new): `make up`, `make panel`, `make destroy`, `make check`.
- CT-07 CLI identity (new): AWS CLI profile named `lab`, used by the lab's Make targets; the IAM creation and removal scripts are run with administrator credentials (the description states this for removal; creation of IAM users and boundaries requires it as well).

### Non-Functional Requirements
- RNF-01 Network exposure: the EC2 instance security groups shall have 0 inbound rules whose source is the internet (`0.0.0.0/0` or `::/0`); access to Temporal from the Lambda is limited to traffic originating inside the VPC.
- RNF-02 Cost envelope: the infrastructure shall contain 0 EKS clusters, 0 NAT Gateways, 0 load balancers, 0 RDS instances and 0 Transfer Family servers, shall use region `us-east-1`, and shall use exactly 1 EC2 instance of a type confirmed as allowed on the account's free plan before the first apply.
- RNF-03 Instance lifetime: maximum 4 hours from launch.
- RNF-04 Secrets: 0 secret-scan findings in content and history (commit metadata email addresses excluded, RF-25); 0 long-lived AWS access keys stored in the repository or baked into the instance or its images.
- RNF-05 Offline verification: automated tests and `terraform validate` require 0 AWS credentials and make 0 calls to AWS APIs (downloading dependencies and providers is allowed).
- RNF-06 Simplicity and language: 100% of code comments, documentation, UI text and specification in English; 0 frontend frameworks.

## FLEXIBLE (Implementation Suggestions)
- Suggested layout inside each app: thin entry point, workflow file, activities file, and a small X12 builder/parser; avoid shared frameworks and multi-layer abstractions. Short comments that map Temporal concepts to Camunda concepts would help the developer.
- X12 version 004010 with a minimal segment set (850: `BEG`, `PO1`, `CTT`; 855: `BAK`, `PO1`, `ACK`). Small hand-written Go and Java parsers keep the format visible for learning; share sample files as test fixtures for both languages.
- S3 key prefixes such as `to-supplier/` and `to-retailer/`.
- Workflow IDs such as `retailer-po-<number>` and `supplier-po-<number>`, with a workflow ID reuse policy that rejects duplicates; treat "already started" as success. Temporal history on a dev server is lost with the instance, which is acceptable for a lab.
- Make deadlines and reminder offsets configurable by environment variable so demos and tests can use short values.
- SQS partial batch response with `maxReceiveCount` on the redrive policy. S3 writes from activities should use deterministic keys so activity retries stay idempotent; note that a repeated write to the same key emits a new notification, which RF-13 must absorb.
- The panel may keep its timeline by querying Temporal (workflow queries and history) and reading S3 and the DLQ, avoiding a database.
- No-NAT networking: public subnet with a public IP and no inbound rules for the instance (outbound for SSM and image pulls); private networking for the Lambda to reach Temporal by private IP; an S3 gateway endpoint if the Lambda must read objects. Check the charges for public IPv4 and any interface endpoint before choosing.
- 4-hour termination: instance-initiated shutdown behavior set to `terminate` plus a boot-time scheduled shutdown. Other resources stay until `make destroy`.
- Provide `make test` as the single offline test entry point; use an existing secret scanner (for example gitleaks run through Docker).
- The README cost section should list per-resource estimates sourced from current AWS pricing and mention the end of the free plan period.

## Acceptance Criteria Summary
| ID | Criterion | Testable? |
|----|-----------|-----------|
| RF-01 | Monorepo layout and builds | Yes |
| RF-02 | One request gives one workflow and one 850 in S3 | Yes |
| RF-03 | Signal wait bounded by deadline | Yes |
| RF-04 | 855 yields confirmed, rejected or needs review | Yes |
| RF-05 | One reminder alert before cancellation | Yes |
| RF-06 | Expiry yields cancelled without response | Yes |
| RF-07 | Valid 850 is validated and reserved | Yes |
| RF-31 | Validation failure or ERP refusal yields rejecting 855 | Yes |
| RF-08 | Decision wait bounded; expiry releases and rejects | Yes |
| RF-09 | Decision produces one matching 855 | Yes |
| RF-10 | Rejection releases reservation | Yes |
| RF-11 | New 850 starts supplier workflow | Yes |
| RF-12 | New 855 signals the matching retailer workflow | Yes |
| RF-13 | Duplicates have no additional effect (current instance) | Yes |
| RF-14 | Unusable messages reach the DLQ | Yes |
| RF-15 | Single EC2 instance with Compose | Yes (needs authorized apply) |
| RF-16 | `make panel` forwards panel and Web UI | Yes (needs authorized apply) |
| RF-17 | Missing local tool reported | Yes |
| RF-18 | `make up` yields a usable lab | Yes (needs authorized apply) |
| RF-19 | Destroy and leftover check | Yes (needs authorized apply) |
| RF-20 | Self-termination after 4 hours | Yes (needs authorized apply) |
| RF-21 | All taggable resources tagged | Yes |
| RF-22 | Least-privilege user with boundary as profile `lab` | Yes (needs authorized run) |
| RF-23 | Complete, repeatable IAM removal | Yes (needs authorized run) |
| RF-24 | No secrets printed | Yes |
| RF-25 | Public-safe repository | Yes |
| RF-26 | Content and history secret scan before first push | Yes |
| RF-27 | Offline automated tests | Yes |
| RF-28 | `terraform validate` passes | Yes |
| RF-29 | README sections | Yes |
| RF-30 | No AWS resources created without authorization | Yes |
| UI-01 | Retailer and supplier sides on one page | Yes |
| UI-02 | Send 850 | Yes |
| UI-09 | Order form with SKU and quantity | Yes |
| UI-03 | Accept, accept with changes and reject | Yes |
| UI-04 | Send broken file | Yes |
| UI-05 | Resend same file | Yes |
| UI-06 | Auto-refreshing timeline | Yes |
| UI-07 | View EDI files | Yes |
| UI-08 | Web UI link and in-page alerts | Yes |
| RNF-01 | 0 internet inbound rules | Yes |
| RNF-02 | Excluded services, region, one allowed instance | Yes |
| RNF-03 | Lifetime at most 4 hours | Yes |
| RNF-04 | 0 secret findings, 0 stored long-lived keys | Yes |
| RNF-05 | Offline verification | Yes |
| RNF-06 | English only, no frontend framework | Yes |
