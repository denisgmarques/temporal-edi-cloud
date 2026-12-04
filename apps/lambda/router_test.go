package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	awsevents "github.com/aws/aws-lambda-go/events"
	"github.com/stretchr/testify/mock"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/mocks"
	"go.temporal.io/sdk/temporal"

	"temporal-edi-cloud/internal/contract"
	"temporal-edi-cloud/internal/events"
	"temporal-edi-cloud/internal/store"
	"temporal-edi-cloud/internal/x12"
)

const (
	instance = "i-0123456789abcdef0"
	order    = "PO261204120000A1B2C3"
	other    = "PO261204120500FFFFFF"
)

// fakeTemporal behaves like the server as far as the router can see: workflow
// ids are never reused and only running workflows accept signals.
type fakeTemporal struct {
	suppliers map[string]string // order number -> memo hash
	starts    []contract.SupplierStart

	retailers map[string]workflowState
	results   map[string]contract.RetailerResult
	signals   map[string][]contract.Ack855Signal

	unavailable error
	// closeOnSignal ends the retailer workflow just before the signal arrives.
	closeOnSignal bool
}

func newFakeTemporal() *fakeTemporal {
	return &fakeTemporal{
		suppliers: map[string]string{},
		retailers: map[string]workflowState{},
		results:   map[string]contract.RetailerResult{},
		signals:   map[string][]contract.Ack855Signal{},
	}
}

func (f *fakeTemporal) StartSupplier(_ context.Context, input contract.SupplierStart, hash string) error {
	if f.unavailable != nil {
		return f.unavailable
	}
	if _, used := f.suppliers[input.OrderNumber]; used {
		return errAlreadyStarted
	}
	f.suppliers[input.OrderNumber] = hash
	f.starts = append(f.starts, input)
	return nil
}

func (f *fakeTemporal) SupplierContentSHA256(_ context.Context, number string) (string, error) {
	return f.suppliers[number], f.unavailable
}

func (f *fakeTemporal) RetailerState(_ context.Context, number string) (workflowState, error) {
	if f.unavailable != nil {
		return 0, f.unavailable
	}
	state, found := f.retailers[number]
	if !found {
		return 0, errWorkflowNotFound
	}
	return state, nil
}

func (f *fakeTemporal) SignalRetailer(_ context.Context, number string, signal contract.Ack855Signal) error {
	if f.unavailable != nil {
		return f.unavailable
	}
	if f.closeOnSignal {
		f.retailers[number] = workflowClosed
	}
	if f.retailers[number] != workflowRunning {
		return errWorkflowNotFound
	}
	f.signals[number] = append(f.signals[number], signal)
	return nil
}

func (f *fakeTemporal) RetailerResult(_ context.Context, number string) (contract.RetailerResult, error) {
	if f.unavailable != nil {
		return contract.RetailerResult{}, f.unavailable
	}
	result, found := f.results[number]
	if !found {
		return contract.RetailerResult{}, errNoResult
	}
	return result, nil
}

type fixtureRouter struct {
	t        *testing.T
	objects  *store.Memory
	temporal *fakeTemporal
	router   *Router
}

func newFixtureRouter(t *testing.T) *fixtureRouter {
	objects, fake := store.NewMemory(), newFakeTemporal()
	return &fixtureRouter{t: t, objects: objects, temporal: fake, router: NewRouter(objects, fake)}
}

func x12Fixture(t *testing.T, name string) []byte {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", "..", "testdata", "x12", name))
	if err != nil {
		t.Fatal(err)
	}
	return content
}

// put stores a file and returns the message S3 would send for it.
func (f *fixtureRouter) put(messageID, key string, content []byte) awsevents.SQSMessage {
	f.t.Helper()
	if err := f.objects.Put(context.Background(), key, content); err != nil {
		f.t.Fatal(err)
	}
	return f.notification(messageID, key)
}

func (f *fixtureRouter) notification(messageID, encodedKey string) awsevents.SQSMessage {
	f.t.Helper()
	body, err := json.Marshal(contract.S3Notification{Records: []contract.S3Record{{
		EventSource: "aws:s3",
		EventName:   "ObjectCreated:Put",
		S3: contract.S3Entity{
			Bucket: contract.S3Bucket{Name: "bucket"},
			Object: contract.S3Object{Key: encodedKey},
		},
	}}})
	if err != nil {
		f.t.Fatal(err)
	}
	return awsevents.SQSMessage{MessageId: messageID, Body: string(body)}
}

func (f *fixtureRouter) order850(messageID string) awsevents.SQSMessage {
	return f.put(messageID, contract.PurchaseOrderKey(instance, order), x12Fixture(f.t, "850-valid.x12"))
}

func (f *fixtureRouter) ack855(messageID, name string) awsevents.SQSMessage {
	return f.put(messageID, contract.AcknowledgmentKey(instance, order), x12Fixture(f.t, name))
}

// handle runs one batch and returns the ids of the failed messages.
func (f *fixtureRouter) handle(messages ...awsevents.SQSMessage) []string {
	f.t.Helper()
	response, err := f.router.Handle(context.Background(), awsevents.SQSEvent{Records: messages})
	if err != nil {
		f.t.Fatal(err)
	}
	var failed []string
	for _, failure := range response.BatchItemFailures {
		failed = append(failed, failure.ItemIdentifier)
	}
	return failed
}

func (f *fixtureRouter) succeed(messages ...awsevents.SQSMessage) {
	f.t.Helper()
	if failed := f.handle(messages...); len(failed) != 0 {
		f.t.Fatalf("failed messages %q", failed)
	}
}

func (f *fixtureRouter) eventTypes() []string {
	f.t.Helper()
	timeline, err := events.NewLog(f.objects).List(context.Background(), instance)
	if err != nil {
		f.t.Fatal(err)
	}
	var types []string
	for _, event := range timeline {
		if event.Source != contract.SourceRouter || event.OrderNumber == "" || event.Key == "" {
			f.t.Errorf("incomplete event %+v", event)
		}
		types = append(types, event.Type)
	}
	slices.Sort(types)
	return types
}

func (f *fixtureRouter) assertEvents(want ...string) {
	f.t.Helper()
	slices.Sort(want)
	if got := f.eventTypes(); !slices.Equal(got, want) {
		f.t.Errorf("event types %q, want %q", got, want)
	}
}

func (f *fixtureRouter) signalCount() int {
	count := 0
	for _, signals := range f.temporal.signals {
		count += len(signals)
	}
	return count
}

func TestNew850StartsOneSupplierWorkflow(t *testing.T) {
	f := newFixtureRouter(t)

	f.succeed(f.order850("m1"))

	want := contract.SupplierStart{OrderNumber: order, SKU: "WIDGET-1", Quantity: 10, SourceKey: contract.PurchaseOrderKey(instance, order)}
	if len(f.temporal.starts) != 1 || f.temporal.starts[0] != want {
		t.Errorf("starts %+v", f.temporal.starts)
	}
	if got := f.temporal.suppliers[order]; got != contract.ContentSHA256(x12Fixture(t, "850-valid.x12")) {
		t.Errorf("memo hash %q", got)
	}
	f.assertEvents(contract.EventRouted)
}

func TestA850WithQuantityZeroIsRouted(t *testing.T) {
	f := newFixtureRouter(t)
	content := x12Fixture(t, "850-zero-quantity.x12")
	parsed, err := x12.Parse850(content)
	if err != nil {
		t.Fatal(err)
	}

	f.succeed(f.put("m1", contract.PurchaseOrderKey(instance, parsed.OrderNumber), content))

	if len(f.temporal.starts) != 1 || f.temporal.starts[0].Quantity != 0 {
		t.Errorf("starts %+v", f.temporal.starts)
	}
}

func TestNew855SignalsOnlyItsOrder(t *testing.T) {
	f := newFixtureRouter(t)
	f.temporal.retailers[order] = workflowRunning
	f.temporal.retailers[other] = workflowRunning

	f.succeed(f.ack855("m1", "855-change.x12"))

	if f.signalCount() != 1 || len(f.temporal.signals[order]) != 1 {
		t.Fatalf("signals %+v", f.temporal.signals)
	}
	var want contract.Ack855Signal
	content, err := os.ReadFile(filepath.Join("..", "..", "testdata", "contracts", "ack855-signal.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(content, &want); err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(f.temporal.signals[order][0])
	if err != nil {
		t.Fatal(err)
	}
	expected, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(expected) {
		t.Errorf("signal %s, want %s", got, expected)
	}
	if len(f.temporal.starts) != 0 {
		t.Errorf("an 855 started a workflow: %+v", f.temporal.starts)
	}
	f.assertEvents(contract.EventRouted)
}

// The router cannot tell whether the first supplier workflow is still running or
// has completed: with the start options checked in
// TestSupplierStartRejectsDuplicates, Temporal refuses the id in both cases.
func TestDuplicate850IsConsumed(t *testing.T) {
	f := newFixtureRouter(t)
	f.succeed(f.order850("m1"))

	f.succeed(f.order850("m2"))

	if len(f.temporal.starts) != 1 {
		t.Errorf("starts %+v", f.temporal.starts)
	}
	f.assertEvents(contract.EventRouted, contract.EventDuplicateIgnored)
}

func TestReusedOrderNumberWithOtherContentIsIgnored(t *testing.T) {
	f := newFixtureRouter(t)
	f.succeed(f.order850("m1"))
	changed, err := x12.Build850(x12.PurchaseOrder{OrderNumber: order, SKU: "GADGET-2", Quantity: 3, CreatedAt: time.Date(2026, 12, 4, 13, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}

	f.succeed(f.put("m2", contract.PurchaseOrderKey(instance, order), changed))

	if len(f.temporal.starts) != 1 || f.signalCount() != 0 {
		t.Errorf("starts %+v, signals %+v", f.temporal.starts, f.temporal.signals)
	}
	f.assertEvents(contract.EventRouted, contract.EventIgnored)
}

func TestRedeliveryOfOneMessageDoesNotRepeatItsEvent(t *testing.T) {
	f := newFixtureRouter(t)
	message := f.order850("m1")
	f.succeed(message)
	f.succeed(message)
	f.succeed(message)

	f.assertEvents(contract.EventRouted, contract.EventDuplicateIgnored)
}

func TestAn855ForAnEndedWorkflowIsConsumed(t *testing.T) {
	applied := contract.ContentSHA256(x12Fixture(t, "855-accept.x12"))
	cases := []struct {
		name   string
		result *contract.RetailerResult
		event  string
	}{
		{"the applied file again", &contract.RetailerResult{OrderNumber: order, Outcome: contract.OutcomeConfirmed, AckSHA256: applied}, contract.EventDuplicateIgnored},
		{"after cancellation", &contract.RetailerResult{OrderNumber: order, Outcome: contract.OutcomeCancelledWithoutResponse}, contract.EventIgnored},
		{"failed workflow", nil, contract.EventIgnored},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixtureRouter(t)
			f.temporal.retailers[order] = workflowClosed
			if c.result != nil {
				f.temporal.results[order] = *c.result
			}

			f.succeed(f.ack855("m1", "855-accept.x12"))

			if f.signalCount() != 0 || len(f.temporal.starts) != 0 {
				t.Errorf("signals %+v, starts %+v", f.temporal.signals, f.temporal.starts)
			}
			f.assertEvents(c.event)
		})
	}
}

func TestWorkflowEndingBeforeTheSignalIsConsumed(t *testing.T) {
	f := newFixtureRouter(t)
	f.temporal.retailers[order] = workflowRunning
	f.temporal.closeOnSignal = true
	f.temporal.results[order] = contract.RetailerResult{OrderNumber: order, Outcome: contract.OutcomeCancelledWithoutResponse}

	f.succeed(f.ack855("m1", "855-accept.x12"))

	f.assertEvents(contract.EventIgnored)
}

func TestUnusableMessagesFailAloneInTheirBatch(t *testing.T) {
	f := newFixtureRouter(t)
	broken := f.put("broken", contract.NewBrokenFileKey(instance, time.Now()), x12Fixture(t, "broken.x12"))
	unknown := f.put("unknown-order", contract.AcknowledgmentKey(instance, other),
		mustBuild855(t, other))
	wrongType := f.put("wrong-type", contract.AcknowledgmentKey(instance, order), x12Fixture(t, "850-valid.x12"))
	missing := f.notification("missing-object", contract.PurchaseOrderKey(instance, "PO404"))
	badKey := f.put("bad-key", "to-supplier/"+instance+"/notes.txt", []byte("hello"))
	notJSON := awsevents.SQSMessage{MessageId: "not-json", Body: "hello"}
	notS3 := awsevents.SQSMessage{MessageId: "not-s3", Body: `{"hello":"world"}`}
	good := f.order850("good")

	failed := f.handle(broken, unknown, wrongType, missing, badKey, notJSON, notS3, good)

	want := []string{"broken", "unknown-order", "wrong-type", "missing-object", "bad-key", "not-json", "not-s3"}
	if !slices.Equal(failed, want) {
		t.Errorf("failed %q, want %q", failed, want)
	}
	if len(f.temporal.starts) != 1 || f.temporal.starts[0].OrderNumber != order || f.signalCount() != 0 {
		t.Errorf("starts %+v, signals %+v", f.temporal.starts, f.temporal.signals)
	}
	f.assertEvents(contract.EventRouted)
}

func mustBuild855(t *testing.T, number string) []byte {
	t.Helper()
	content, err := x12.Build855(x12.Acknowledgment{
		OrderNumber: number,
		AckType:     x12.AckAccepted,
		Line:        contract.AckLine{SKU: "WIDGET-1", OrderedQuantity: 1, StatusCode: x12.LineAccepted, AcknowledgedQuantity: 1},
		CreatedAt:   time.Date(2026, 12, 4, 12, 3, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func TestS3TestEventIsConsumed(t *testing.T) {
	f := newFixtureRouter(t)
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "contracts", "s3-test-event.json"))
	if err != nil {
		t.Fatal(err)
	}

	f.succeed(awsevents.SQSMessage{MessageId: "m1", Body: string(body)})

	if len(f.temporal.starts) != 0 || f.signalCount() != 0 {
		t.Error("the test event had an effect")
	}
	f.assertEvents()
}

func TestEncodedKeyIsDecoded(t *testing.T) {
	f := newFixtureRouter(t)
	key := contract.PurchaseOrderKey(instance, order)
	f.order850("unused")

	f.succeed(f.notification("m1", strings.ReplaceAll(key, "/", "%2F")))

	if len(f.temporal.starts) != 1 || f.temporal.starts[0].SourceKey != key {
		t.Errorf("starts %+v", f.temporal.starts)
	}
}

func TestTemporalUnavailableFailsTheMessages(t *testing.T) {
	f := newFixtureRouter(t)
	f.temporal.unavailable = errors.New("connection refused")

	failed := f.handle(f.order850("m850"), f.ack855("m855", "855-accept.x12"))

	if !slices.Equal(failed, []string{"m850", "m855"}) {
		t.Errorf("failed %q", failed)
	}
	f.assertEvents()
}

// failingEvents refuses to store timeline events.
type failingEvents struct{ *store.Memory }

func (f failingEvents) Put(ctx context.Context, key string, content []byte) error {
	if strings.HasPrefix(key, contract.EventsPrefix) {
		return errors.New("temporary storage failure")
	}
	return f.Memory.Put(ctx, key, content)
}

func TestEventWriteFailureIsNotFatal(t *testing.T) {
	f := newFixtureRouter(t)
	f.router = NewRouter(failingEvents{f.objects}, f.temporal)

	f.succeed(f.order850("m1"))

	if len(f.temporal.starts) != 1 {
		t.Errorf("starts %+v", f.temporal.starts)
	}
}

// The tests below check the adapter around the real SDK client, with the client
// mocked.

func adapter(c client.Client) *temporalClient {
	return newTemporalClient(func(context.Context) (client.Client, error) { return c, nil })
}

func TestSupplierStartRejectsDuplicates(t *testing.T) {
	options := supplierStartOptions(order, "abc")

	if options.ID != "supplier-po-"+order || options.TaskQueue != "supplier" ||
		options.WorkflowIDReusePolicy != enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE ||
		!options.WorkflowExecutionErrorWhenAlreadyStarted ||
		options.Memo["contentSha256"] != "abc" {
		t.Errorf("options %+v", options)
	}
}

func TestAdapterTranslatesServerErrors(t *testing.T) {
	ctx := context.Background()
	sdk := &mocks.Client{}
	input := contract.SupplierStart{OrderNumber: order}
	sdk.On("ExecuteWorkflow", mock.Anything, supplierStartOptions(order, "abc"), "SupplierWorkflow", input).
		Return(nil, serviceerror.NewWorkflowExecutionAlreadyStarted("started", "", ""))
	sdk.On("DescribeWorkflowExecution", mock.Anything, "retailer-po-"+order, "").
		Return(nil, serviceerror.NewNotFound("unknown"))
	sdk.On("SignalWorkflow", mock.Anything, "retailer-po-"+order, "", "ack855", contract.Ack855Signal{}).
		Return(serviceerror.NewNotFound("completed"))
	run := &mocks.WorkflowRun{}
	run.On("Get", mock.Anything, mock.Anything).Return(&temporal.WorkflowExecutionError{})
	sdk.On("GetWorkflow", mock.Anything, "retailer-po-"+order, "").Return(run)
	c := adapter(sdk)

	if err := c.StartSupplier(ctx, input, "abc"); !errors.Is(err, errAlreadyStarted) {
		t.Errorf("start: %v", err)
	}
	if _, err := c.RetailerState(ctx, order); !errors.Is(err, errWorkflowNotFound) {
		t.Errorf("state: %v", err)
	}
	if err := c.SignalRetailer(ctx, order, contract.Ack855Signal{}); !errors.Is(err, errWorkflowNotFound) {
		t.Errorf("signal: %v", err)
	}
	if _, err := c.RetailerResult(ctx, order); !errors.Is(err, errNoResult) {
		t.Errorf("result: %v", err)
	}
}

func TestClientIsCreatedLazilyAndReused(t *testing.T) {
	sdk := &mocks.Client{}
	sdk.On("SignalWorkflow", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)
	dials := 0
	c := newTemporalClient(func(context.Context) (client.Client, error) {
		dials++
		if dials == 1 {
			return nil, errors.New("connection refused")
		}
		return sdk, nil
	})
	if dials != 0 {
		t.Fatal("the client was created before its first use")
	}

	if err := c.SignalRetailer(context.Background(), order, contract.Ack855Signal{}); err == nil {
		t.Error("the failed connection was not reported")
	}
	for range 2 {
		if err := c.SignalRetailer(context.Background(), order, contract.Ack855Signal{}); err != nil {
			t.Error(err)
		}
	}
	if dials != 2 {
		t.Errorf("dials %d, want 2", dials)
	}
}
