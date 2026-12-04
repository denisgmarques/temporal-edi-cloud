#!/usr/bin/env bash
# Checks of the README: required sections and topics, agreement with the code,
# and the offline test scenarios that the lab promises (RF-27).
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
cd "$REPO_ROOT"

readme=README.md

# section HEADING: the text of one level-2 section, joined into a single line so
# that a topic is found wherever the lines wrap.
section() {
  awk -v heading="## $1" '/^## / { inside = ($0 == heading); next } inside' "$readme" |
    tr -s '[:space:]' ' '
}

# topics HEADING TEXT...: every text occurs in the section.
topics() {
  local heading="$1" body topic
  shift
  body="$(section "$heading")"
  for topic in "$@"; do
    grep -qiF -- "$topic" <<<"$body" || fail "$readme, section '$heading', lacks: $topic"
  done
}

# --- required headings ------------------------------------------------------------
for heading in Architecture 'How to run' Costs Cleanup; do
  grep -qxF "## $heading" "$readme" || fail "$readme lacks the section: $heading"
done

# --- required topics --------------------------------------------------------------
topics Architecture '```mermaid' 'S3' 'SQS' 'Lambda' 'Dead-letter queue' 'Camunda' 'Signal'

# Session Manager plugin and the review-then-authorize order.
topics 'How to run' 'Install the Session Manager plugin' 'session-manager-plugin.deb' \
  'session-manager-plugin.rpm' 'session-manager-plugin.pkg' \
  'Review, then authorize' 'scripts/iam-create.sh' 'administrator credentials' 'make up' 'make panel'
# Demo and timers.
topics 'How to run' 'WIDGET-1' 'GADGET-2' 'BLOCKED-9' 'FLAKY-7' 'Configure the timers'
# Dead-letter queue and recovery.
topics 'How to run' '5 times, 30 seconds apart' 'about 3 minutes' 'Recover it by resending'
# Cancellation, state loss and queued notifications.
topics 'How to run' 'cancelled without response' \
  'TF_VAR_retailer_response_deadline_seconds=120 TF_VAR_retailer_reminder_after_seconds=60 make up' \
  'replaces the instance' 'Temporal history and the simulated ERP state are lost' \
  'Queued notifications from an earlier instance' 'It may start a supplier workflow on the new instance' \
  'delivered while no instance exists'
# Publishing.
topics 'How to run' 'Before the first push' 'make secrets' 'git history' 'check manually' 'credit data'

topics Costs 'estimates' 'Verify them against the current AWS pricing' 't3.small' 'Public IPv4' \
  'EBS' 'S3' 'SQS' 'even when idle' 'Lambda' 'CloudWatch Logs' 'free plan' '7 weeks' 'December 2026'

topics Cleanup 'make destroy' 'make check' 'scripts/iam-remove.sh' 'state file' \
  'self-termination leaves all other resources' 'network interfaces'

# --- the order of the steps ---------------------------------------------------------
# in_order HEADING TEXT...: the first occurrences appear in this order.
in_order() {
  local heading="$1" body text before previous=-1
  shift
  body="$(section "$heading")"
  for text in "$@"; do
    [[ "$body" == *"$text"* ]] || fail "$readme, section '$heading', lacks: $text"
    before="${body%%"$text"*}"
    [ "${#before}" -gt "$previous" ] || fail "$readme, section '$heading': '$text' is out of order"
    previous="${#before}"
  done
}
in_order 'How to run' '**Review**' '**Create the lab user**' '**Deploy**' '**Open the lab**'
in_order Cleanup '1. Remove the lab' '2. Confirm that nothing is left' '3. Remove the IAM user'

# --- agreement with the code --------------------------------------------------------
erp=apps/supplier/src/main/java/lab/supplier/SimulatedErp.java
for sku in WIDGET-1 GADGET-2 BLOCKED-9 FLAKY-7; do
  grep -qF "\"$sku\"" "$erp" || fail "$readme names a SKU that the simulated ERP does not know: $sku"
done

for variable in retailer_response_deadline_seconds retailer_reminder_after_seconds \
  supplier_decision_deadline_seconds panel_refresh_seconds instance_type; do
  grep -qxF "variable \"$variable\" {" infra/variables.tf ||
    fail "$readme names a Terraform variable that does not exist: $variable"
  grep -qF "$variable" "$readme" || fail "$readme does not document the variable $variable"
done

# --- nothing private ----------------------------------------------------------------
# `make secrets` covers every file; this also works on a machine without Docker.
if grep -Eq '[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+\.[A-Za-z]{2,}' "$readme"; then
  fail "$readme holds an email address"
fi
if grep -Eq '(^|[^0-9])[0-9]{12}([^0-9]|$)|(AKIA|ASIA)[A-Z0-9]{16}' "$readme"; then
  fail "$readme holds something that looks like an account id or an access key"
fi

# --- offline test scenarios (RF-27) ---------------------------------------------------
# has FILE TEXT...: the test file still holds each test or case.
has() {
  local file="$1" text
  shift
  for text in "$@"; do
    grep -qF -- "$text" "$file" || fail "$file lacks the test scenario: $text"
  done
}
retailer=apps/retailer/workflow_test.go
router=apps/lambda/router_test.go
supplier=apps/supplier/src/test/java/lab/supplier/SupplierWorkflowTest.java

# The four retailer outcomes and the reminder.
has "$retailer" 'func TestOutcomesOfAn855(' 'contract.OutcomeConfirmed' 'contract.OutcomeRejected' \
  'contract.OutcomeNeedsReview' 'func TestNoResponseRemindsOnceThenCancels(' \
  'contract.OutcomeCancelledWithoutResponse' 'contract.EventReminderAlert'
# Supplier accept and reject.
has "$supplier" 'void acceptKeepsTheReservationAndWritesAnAccepting855()' 'void rejectReleasesTheReservation()'
# Duplicate 850 and 855.
has "$router" 'func TestDuplicate850IsConsumed(' 'func TestAn855ForAnEndedWorkflowIsConsumed('
has "$supplier" 'void aSecondStartWithTheSameWorkflowIdIsRefused()'
has "$retailer" 'func TestDuplicateSignalGivesOneOutcome('
# An unusable message.
has "$router" 'func TestUnusableMessagesFailAloneInTheirBatch('
