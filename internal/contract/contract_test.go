package contract

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	order    = "PO261204120000A1B2C3"
	instance = "i-0123456789abcdef0"
)

func fixture(t *testing.T, dir, name string) []byte {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", "..", "testdata", dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return content
}

// roundTrip decodes a fixture into value, refusing unknown fields, and checks
// that encoding it again gives the same JSON document. Together this proves the
// JSON tags match the fixture.
func roundTrip(t *testing.T, name string, value any) {
	t.Helper()
	content := fixture(t, "contracts", name)
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var want, got any
	if err := json.Unmarshal(content, &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: encoded %s", name, encoded)
	}
}

func TestJSONFixtures(t *testing.T) {
	var start RetailerStart
	roundTrip(t, "retailer-start.json", &start)
	if start != (RetailerStart{OrderNumber: order, SKU: "WIDGET-1", Quantity: 10}) {
		t.Errorf("retailer start: %+v", start)
	}

	var supplier SupplierStart
	roundTrip(t, "supplier-start.json", &supplier)
	if supplier.SourceKey != PurchaseOrderKey(instance, order) {
		t.Errorf("supplier start: %+v", supplier)
	}

	var signal Ack855Signal
	roundTrip(t, "ack855-signal.json", &signal)
	if signal.SourceKey != AcknowledgmentKey(instance, order) ||
		signal.ContentSHA256 != ContentSHA256(fixture(t, "x12", "855-change.x12")) ||
		len(signal.Lines) != 1 || signal.Lines[0].AcknowledgedQuantity != 6 {
		t.Errorf("ack855 signal: %+v", signal)
	}

	var decision SupplierDecision
	roundTrip(t, "supplier-decision.json", &decision)
	if decision != (SupplierDecision{Decision: DecisionAcceptWithChanges, Quantity: 6}) {
		t.Errorf("decision: %+v", decision)
	}

	var result RetailerResult
	roundTrip(t, "retailer-result.json", &result)
	if result.Outcome != OutcomeConfirmed ||
		result.AckSHA256 != ContentSHA256(fixture(t, "x12", "855-accept.x12")) {
		t.Errorf("result: %+v", result)
	}

	var event Event
	roundTrip(t, "event.json", &event)
	if event.ID != WorkflowEventID(order, SourceSupplier, EventAwaitingDecision, 0) ||
		!event.Time.Equal(time.Date(2026, 12, 4, 12, 1, 0, 0, time.UTC)) ||
		event.Quantity == nil || *event.Quantity != 10 {
		t.Errorf("event: %+v", event)
	}

	var testEvent S3TestEvent
	roundTrip(t, "s3-test-event.json", &testEvent)
	if testEvent.Event != S3TestEventName {
		t.Errorf("test event: %+v", testEvent)
	}

	var notification S3Notification
	roundTrip(t, "s3-object-created.json", &notification)
	if len(notification.Records) != 1 ||
		notification.Records[0].S3.Object.Key != PurchaseOrderKey(instance, order) {
		t.Errorf("notification: %+v", notification)
	}
}

func TestOptionalFieldsAreOmitted(t *testing.T) {
	cases := map[string]any{
		`{"decision":"REJECT"}`: SupplierDecision{Decision: DecisionReject},
		`{"orderNumber":"PO1","outcome":"cancelled without response"}`: RetailerResult{
			OrderNumber: "PO1", Outcome: OutcomeCancelledWithoutResponse},
		`{"id":"a","time":"2026-12-04T12:00:00Z","source":"panel","type":"ignored","message":"m"}`: Event{
			ID: "a", Time: time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC),
			Source: SourcePanel, Type: EventIgnored, Message: "m"},
	}
	for want, value := range cases {
		got, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("encoded %s, want %s", got, want)
		}
	}
}

func TestEventKeepsQuantityZero(t *testing.T) {
	zero := 0
	got, err := json.Marshal(Event{Quantity: &zero})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `"quantity":0`) {
		t.Errorf("quantity 0 was dropped: %s", got)
	}
}

func TestOutcomeStrings(t *testing.T) {
	got := []Outcome{OutcomeConfirmed, OutcomeRejected, OutcomeNeedsReview, OutcomeCancelledWithoutResponse}
	want := []Outcome{"confirmed", "rejected", "needs review", "cancelled without response"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("outcomes %q, want %q", got, want)
	}
}

func TestNames(t *testing.T) {
	if got := RetailerWorkflowID(order); got != "retailer-po-"+order {
		t.Errorf("retailer workflow id %q", got)
	}
	if got := SupplierWorkflowID(order); got != "supplier-po-"+order {
		t.Errorf("supplier workflow id %q", got)
	}
	if got := WorkflowEventID(order, SourceRetailer, EventDuplicateIgnored, 2); got != order+"-retailer-duplicate_ignored-2" {
		t.Errorf("event id %q", got)
	}
}

func TestKeys(t *testing.T) {
	cases := map[string]string{
		PurchaseOrderKey(instance, order):  "to-supplier/" + instance + "/" + order + "-850.x12",
		AcknowledgmentKey(instance, order): "to-retailer/" + instance + "/" + order + "-855.x12",
		EventKey(instance, "abc"):          "events/" + instance + "/abc.json",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("key %q, want %q", got, want)
		}
	}
}

func TestParseFileKey(t *testing.T) {
	broken := NewBrokenFileKey(instance, time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))
	if !strings.HasPrefix(broken, "to-supplier/"+instance+"/broken-20261204T120000Z-") {
		t.Fatalf("broken file key %q", broken)
	}
	valid := map[string]FileKey{
		PurchaseOrderKey(instance, order):  {PurchaseOrder, instance, order + "-850.x12", order},
		AcknowledgmentKey(instance, order): {Acknowledgment, instance, order + "-855.x12", order},
		broken:                             {PurchaseOrder, instance, broken[strings.LastIndex(broken, "/")+1:], ""},
	}
	for key, want := range valid {
		got, err := ParseFileKey(key)
		if err != nil {
			t.Errorf("%s: %v", key, err)
		} else if got != want {
			t.Errorf("%s: parsed %+v, want %+v", key, got, want)
		}
	}

	invalid := []string{
		"",
		order + "-850.x12",
		"to-supplier/" + order + "-850.x12",
		"to-supplier//" + order + "-850.x12",
		"to-supplier/" + instance + "/extra/" + order + "-850.x12",
		"to-supplier/" + instance + "/" + order + "-855.x12",
		"to-retailer/" + instance + "/" + order + "-850.x12",
		"to-retailer/" + instance + "/" + broken[strings.LastIndex(broken, "/")+1:],
		"to-supplier/" + instance + "/-850.x12",
		"to-supplier/" + instance + "/po1-850.x12",
		"to-supplier/" + instance + "/" + strings.Repeat("A", 23) + "-850.x12",
		"to-supplier/" + instance + "/" + order + "-850.txt",
		"to-supplier/" + instance + "/broken.x12",
		EventKey(instance, "abc"),
		"deploy/bundle.tar.gz",
	}
	for _, key := range invalid {
		if got, err := ParseFileKey(key); err == nil {
			t.Errorf("%q was parsed as %+v", key, got)
		}
	}
}

func TestBrokenFileKeysDiffer(t *testing.T) {
	now := time.Now()
	if a, b := NewBrokenFileKey(instance, now), NewBrokenFileKey(instance, now); a == b {
		t.Errorf("two broken files share the key %q", a)
	}
}

func TestNewOrderNumber(t *testing.T) {
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.FixedZone("UTC-3", -3*60*60))
	number := NewOrderNumber(now)
	if !strings.HasPrefix(number, "PO261204120000") || len(number) != 20 {
		t.Errorf("unexpected order number %q", number)
	}

	seen := map[string]bool{}
	check := func(number string) {
		if len(number) > 22 || !ValidOrderNumber(number) {
			t.Fatalf("invalid order number %q", number)
		}
		if seen[number] {
			t.Fatalf("order number %q was issued twice", number)
		}
		seen[number] = true
	}
	// Different seconds can never collide.
	for i := range 1000 {
		check(NewOrderNumber(now.Add(time.Duration(i+1) * time.Second)))
	}
	// Within one second only the random part differs. The sample is small so
	// that a chance collision (about 1 in 400,000) does not make the test flaky.
	for range 10 {
		check(NewOrderNumber(now))
	}
}
