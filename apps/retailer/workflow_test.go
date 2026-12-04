package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"

	"temporal-edi-cloud/internal/contract"
	"temporal-edi-cloud/internal/events"
	"temporal-edi-cloud/internal/store"
	"temporal-edi-cloud/internal/x12"
)

const instance = "i-0123456789abcdef0"

var (
	startedAt     = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	order         = contract.RetailerStart{OrderNumber: "PO261204120000A1B2C3", SKU: "WIDGET-1", Quantity: 10}
	defaultTimers = Timers{ResponseDeadline: 600 * time.Second, ReminderAfter: 300 * time.Second}
)

// ack builds the signal that the router would send for a shared 855 fixture.
func ack(t *testing.T, name string) contract.Ack855Signal {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", "..", "testdata", "x12", name))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x12.Parse855(content)
	if err != nil {
		t.Fatal(err)
	}
	return contract.Ack855Signal{
		OrderNumber:   parsed.OrderNumber,
		AckType:       parsed.AckType,
		Lines:         []contract.AckLine{parsed.Line},
		SourceKey:     contract.AcknowledgmentKey(instance, parsed.OrderNumber),
		ContentSHA256: contract.ContentSHA256(content),
	}
}

type delivery struct {
	after   time.Duration
	signals []contract.Ack855Signal
}

// execute runs the workflow in the Temporal test environment, which skips over
// timers, and returns its result and the timeline.
func execute(t *testing.T, objects store.ObjectStore, timers Timers, deliveries ...delivery) (contract.RetailerResult, []contract.Event) {
	t.Helper()
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetStartTime(startedAt)
	env.RegisterWorkflow(RetailerWorkflow)
	env.RegisterActivity(NewActivities(objects, instance, timers))
	for _, d := range deliveries {
		env.RegisterDelayedCallback(func() {
			for _, signal := range d.signals {
				env.SignalWorkflow(contract.Ack855SignalName, signal)
			}
		}, d.after)
	}

	env.ExecuteWorkflow(RetailerWorkflow, order)

	if !env.IsWorkflowCompleted() {
		t.Fatal("the workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var result contract.RetailerResult
	if err := env.GetWorkflowResult(&result); err != nil {
		t.Fatal(err)
	}
	timeline, err := events.NewLog(objects).List(context.Background(), instance)
	if err != nil {
		t.Fatal(err)
	}
	return result, timeline
}

func ofType(timeline []contract.Event, eventType string) []contract.Event {
	var found []contract.Event
	for _, event := range timeline {
		if event.Type == eventType {
			found = append(found, event)
		}
	}
	return found
}

func only(t *testing.T, timeline []contract.Event, eventType string) contract.Event {
	t.Helper()
	found := ofType(timeline, eventType)
	if len(found) != 1 {
		t.Fatalf("expected one %s event, found %d: %+v", eventType, len(found), found)
	}
	return found[0]
}

func TestOutcomesOfAn855(t *testing.T) {
	cases := map[string]contract.Outcome{
		"855-accept.x12":       contract.OutcomeConfirmed,
		"855-reject.x12":       contract.OutcomeRejected,
		"855-change.x12":       contract.OutcomeNeedsReview,
		"855-unknown-code.x12": contract.OutcomeNeedsReview,
	}
	for name, outcome := range cases {
		t.Run(name, func(t *testing.T) {
			signal := ack(t, name)
			result, timeline := execute(t, store.NewMemory(), defaultTimers,
				delivery{time.Minute, []contract.Ack855Signal{signal}})

			want := contract.RetailerResult{OrderNumber: order.OrderNumber, Outcome: outcome, AckSHA256: signal.ContentSHA256}
			if result != want {
				t.Errorf("result %+v, want %+v", result, want)
			}
			if event := only(t, timeline, contract.EventOutcome); event.Message != "Outcome: "+string(outcome) || event.Key != signal.SourceKey {
				t.Errorf("outcome event %+v", event)
			}
			if reminders := ofType(timeline, contract.EventReminderAlert); len(reminders) != 0 {
				t.Errorf("an early 855 still raised a reminder: %+v", reminders)
			}
		})
	}
}

func TestWritesOne850AtTheOrderKey(t *testing.T) {
	objects := store.NewMemory()
	_, timeline := execute(t, objects, defaultTimers, delivery{time.Minute, []contract.Ack855Signal{ack(t, "855-accept.x12")}})

	key := contract.PurchaseOrderKey(instance, order.OrderNumber)
	assertOne850(t, objects, key)
	only(t, timeline, contract.EventOrderCreated)
	if event := only(t, timeline, contract.EventFileWritten); event.Key != key || event.ID != order.OrderNumber+"-retailer-file_written" {
		t.Errorf("file written event %+v", event)
	}
}

func assertOne850(t *testing.T, objects store.ObjectStore, key string) {
	t.Helper()
	keys, err := objects.List(context.Background(), contract.ToSupplierPrefix)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0] != key {
		t.Fatalf("850 files %q, want only %q", keys, key)
	}
	content, err := objects.Get(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x12.Parse850(content)
	if err != nil {
		t.Fatal(err)
	}
	want := x12.PurchaseOrder{OrderNumber: order.OrderNumber, SKU: order.SKU, Quantity: order.Quantity, CreatedAt: startedAt}
	if parsed != want {
		t.Errorf("850 content %+v, want %+v", parsed, want)
	}
	rebuilt, err := x12.Build850(want)
	if err != nil || !bytes.Equal(rebuilt, content) {
		t.Errorf("850 is not reproducible: %v", err)
	}
}

func TestNoResponseRemindsOnceThenCancels(t *testing.T) {
	result, timeline := execute(t, store.NewMemory(), defaultTimers)

	want := contract.RetailerResult{OrderNumber: order.OrderNumber, Outcome: contract.OutcomeCancelledWithoutResponse}
	if result != want {
		t.Errorf("result %+v, want %+v", result, want)
	}
	reminder := only(t, timeline, contract.EventReminderAlert)
	outcome := only(t, timeline, contract.EventOutcome)
	if !reminder.Time.Before(outcome.Time) {
		t.Errorf("reminder at %s is not before the cancellation at %s", reminder.Time, outcome.Time)
	}
	assertElapsed(t, reminder, 300*time.Second)
	assertElapsed(t, outcome, 600*time.Second)
	if !strings.HasPrefix(reminder.Message, "REMINDER") || reminder.OrderNumber != order.OrderNumber {
		t.Errorf("reminder event %+v", reminder)
	}
}

// assertElapsed allows a little slack for the time the test environment adds.
func assertElapsed(t *testing.T, event contract.Event, want time.Duration) {
	t.Helper()
	if got := event.Time.Sub(startedAt); got < want || got > want+5*time.Second {
		t.Errorf("%s after %s, want %s", event.Type, got, want)
	}
}

func TestAn855AfterTheReminderStillDecides(t *testing.T) {
	result, timeline := execute(t, store.NewMemory(), defaultTimers,
		delivery{400 * time.Second, []contract.Ack855Signal{ack(t, "855-accept.x12")}})

	if result.Outcome != contract.OutcomeConfirmed {
		t.Errorf("outcome %q", result.Outcome)
	}
	only(t, timeline, contract.EventReminderAlert)
	assertElapsed(t, only(t, timeline, contract.EventOutcome), 400*time.Second)
}

func TestAn855AfterTheDeadlineChangesNothing(t *testing.T) {
	result, timeline := execute(t, store.NewMemory(), defaultTimers,
		delivery{700 * time.Second, []contract.Ack855Signal{ack(t, "855-accept.x12")}})

	if result.Outcome != contract.OutcomeCancelledWithoutResponse || result.AckSHA256 != "" {
		t.Errorf("result %+v", result)
	}
	only(t, timeline, contract.EventOutcome)
}

func TestConfiguredTimersAreHonored(t *testing.T) {
	env := map[string]string{
		contract.EnvRetailerResponseDeadlineSeconds: "120",
		contract.EnvRetailerReminderAfterSeconds:    "45",
	}
	timers, err := TimersFromEnv(func(name string) string { return env[name] })
	if err != nil {
		t.Fatal(err)
	}

	result, timeline := execute(t, store.NewMemory(), timers)

	if result.Outcome != contract.OutcomeCancelledWithoutResponse {
		t.Errorf("outcome %q", result.Outcome)
	}
	assertElapsed(t, only(t, timeline, contract.EventReminderAlert), 45*time.Second)
	assertElapsed(t, only(t, timeline, contract.EventOutcome), 120*time.Second)
}

func TestTimersFromEnv(t *testing.T) {
	cases := []struct {
		name               string
		deadline, reminder string
		want               Timers
		fails              bool
	}{
		{name: "defaults", want: defaultTimers},
		{name: "configured", deadline: "90", reminder: "30", want: Timers{90 * time.Second, 30 * time.Second}},
		{name: "zero deadline", deadline: "0", fails: true},
		{name: "negative reminder", reminder: "-1", fails: true},
		{name: "not a number", deadline: "ten", fails: true},
		{name: "reminder equals deadline", deadline: "60", reminder: "60", fails: true},
		{name: "reminder after deadline", deadline: "200", fails: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := map[string]string{
				contract.EnvRetailerResponseDeadlineSeconds: c.deadline,
				contract.EnvRetailerReminderAfterSeconds:    c.reminder,
			}
			got, err := TimersFromEnv(func(name string) string { return env[name] })
			if (err != nil) != c.fails || got != c.want {
				t.Errorf("got %+v, %v", got, err)
			}
		})
	}
}

func TestDuplicateSignalGivesOneOutcome(t *testing.T) {
	first, second := ack(t, "855-accept.x12"), ack(t, "855-reject.x12")
	result, timeline := execute(t, store.NewMemory(), defaultTimers,
		delivery{time.Minute, []contract.Ack855Signal{first, first, second}})

	if result.Outcome != contract.OutcomeConfirmed || result.AckSHA256 != first.ContentSHA256 {
		t.Errorf("result %+v", result)
	}
	only(t, timeline, contract.EventOutcome)
	duplicates := ofType(timeline, contract.EventDuplicateIgnored)
	if len(duplicates) != 2 || duplicates[0].ID == duplicates[1].ID {
		t.Errorf("duplicate events %+v", duplicates)
	}
}

// failingFirstWrite fails the first write of an 850.
type failingFirstWrite struct {
	*store.Memory
	attempts atomic.Int32
}

func (f *failingFirstWrite) Put(ctx context.Context, key string, content []byte) error {
	if strings.HasPrefix(key, contract.ToSupplierPrefix) && f.attempts.Add(1) == 1 {
		return errors.New("temporary storage failure")
	}
	return f.Memory.Put(ctx, key, content)
}

func TestFailedFirstWriteStillYieldsOne850(t *testing.T) {
	objects := &failingFirstWrite{Memory: store.NewMemory()}
	result, timeline := execute(t, objects, defaultTimers, delivery{time.Minute, []contract.Ack855Signal{ack(t, "855-accept.x12")}})

	if attempts := objects.attempts.Load(); attempts != 2 {
		t.Errorf("850 write attempts %d, want 2", attempts)
	}
	assertOne850(t, objects, contract.PurchaseOrderKey(instance, order.OrderNumber))
	only(t, timeline, contract.EventFileWritten)
	if result.Outcome != contract.OutcomeConfirmed {
		t.Errorf("outcome %q", result.Outcome)
	}
}
