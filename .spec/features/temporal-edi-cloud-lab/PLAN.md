# Implementation Plan

## Request Summary
- Objective: build a didactic, cloud-only monorepo lab that exchanges X12 850/855 documents between a Go retailer and a Java supplier, orchestrated by Temporal on one self-terminating EC2 instance, with S3 -> SQS -> Lambda routing, a one-page panel, Terraform, operator scripts and offline tests.
- Scope: in: everything in SPEC "Scope / In" (v1.2). Out: everything in SPEC "Scope / Out"; any AWS resource creation during implementation.
- Tier: complete
- Architecture references: missing (accepted by developer). **This plan is not architecture-validated**; the layout follows the SPEC and its FLEXIBLE suggestions.
- Inputs read: `SPEC.md`, `.handoff/description.md`, `.handoff/clarifier-answers.md` (all under `.spec/features/temporal-edi-cloud-lab/`).

## HARD SAFETY RULE (applies to every task and every phase)
This machine holds powerful AWS credentials. During implementation and verification:
- Never call AWS APIs (no `aws` CLI commands, no SDK calls against real AWS).
- Never run `terraform plan`, `terraform apply` or `terraform destroy`. Terraform is limited to `init -backend=false`, `validate` and `fmt`.
- Never run the IAM scripts (`scripts/iam-create.sh`, `scripts/iam-remove.sh`), not even against fakes. They are verified statically only.
- Never run `make up`, `make panel`, `make destroy`, `make check` or their scripts directly. Only the automated tests may execute the non-IAM operator scripts, inside the isolated harness (T01), where the real `aws` and `terraform` binaries are unreachable.
- Never read `~/.aws`, `.env` files or any credential store.

## AS IS — Impacted components

_AS IS not applicable — greenfield feature._

## TO BE — Proposed components

```mermaid
flowchart LR
  Dev["Developer"] -->|"make targets"| Ops["Makefile and scripts (new)"]
  Ops -->|"runs"| TF["infra/ Terraform (new)"]
  Admin["Administrator"] -->|"runs"| IAM["scripts/iam-*.sh and policies (new)"]
  Ops -->|"builds"| Bundle["dist/bundle.tar.gz and dist/lambda.zip (new)"]
  TF -->|"uploads bundle"| S3[("S3 lab bucket (new)")]
  subgraph EC2["EC2, public subnet, no internet inbound (new)"]
    Compose["deploy/compose.yaml (new)"]
    Panel["apps/panel (new)"]
    Temporal["Temporal dev server and Web UI (new)"]
    Retailer["apps/retailer (new)"]
    Supplier["apps/supplier, Java (new)"]
  end
  S3 -->|"bundle at first boot"| Compose
  Dev -->|"SSM port forwarding"| Panel
  Panel -->|"start, decision signal"| Temporal
  Temporal -->|"queue retailer"| Retailer
  Temporal -->|"queue supplier"| Supplier
  Retailer -->|"850, events"| S3
  Supplier -->|"855, events"| S3
  Panel -->|"read, resend, broken file"| S3
  S3 -->|"object created"| SQS["SQS queue (new)"]
  SQS -->|"batch"| Lambda["apps/lambda, private subnet (new)"]
  SQS -->|"after 5 receives"| DLQ["DLQ (new)"]
  Panel -->|"peeks"| DLQ
  Lambda -->|"start or signal, TCP 7233"| Temporal
  Lambda -->|"read and events via S3 gateway endpoint"| S3
  Lib["internal/ Go packages (new)"] -->|"used by"| Panel
  Lib -->|"used by"| Retailer
  Lib -->|"used by"| Lambda
```

Every node is new. Producing tasks: Makefile and scripts T01, T13; `scripts/iam-*` T09; bundle and compose T10; Terraform, S3, SQS, DLQ, EC2 and network T12; `internal/` T02, T04; retailer T05; supplier T03, T06; Lambda T07; panel T08; secret scan T11; README T14.

## Design Decisions (shared reference for all tasks)

### D1. Toolchain and versions (verified on 2026-12-04 unless marked)
| Item | Version | Note |
|---|---|---|
| Go | `go 1.26.0` + `toolchain go1.26.11` in `go.mod` | Local Go is 1.25.5 with `GOTOOLCHAIN=auto`, which downloads 1.26.11. Temporal Go SDK >= 1.49.0 and `aws-lambda-go` 1.55.1 require Go 1.26. A scratch module with the versions below built and ran a time-skipping workflow test. |
| `go.temporal.io/sdk` / `api` | v1.52.0 / v1.64.4 | verified |
| `aws-lambda-go` | v1.55.1 | verified |
| `aws-sdk-go-v2` / `config` / `service/s3` / `service/sqs` | v1.49.0 / v1.33.26 / v1.117.1 / v1.53.3 | verified |
| Java / Maven | JDK 25 (`maven.compiler.release=25`) / Maven 3.6.3 | verified |
| `io.temporal:temporal-sdk`, `temporal-testing` | 1.41.1 | scratch time-skipping test and shaded jar passed on JDK 25 + Maven 3.6.3 |
| `software.amazon.awssdk:bom` | 2.59.16 | verified |
| `org.junit:junit-bom` | 5.14.4 | verified |
| compiler / surefire / shade plugins | 3.14.1 / 3.5.6 / 3.6.2 | verified together |
| `org.slf4j:slf4j-simple` | 1.7.36 | [UNVERIFIED] matches the SDK's SLF4J 1.7 API |
| Terraform / `hashicorp/aws` | local 1.17.2, `required_version >= 1.9` / `~> 6.0` | provider 6.75.0 is latest |
| Images | `temporalio/temporal:1.10.1` (Server 1.32.2, UI 2.56.4), `eclipse-temurin:25-jre-noble`, `alpine:3.23` | Temporal image flags verified locally; it runs as user `temporal` |
| Docker Compose plugin on EC2 | v2.40.3 linux x86_64, sha256 `dba9d98e1ba5bfe11d88c99b9bd32fc4a0624a30fafe68eea34d61a3e42fd372` | checksum read from the release page |
| gitleaks | `zricethezav/gitleaks:v8.30.1` | tag verified |

Single Go module at the repository root, module name `temporal-edi-cloud` (no account or user name), with shared code in `internal/`.

### D2. Instance type
`t3.small` (2 vCPU, 2 GiB, x86_64) plus a 2 GiB swap file, `cpu_credits = "standard"`, 16 GiB gp3 root. The AWS documentation lists `t3.micro, t3.small, t4g.micro, t4g.small, t8i.micro, t8i.small, t9g.micro, t9g.small, c7i-flex.large, m7i-flex.large` as free-tier eligible. [UNVERIFIED] that the developer's account allows it and that 2 GiB is enough at runtime. It is enough only because **nothing is compiled on the instance**; 1 GiB types are rejected for JVM + Temporal + two Go processes. `instance_type` is a Terraform variable restricted to `t3.small` (default) or `c7i-flex.large` (4 GiB fallback). `make up` confirms eligibility on the account before apply (T13, RNF-02).

### D3. Code delivery to EC2 (no pushed repository)
`scripts/build.sh` builds on the developer machine: static `linux/amd64` Go binaries (retailer, panel), the shaded supplier jar, `dist/lambda.zip` (binary `bootstrap`) and `dist/bundle.tar.gz` (binaries, jar, `compose.yaml`). Building is not running a lab component (RF-15). Terraform uploads the bundle to `deploy/bundle.tar.gz` in the lab bucket (`aws_s3_object`) and the Lambda zip directly. The instance user data embeds the bundle hash with `user_data_replace_on_change = true`, so a code or setting change replaces the instance. Builds are deterministic so an unchanged tree does not replace it. Compose mounts the artifacts into public runtime images; there is no `docker build` on the instance. Boot status goes to `deploy/status/<instanceId>.json` (plus `.log` on failure), which `make up` polls.

### D4. Network without NAT, load balancer or interface endpoint
- Own VPC `10.20.0.0/16`: public subnet `10.20.1.0/24` (internet gateway) and private subnet `10.20.2.0/24` (no default route).
- EC2 in the public subnet with a public IPv4 for outbound only (SSM, image pulls, packages) and fixed private IP `10.20.1.10`, so the Lambda address survives recreation.
- Instance security group: single ingress rule, TCP 7233 from the Lambda security group. No ingress from any CIDR.
- Lambda in the private subnet. Its security group egress: TCP 7233 to the instance group and TCP 443 to the S3 managed prefix list.
- S3 **gateway** endpoint (no charge) on the private route table. SQS polling, partial batch responses and CloudWatch Logs are handled by the Lambda service outside the VPC, so no other endpoint is needed.
- Compose publishes 7233 on the instance; panel `127.0.0.1:8080` and Web UI `127.0.0.1:8233` on loopback only.

### D5. Operator access, lifetime, secrets
- SSM agent from the Amazon Linux 2023 AMI; `make panel` runs two `AWS-StartPortForwardingSession` sessions (8080 and 8233). No SSH key, no key pair.
- Self-termination: `instance_initiated_shutdown_behavior = "terminate"`, `delete_on_termination = true`; the **first** user-data commands create a persistent systemd timer with an absolute deadline of boot time + 4 hours (survives reboot) and also run `shutdown -P +240`.
- IMDSv2 required, hop limit 2, so containers use the instance role. No access key on the instance.

### D6. Names, keys, configuration
- Prefix `temporal-edi-cloud`; tag `Project=temporal-edi-cloud`; bucket `temporal-edi-cloud-<accountId>` (resolved at run time only, never written to a file).
- IAM: user `temporal-edi-cloud-lab`, boundary `temporal-edi-cloud-boundary`, operator policies `temporal-edi-cloud-operator-*`; roles `temporal-edi-cloud-instance` (and instance profile) and `temporal-edi-cloud-router`.
- Lambda function `temporal-edi-cloud-router`; log group `/aws/lambda/temporal-edi-cloud-router` created by Terraform (the role has no `logs:CreateLogGroup`).
- S3 keys: `to-supplier/<instanceId>/<po>-850.x12`, `to-supplier/<instanceId>/broken-<utc>-<rand>.x12`, `to-retailer/<instanceId>/<po>-855.x12`, `events/<instanceId>/<id>.json`, `deploy/...`. Notifications only on `to-supplier/` and `to-retailer/`.
- PO number: `PO` + UTC `yyMMddHHmmss` + 6 random uppercase hex characters (20 characters), unique across instances without storage.
- Workflows: `retailer-po-<po>` (type `RetailerWorkflow`, queue `retailer`), `supplier-po-<po>` (type `SupplierWorkflow`, queue `supplier`), namespace `default`, reuse policy reject-duplicate. Signals: `ack855` (retailer), `decision` (supplier). Payloads are JSON as defined in `asyncapi.yaml`.
- Environment variables: `AWS_REGION`, `LAB_BUCKET`, `LAB_INSTANCE_ID`, `LAB_DLQ_URL`, `TEMPORAL_ADDRESS`, `RETAILER_RESPONSE_DEADLINE_SECONDS` (600), `RETAILER_REMINDER_AFTER_SECONDS` (300), `SUPPLIER_DECISION_DEADLINE_SECONDS` (480), `PANEL_REFRESH_SECONDS` (3), `TEMPORAL_UI_URL` (`http://localhost:8233`). Timer settings are read through a local activity so they are recorded in workflow history.

### D7. Timeline without a database
Each component writes one JSON object per event under `events/<instanceId>/`. Fields: `id`, `time` (RFC 3339), `source` (`retailer|supplier|router|panel`), `type`, `message`, and optional `orderNumber`, `key`, `quantity`. Types: `order_created, file_written, routed, validated, reserved, awaiting_decision, decision_received, decision_expired, auto_rejected, reminder_alert, outcome, duplicate_ignored, ignored, decision_ignored, file_resent, broken_file_sent, dead_lettered`. Workflow events use a deterministic id (`<po>-<source>-<type>[-<n>]`) so activity retries overwrite instead of duplicating. The panel lists the current instance prefix only, which also satisfies "current instance" for RF-13 and UI-05.

### D8. X12 004010 subset
Delimiters: element `*`, component `>`, segment `~` followed by a newline. ISA is fixed width; sender/receiver qualifier `ZZ`, ids `RETAILER` / `SUPPLIER`, ISA15 `T`. ISA13 and GS06 = CRC32 (IEEE) of the PO number modulo 1000000000 (9 digits in ISA13), ST02 = `0001`. All dates and times come from a caller-supplied timestamp, so output is deterministic.
- 850 (`GS01=PO`): `ST`, `BEG*00*NE*<po>**<yyyymmdd>`, `PO1*1*<qty>*EA***VP*<sku>`, `CTT*1`, `SE`.
- 855 (`GS01=PR`): `ST`, `BAK*00*<AD|AC|RD>*<po>*<yyyymmdd>`, `PO1` echoing the ordered line, `ACK*<IA|IQ|IR>*<acceptedQty>*EA`, `CTT*1`, `SE`. Accept `AD`/`IA`; accept with changes `AC`/`IQ`; reject `RD`/`IR` with quantity 0.
- Retailer classification: `RD` or `RJ` -> `rejected`; `AD` with every line `IA` and quantity and SKU unchanged -> `confirmed`; everything else, including unknown codes -> `needs review`.
- A document is unusable when envelopes, control numbers or segment counts do not match, required segments are missing, quantities are not integers, there is not exactly one `PO1` (lab limit), or the type does not match its S3 prefix. A quantity of 0 or less is **readable** (RF-31).

## Tasks

### T01 — Monorepo skeleton and offline test entry point
- **Files**: `Makefile`, `go.mod`, `go.sum`, `.gitignore`, `README.md` (stub), `apps/retailer/main.go`, `apps/panel/main.go`, `apps/panel/web/index.html` (stub), `apps/lambda/main.go`, `apps/supplier/pom.xml`, `apps/supplier/src/main/java/lab/supplier/Main.java`, `apps/supplier/src/test/java/lab/supplier/SmokeTest.java`, `infra/versions.tf`, `infra/.terraform.lock.hcl`, `scripts/test.sh`, `scripts/tests/run.sh`, `scripts/tests/lib.sh`, `scripts/tests/test_repo.sh`
- **Change**: Create the layout with compiling skeletons. Skeleton Go mains import the D1 libraries (blank imports) so `go.mod`/`go.sum` are complete from the start. `pom.xml` pins D1 versions, shade plugin with `ServicesResourceTransformer` and main class, `project.build.outputTimestamp`. `Makefile` declares **all** targets now so later tasks never edit it: `test` -> `scripts/test.sh`; `build` -> `scripts/build.sh`; `up`, `panel`, `destroy`, `check` -> `scripts/<name>.sh`; `secrets` -> `scripts/secrets.sh`. `scripts/test.sh` first neutralizes credentials (`AWS_CONFIG_FILE=/dev/null`, `AWS_SHARED_CREDENTIALS_FILE=/dev/null`, `AWS_EC2_METADATA_DISABLED=true`, unset `AWS_PROFILE`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN`, web identity and container credential variables), then runs `go vet ./...`, `go test ./...`, `mvn -B -q -f apps/supplier/pom.xml verify`, `terraform -chdir=infra init -backend=false -input=false` and `validate` with `TF_DATA_DIR` under `.cache/`, `terraform fmt -check -recursive infra`, and `scripts/tests/run.sh` (runs every `scripts/tests/test_*.sh`, auto-discovered). `scripts/tests/lib.sh` provides the isolated harness: `env -i`, temporary `HOME`, `PATH` made only of a temporary directory with symlinks to named basic tools plus fakes, credential files `/dev/null`; it aborts unless `aws` and `terraform` resolve to a fake or to nothing. `.gitignore`: `*.tfstate`, `*.tfstate.*`, `*.tfvars`, `*.tfvars.json`, `crash.log`, `**/.terraform/`, `.cache/`, `.phases/`, `dist/`, `target/`, `.env`.
- **Covers**: RF-01, RF-25, RF-27, RF-28, RF-30, RNF-05, CT-06
- **Tests**: `scripts/tests/test_repo.sh` — required paths exist; `.gitignore` entries present; exactly one `.html` under `apps/panel`; no `package.json`; no test or build script invokes `terraform plan|apply|destroy`.
- **Risk**: Medium — first-run downloads (Go toolchain, Maven artifacts, Terraform provider) need network.
- **Dependencies**: none

### T02 — Shared Go contracts, X12 builder/parser and fixtures
- **Files**: `internal/contract/*.go`, `internal/x12/*.go`, `testdata/x12/*.x12`, `testdata/contracts/*.json`
- **Change**: `internal/contract`: names, key builders and parser, PO number generator, signal/input/result structs with camelCase JSON tags matching `asyncapi.yaml`, outcome constants (`confirmed`, `rejected`, `needs review`, `cancelled without response`), event struct and type constants (D6, D7). `internal/x12`: hand-written build and parse of 850 and 855 per D8, plus the retailer classification as a pure function. Fixtures: valid 850; 855 accept, change, reject, unknown code; broken file; 850 with quantity 0. JSON fixtures: one per payload in `asyncapi.yaml`.
- **Covers**: CT-01, CT-02, CT-04, RF-02, RF-04, RF-14
- **Tests**: `internal/x12/x12_test.go` — builders reproduce fixtures byte for byte; round trip; each unusable case fails; quantity 0 and negative parse; classification table. `internal/contract/contract_test.go` — JSON fixtures round-trip; key parsing; PO numbers distinct and at most 22 characters.
- **Risk**: Medium — the cross-language contract is fixed here.
- **Dependencies**: T01

### T03 — Java contract records and 855 builder
- **Files**: `apps/supplier/src/main/java/lab/supplier/{Contracts,X12Writer855,Keys}.java`, `apps/supplier/src/test/java/lab/supplier/{ContractsTest,X12Writer855Test}.java`
- **Change**: Records mirroring the supplier input and decision payloads and event record; 855 writer per D8 (`java.util.zip.CRC32` for control numbers). The supplier only produces 855 (the router parses the 850), so no Java parser. Tests read the shared fixtures from `../../testdata`.
- **Covers**: CT-01, CT-02, RF-09
- **Tests**: writer output equals the accept, change and reject 855 fixtures byte for byte; Jackson (Temporal default converter) reads and writes the JSON fixtures.
- **Risk**: Low
- **Dependencies**: T02

### T04 — Go object store and event log (S3 and in-memory fake)
- **Files**: `internal/store/{store,s3,memory}.go`, `internal/events/events.go`, tests
- **Change**: `ObjectStore` interface (put, get, list by prefix) with S3 and in-memory implementations; event log that writes and reads D7 objects, sorted by parsed time then id, with a read cache for already fetched keys. S3 client built from the default credential chain with region from environment; no endpoint or key in code.
- **Covers**: RF-02, UI-06, UI-07, RF-27
- **Tests**: `internal/events/events_test.go` — ordering, same id overwrites, prefix isolation between instance ids (memory fake only).
- **Risk**: Low
- **Dependencies**: T02

### T05 — Retailer workflow and worker (Go)
- **Files**: `apps/retailer/{main,workflow,activities}.go`, `apps/retailer/workflow_test.go`
- **Change**: `RetailerWorkflow(input)`: local activity loads timers (fail worker start if reminder >= deadline or either <= 0); record `order_created`; activity builds the 850 with `workflow.Now` and writes it to the deterministic key, records `file_written`; wait with a selector on signal `ack855`, reminder timer and deadline timer. Reminder records exactly one `reminder_alert`. First 855 decides the outcome (D8); drain further buffered `ack855` signals with `ReceiveAsync` before returning and record `duplicate_ignored` for each; deadline yields `cancelled without response`. Result carries outcome and applied 855 sha256; record `outcome`. Short comments mapping Temporal to Camunda concepts.
- **Covers**: RF-02, RF-03, RF-04, RF-05, RF-06, RF-13, CT-01, CT-04
- **Tests**: Temporal `testsuite` with memory store: each of the four outcomes (plus unknown code -> needs review); exactly one reminder strictly before cancellation; no reminder when 855 arrives earlier; configured timers honored; two signals give one outcome; exactly one 850 object even when the write activity fails once.
- **Risk**: Medium — determinism and signal draining.
- **Dependencies**: T02, T04

### T06 — Supplier workflow, simulated ERP and worker (Java)
- **Files**: `apps/supplier/src/main/java/lab/supplier/{Main,SupplierWorkflow,SupplierWorkflowImpl,SupplierActivities,SupplierActivitiesImpl,SimulatedErp,ObjectStore,S3ObjectStore,Settings}.java`, tests with `InMemoryObjectStore`
- **Change**: `SimulatedErp` (thread safe, idempotent by PO number): catalog `WIDGET-1` stock 100, `GADGET-2` stock 10, `BLOCKED-9` (reservation refused), `FLAKY-7` (technical error on the first two attempts per order, then success); reserve, reduce-to, release; reserved quantity queryable by PO. Workflow: validate (known SKU, quantity > 0 and within available stock) -> record `validated` -> reserve -> `reserved`, `awaiting_decision` (with quantity). Validation failure or refusal: record `auto_rejected`, write rejecting 855, no reservation. Technical errors throw and use default unlimited activity retries. Wait for signal `decision` until deadline; ignore invalid ones (accept-with-changes requires 0 < q < ordered) and keep waiting for the remaining time, recording `decision_ignored`. Accept keeps reservation; accept with changes reduces it; reject releases; expiry records `decision_expired`, releases and rejects. Exactly one 855 per execution at the deterministic key. Worker on queue `supplier`.
- **Covers**: RF-07, RF-31, RF-08, RF-09, RF-10, RF-13, CT-01, CT-02
- **Tests**: `SupplierWorkflowTest` with `TestWorkflowEnvironment` and fakes: accept; accept with changes (reservation equals accepted quantity); reject (reserved 0); expiry; unknown SKU, quantity 0, above stock, refusal (one rejecting 855 each, no reservation); `FLAKY-7` ends awaiting decision without a rejecting 855; invalid change quantity ignored; quantity 1 cannot change; second start with same workflow id is refused.
- **Risk**: Medium — signal and deadline races; ERP state is lost on worker restart (accepted for a lab).
- **Dependencies**: T02, T03

### T07 — Router Lambda (Go)
- **Files**: `apps/lambda/{main,router}.go`, `apps/lambda/router_test.go`
- **Change**: SQS handler with `ReportBatchItemFailures`; each message handled independently with its own timeout (~3 s; Temporal dial ~5 s, client created lazily and reused). Behavior: `s3:TestEvent` -> consume and ignore; body not an S3 notification, key not matching D6, unreadable or wrong-type X12 -> fail the item (DLQ after redrive). Keys are URL-decoded. 850: start `SupplierWorkflow` with memo `contentSha256`, reject-duplicate reuse policy and `WorkflowExecutionErrorWhenAlreadyStarted=true`; on already-started compare memo hash and record `duplicate_ignored` (same) or `ignored` (reused number, different content), consume. 855: describe `retailer-po-<po>`; not found -> fail the item; running -> signal `ack855`; closed (or signal returns not-found and re-describe shows closed) -> read result, record `duplicate_ignored` if its sha256 equals this file else `ignored`, consume. Any transient error fails the item. Successful routing records `routed` under the instance id taken from the key; event write failure is logged, not fatal. Temporal access sits behind a small interface for the fake.
- **Covers**: RF-11, RF-12, RF-13, RF-14, CT-01, CT-03
- **Tests**: fake Temporal and memory store: new 850 starts once; new 855 signals only its order; duplicate 850 while running and after completion; reused number with other content; 855 for ended workflow; unknown order and broken file fail while other messages in the batch succeed; test event; URL-encoded key; Temporal unavailable.
- **Risk**: High — idempotency and error classification decide DLQ behavior.
- **Dependencies**: T02, T04

### T08 — Panel: HTTP API and single HTML page (Go)
- **Files**: `apps/panel/{main,server,dlq}.go`, `apps/panel/web/index.html` (embedded with `embed`), `apps/panel/server_test.go`
- **Change**: Endpoints: `GET /`; `GET /api/state` (config with refresh seconds and Web UI URL, ordered events, orders derived from events, current-instance files, dead letters); `POST /api/orders {sku, quantity}` (SKU non-empty without `*`, `~`, `>`; quantity any integer so RF-31 can be demonstrated) starting `RetailerWorkflow`; `POST /api/orders/{po}/decision {decision: ACCEPT|ACCEPT_WITH_CHANGES|REJECT, quantity}` allowed only when events show awaiting decision, change quantity strictly between 0 and ordered, signal not-found -> 409; `POST /api/broken` writes a new invalid file on the 850 path and records `broken_file_sent`; `GET /api/files?key=` and `POST /api/files/resend {key}` restricted to the current instance's `to-supplier/` and `to-retailer/` prefixes, resend rewrites identical bytes to the same key and records `file_resent`. DLQ watcher peeks with a visibility timeout shorter than the refresh interval, never deletes, filters by current instance id, records `dead_lettered` once per message id. Page: labeled Retailer and Supplier sections, order form (SKU, quantity), send 850, accept / accept with changes (quantity input, disabled for quantity 1) / reject, send broken file, resend, file viewer using `textContent` in `<pre>`, timeline auto-refresh, Web UI link, reminder alerts with the text "REMINDER" and the order number. Plain HTML, CSS and JavaScript, no external assets.
- **Covers**: UI-01, UI-02, UI-09, UI-03, UI-04, UI-05, UI-06, UI-07, UI-08, RF-05, RNF-06
- **Tests**: `httptest` with fake Temporal, memory store, fake DLQ: order start input; decision validation table including quantity 1 and not-awaiting; broken file is new each time; resend identical bytes and key; foreign instance key rejected; file content equality; dead letter recorded once; default refresh 3 s; page contains the required controls and no external `src`/`href` to a framework.
- **Risk**: Medium — UI behavior is only partly testable offline.
- **Dependencies**: T05, T07 (uses their event and payload behavior)

### T09 — IAM policies and bootstrap/removal scripts
- **Files**: `scripts/iam/boundary.json`, `scripts/iam/operator-*.json`, `scripts/iam-create.sh`, `scripts/iam-remove.sh`, `scripts/tests/test_iam_static.sh`
- **Change**: JSON templates with `__ACCOUNT_ID__` placeholder, each under 6144 non-whitespace characters. Operator policies: explicit action lists needed for D3-D6 resources, `aws:RequestedRegion = us-east-1` on regional services, resources scoped by the `temporal-edi-cloud` name prefix for S3, SQS, Lambda, logs and IAM roles/instance profiles; `ec2:RunInstances` instance resource limited to the two types in D2; destructive EC2 actions conditioned on `aws:ResourceTag/Project`; `ssm:StartSession` only on tagged instances and the port-forwarding document, terminate only own sessions; `ssm:GetParameter` on the public AL2023 parameter; no `iam:CreateUser` or access key actions. Boundary: upper limit covering the operator, instance-role and router-role needs (SSM agent channels, S3, SQS DLQ read, SQS consume, logs, VPC ENI management), with explicit Deny for: changing or deleting any `temporal-edi-cloud-*` managed policy or its versions; adding/removing user permissions boundaries; creating users or access keys or attaching/putting user policies; `iam:CreateRole`, `PutRolePolicy`, `AttachRolePolicy`, `PutRolePermissionsBoundary` unless `iam:PermissionsBoundary` equals the boundary; `iam:DeleteRolePermissionsBoundary`. `iam:PassRole` only for the two lab roles to `ec2.amazonaws.com` / `lambda.amazonaws.com`. No `Action: "*"`, no managed `AdministratorAccess`. Create script: requires tools (`aws`, `jq`, `python3`), an interactive terminal with typed confirmation **before any AWS call**, refuses `AWS_PROFILE=lab` as administrator identity and refuses if a `lab` profile already exists locally; resolves account id at run time; creates policies, user with boundary and tags, one access key; passes the key to `aws configure import --csv file:///dev/stdin` (never in arguments, files or output), sets region; retries `aws sts get-caller-identity --profile lab` printing only success or failure. Removal script: same guards; refuses with a clear message if lab roles still exist (run `make destroy`); deletes keys, detaches and deletes policies and versions, boundary, user; removes only `[lab]` / `[profile lab]` from local AWS files; verifies all of it and exits non-zero on any remainder; "not found" counts as removed so a second run exits 0, other errors do not. No `set -x`; umask 077.
- **Covers**: RF-17, RF-21, RF-22, RF-23, RF-24, CT-07, RNF-04
- **Tests**: `scripts/tests/test_iam_static.sh` (static only, the scripts are **never executed**): `bash -n`; JSON parses; size limit; no `"*"` action and no `AdministratorAccess`; required Deny statements present; no account id or 12-digit literal; no `set -x`; no `echo`/`printf` of secret variables to the terminal; confirmation guard appears before the first `aws` invocation; tag applied on user and policies.
- **Risk**: High — IAM correctness can only be proven by the developer's authorized run; missing actions surface at first apply.
- **Dependencies**: T01

### T10 — Build script, Compose file and instance bootstrap
- **Files**: `scripts/build.sh`, `scripts/lib.sh`, `deploy/compose.yaml`, `infra/templates/user_data.sh.tftpl`, `scripts/tests/test_deploy.sh`
- **Change**: `scripts/lib.sh`: `require_tool` (non-zero exit, message naming the tool; for `session-manager-plugin` also point to README), `require_tty`, `lab_aws` (always `--profile lab --region us-east-1`, unsetting credential environment variables). `build.sh` per D3 (`CGO_ENABLED=0 GOOS=linux GOARCH=amd64 -trimpath -buildvcs=false`, `mvn -B -q package -DskipTests`, sorted `tar` with fixed mtime/owner and `gzip -n`, deterministic zip). Compose services: `temporal` (`server start-dev --ip 0.0.0.0 --db-filename` on a volume, `user: "0:0"` for the volume, healthcheck), `retailer`, `supplier` (bounded JVM heap), `panel`; `restart: unless-stopped`; memory limits fitting 2 GiB; ports per D4. User data template: first the termination timer (D5); swap; install Docker and the checksum-verified Compose plugin; download and unpack bundle; instance id from IMDSv2; write `.env` on the instance from template values; `docker compose up -d`; wait for panel health; upload status JSON (`ready` or `failed` with log). Template stays under 16 KB and writes no secret.
- **Covers**: RF-15, RF-16, RF-18, RF-20, RF-17, RNF-01, RNF-03, RNF-04, CT-05
- **Tests**: `scripts/tests/test_deploy.sh`: `bash -n`; `docker compose -f deploy/compose.yaml config -q` with dummy variables (skip with a visible notice if Docker is absent); exactly four services, loopback binding for 8080 and 8233; timer and `shutdown -P +240` precede package installs; `build.sh` run twice yields identical checksums for both artifacts.
- **Risk**: High — bootstrap is only verifiable at an authorized apply; memory fit on 2 GiB [UNVERIFIED].
- **Dependencies**: T05, T06, T07, T08

### T11 — Secret scan of content and history
- **Files**: `.gitleaks.toml`, `scripts/secrets.sh`, `scripts/tests/test_secrets.sh`
- **Change**: `make secrets` runs the pinned gitleaks image through Docker twice: on a temporary copy of `git ls-files -co --exclude-standard` (content, so ignored state files are not copied) and on the full git history (`git` mode, all refs, diffs only, so commit metadata emails are not findings). Config extends default rules and adds: email addresses, AWS account id inside ARNs or next to an "account id" label, AWS access key ids. Narrow allowlist only for demonstrated false positives (for example lock files). Non-zero exit on any finding; missing Docker or git exits non-zero naming it. "Credit data" cannot be detected mechanically and goes to a README pre-push checklist.
- **Covers**: RF-25, RF-26, RF-17, RNF-04
- **Tests**: `scripts/tests/test_secrets.sh`: static checks of config and script; when Docker is available, a temporary git repository with a planted fake finding (assembled at run time from fragments, never stored in a tracked file) makes the scan fail, and a clean one passes.
- **Risk**: Medium — false positives or negatives of custom rules.
- **Dependencies**: T01

### T12 — Terraform infrastructure
- **Files**: `infra/{versions,providers,variables,network,storage,messaging,iam,lambda,compute,outputs}.tf`, `scripts/tests/test_infra.sh`
- **Change**: Provider region fixed `us-east-1`, `profile = "lab"`, `default_tags` with the project tag; local state. Resources per D3-D6: VPC, subnets, route tables, internet gateway, S3 gateway endpoint, two security groups with standalone rules; bucket (`force_destroy`, public access block, default encryption); queue (visibility timeout 30 s) with redrive `maxReceiveCount = 5` and DLQ; queue policy limited to the bucket ARN; bucket notifications for the two prefixes; instance and router roles with `permissions_boundary` (ARN built from `aws_caller_identity`), **inline policies only**, least privilege (instance: SSM agent actions, bucket prefixes it needs, DLQ receive; router: consume queue, get `to-*`, put `events/*`, log streams, VPC ENI actions); log group with retention; Lambda `provided.al2023`, x86_64, 256 MB, timeout 20 s, no reserved concurrency, env `TEMPORAL_ADDRESS=10.20.1.10:7233`; event source mapping batch size 5, `ReportBatchItemFailures`; bundle `aws_s3_object`; instance per D2 and D5 with AMI from the public SSM parameter (`ignore_changes = [ami]`), `root_block_device { tags, delete_on_termination }`, `depends_on` the bundle and role policy. Role policy and Lambda security group ordering must let ENIs be released on destroy (`depends_on`). File hashes guarded with `fileexists` so `validate` works without `dist/`. Variables for instance type (validated) and the four timer settings. Outputs: bucket, instance id, queue URLs.
- **Covers**: RF-11, RF-14, RF-15, RF-18, RF-19, RF-20, RF-21, RF-28, CT-03, CT-05, RNF-01, RNF-02, RNF-03, RNF-04
- **Tests**: `scripts/tests/test_infra.sh` (text analysis only): no NAT gateway, load balancer, EKS, RDS, Transfer resource; no ingress with `0.0.0.0/0` or `::/0`; exactly one `aws_instance` without `count`/`for_each`; shutdown behavior `terminate`; root volume tags; `maxReceiveCount` 5 and visibility 30; every `aws_iam_role` has `permissions_boundary`; no `aws_iam_user`, access key or managed policy attachment; for every `aws_*` resource type used, a mapping table asserts its create action is allowed by both the operator policies and the boundary.
- **Risk**: High — never planned against AWS before the developer's review.
- **Dependencies**: T09, T10

### T13 — Operator scripts: up, panel, destroy, check
- **Files**: `scripts/up.sh`, `scripts/panel.sh`, `scripts/destroy.sh`, `scripts/check.sh`, `scripts/tests/test_ops.sh`
- **Change**: All use `scripts/lib.sh`, check required tools first, and use only profile `lab`. `up.sh`: tools (`terraform aws go mvn java zip jq`), `require_tty`, build, caller identity, **instance type preflight** (`ec2 describe-instance-types` filtered by `free-tier-eligible=true`; abort before apply if the configured type is absent or the query fails), `terraform init` and interactive `apply` (no `-auto-approve`), poll the boot status object up to 15 minutes, print next step. `panel.sh`: require `aws` and `session-manager-plugin` before any AWS call, find the running tagged instance (else say to run `make up`), start both port-forwarding sessions, print local URLs, stop both on exit or when either fails. `destroy.sh`: tools, `require_tty`, interactive `terraform destroy`, then suggest `make check`. `check.sh`: read-only inventory of everything `make up` creates: non-terminated instances, volumes, network interfaces, VPC, subnets, security groups, route tables, internet gateway, VPC endpoint, bucket, queues, Lambda function, event source mappings, log groups with the lab prefix (including `/aws/lambda/temporal-edi-cloud*`), roles and instance profiles with the prefix; list leftovers and exit 1; **any query error exits non-zero** and never reads as clean; retry queue listing briefly for SQS deletion delay. The IAM user and policies belong to the IAM scripts, not to `check`.
- **Covers**: RF-16, RF-17, RF-18, RF-19, RF-24, RF-30, CT-05, CT-06, CT-07, RNF-02
- **Tests**: `scripts/tests/test_ops.sh` through the isolated harness of T01 only: `panel.sh` without the plugin names it and exits non-zero; each script names a missing tool; `up.sh` and `destroy.sh` without a TTY exit before any fake `aws`/`terraform` call; `check.sh` with fake `aws`: empty inventory exits 0, one leftover of each kind is listed and exits non-zero, failing query exits non-zero; static: no `-auto-approve`.
- **Risk**: High — scripts act on a real account when run by the developer.
- **Dependencies**: T09, T10, T12

### T14 — README, offline acceptance sweep
- **Files**: `README.md`, `scripts/tests/test_readme.sh`, missing tests found by the sweep
- **Change**: English README with sections `Architecture` (diagram, flows, Temporal-to-Camunda notes), `How to run` (prerequisites including Session Manager plugin installation for Linux/macOS, review-then-authorize order: IAM create with admin credentials, `make up`, `make panel`; demo script with the SKU catalog; configurable timers), `Costs` (per-resource estimate for t3.small, public IPv4, EBS, S3, SQS including idle Lambda polling, Lambda, logs; each marked as an estimate to verify against current AWS pricing; free plan ends about 7 weeks from 2026-12), `Cleanup` (`make destroy`, `make check`, IAM removal, leftover state file). Also document: DLQ behavior (5 attempts, 30 s apart, about 3 minutes) and recovery by resend; producing `cancelled without response` (for example `TF_VAR_retailer_response_deadline_seconds=120 TF_VAR_retailer_reminder_after_seconds=60 make up`, note it replaces the instance); stale queued notifications after recreation (stale 850 may start a supplier workflow on the new instance, whose 855 is then for an unknown order and dead-letters; stale 855 dead-letters; delivery while no instance exists dead-letters); instance replacement loses Temporal history and ERP state; self-termination leaves the other resources until `make destroy`; `make secrets` before the first push plus manual check for credit data; Lambda network interface release can slow destroy. Sweep: confirm every RF-27 scenario has a named test and add any missing one.
- **Covers**: RF-06, RF-13, RF-14, RF-17, RF-26, RF-27, RF-29, RNF-06
- **Tests**: `scripts/tests/test_readme.sh` — required section headings and topics present; `make secrets` and `make test` pass.
- **Risk**: Low
- **Dependencies**: T05, T06, T07, T08, T11, T13

## Execution Phases
| Phase | Tasks | Parallel-safe? |
|-------|-------|----------------|
| 1 | T01 | n/a (single task) |
| 2 | T02 | n/a (single task) |
| 3 | T03, T04 | Yes (Java vs. Go, disjoint files) |
| 4 | T05, T06, T07 | Yes (separate apps; `internal/` read-only) |
| 5 | T08 | n/a (single task) |
| 6 | T09, T10, T11 | Yes (disjoint files; Makefile fixed in T01) |
| 7 | T12 | n/a (single task) |
| 8 | T13 | n/a (single task) |
| 9 | T14 | n/a (single task) |

Run with the test command given explicitly, from a git repository with a clean tree, and with AWS credentials hidden from the sessions:

```bash
cd /home/denis/study/lab-harness/temporal-edi-cloud
git init && git add -A && git commit -m "spec and plan"   # developer action, once
AWS_CONFIG_FILE=/dev/null AWS_SHARED_CREDENTIALS_FILE=/dev/null AWS_EC2_METADATA_DISABLED=true \
  /home/denis/study/lab-harness/beer-and-code-harness/scripts/ralph.sh --engine claude --test-cmd "make test" \
  .spec/features/temporal-edi-cloud-lab/PHASES.md
```

## Contracts emitted
| Artifact | Path | RFs covered | Compatibility |
|---|---|---|---|
| AsyncAPI 3.0 (workflow messages, S3 -> SQS delivery, DLQ, EDI documents; CT-01 to CT-04) | `.spec/features/temporal-edi-cloud-lab/asyncapi.yaml` | RF-02, RF-03, RF-04, RF-06, RF-08, RF-09, RF-11, RF-12, RF-13, RF-14, RF-31, UI-02, UI-03, UI-04, UI-05, UI-09 | New; no existing repository contract |

No `openapi.yaml` or `.proto`: the SPEC Contracts section defines no REST or gRPC interface (the panel HTTP API is described inline in T08). CT-05 to CT-07 are operational contracts, covered by tasks.

## Risks
| Risk | Blast radius | Mitigation | Rollback |
|------|-------------|------------|----------|
| An unattended implementation session uses the machine's AWS credentials | Real account, cost, data | HARD RULE in every phase; hide credential files in the ralph invocation; test harness isolates `PATH` and credentials; TTY confirmation in mutating scripts. The textual rule is not a sandbox: engines run with full permissions | `make destroy` / `make check` by the developer; revoke suspicious keys |
| `t3.small` not allowed on the account or 2 GiB too small | Lab does not start | Preflight before apply; memory limits and swap; validated fallback `c7i-flex.large` | Change `instance_type`, re-run `make up` |
| IAM policies too narrow (or too broad) | `make up`/`destroy` AccessDenied; privilege exposure | Coverage test; developer reviews policy JSON before running; fix and re-run IAM scripts | `scripts/iam-remove.sh`; an administrator can destroy resources |
| Boot script failure, only visible after apply | Instance up but unusable, still billing up to 4 h | Termination timer is the first command; failure log uploaded to `deploy/status/` | `make destroy` |
| Cross-language contract drift (Go and Java) | Supplier never starts or retailer never confirms | Shared byte-level and JSON fixtures; `asyncapi.yaml`; end-to-end only provable after apply | Fix and re-run `make up` |
| Self-termination fails | Cost until noticed | Persistent timer plus `shutdown`; terminate-on-shutdown; developer verifies instance state after 4 h on the first run | `make destroy` |
| Lambda VPC network interfaces delay destroy | `make destroy` slow or fails once | Dependency ordering; README note; re-run | Re-run `make destroy`, confirm with `make check` |
| Local Terraform state lost | Orphaned resources, name collisions | `make check` lists leftovers by name and tag; state is never deleted by scripts | Manual deletion from the `check` listing |
| Free plan credits or period end | Account restrictions | README cost section; destroy after each session | `make destroy` |

## Open Questions
- Architecture references are missing (accepted). This plan is not architecture-validated; no layering rule beyond the SPEC applies.
- Instance type: is `t3.small` allowed on this account? It can only be confirmed by an AWS query, which implementation may not run. `make up` enforces the check before apply (RNF-02); the developer may also confirm in the console during review.
- RF-24, RF-22 and RF-23: because of the hard rule, the IAM scripts are never executed during implementation, so their acceptance rests on static checks until the developer's authorized run. Should the developer later allow execution against an isolated fake `aws`, behavioral tests could be added.
- RF-15 to RF-20 and RNF-01 to RNF-03 end-to-end behavior can only be verified after an authorized apply; ralph's gates verify code only.
- RF-21: the instance's primary network interface and Lambda-managed network interfaces are not Terraform plan resources and are not guaranteed to carry the tag. The AC as written does not require it; `make check` finds them through the lab VPC.

## Assumptions
- [UNVERIFIED] X12 004010 codes in D8 (`BAK02` AD/AC/RD/RJ, `ACK01` IA/IQ/IR) are used consistently by both apps; they were not checked against the licensed standard. Strict third-party conformance is not a SPEC requirement.
- [UNVERIFIED] `t3.small` with 2 GiB and swap runs the four services; build happens locally so no build memory is needed on the instance.
- [UNVERIFIED] The AL2023 AMI includes a running SSM agent and offers a `docker` package; the Compose plugin v2.40.3 works with it.
- [UNVERIFIED] Free plan accounts allow the SSM, Lambda-in-VPC, S3 gateway endpoint and public IPv4 usage planned here.
- [UNVERIFIED] The Temporal dev server's default namespace retention exceeds the 4-hour instance life, so reject-duplicate workflow ids hold for the current instance.
- [UNVERIFIED] Lambda event source redelivery follows the 30 s visibility timeout closely; actual spacing may be slightly longer under error backoff.
- Confirmed: the target directory is not yet a git repository; ralph requires one with a clean tree.
- Confirmed: local tools include Go 1.25.5 (auto toolchain), JDK 25, Maven 3.6.3, Terraform 1.17.2, Docker 29, `jq`, `python3`, `zip`; `session-manager-plugin` and `gitleaks` were not found on `PATH`.
- One `PO1` line per document is a lab limitation consistent with CT-02 ("at least one line item" is always satisfied by documents the lab produces).
