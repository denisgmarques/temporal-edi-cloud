package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/mocks"

	"temporal-edi-cloud/internal/contract"
	"temporal-edi-cloud/internal/events"
	"temporal-edi-cloud/internal/store"
	"temporal-edi-cloud/internal/x12"
)

const (
	instance = "i-0123456789abcdef0"
	earlier  = "i-0fedcba9876543210"
	order    = "PO261204120000A1B2C3"
)

type sentDecision struct {
	orderNumber string
	decision    contract.SupplierDecision
}

type fakeTemporal struct {
	starts    []contract.RetailerStart
	decisions []sentDecision
	failure   error
}

func (f *fakeTemporal) StartRetailer(_ context.Context, order contract.RetailerStart) error {
	if f.failure != nil {
		return f.failure
	}
	f.starts = append(f.starts, order)
	return nil
}

func (f *fakeTemporal) SignalDecision(_ context.Context, orderNumber string, decision contract.SupplierDecision) error {
	if f.failure != nil {
		return f.failure
	}
	f.decisions = append(f.decisions, sentDecision{orderNumber, decision})
	return nil
}

// fakeQueue returns the same messages on every peek, in batches of 10, like a
// queue whose messages never go away.
type fakeQueue struct {
	letters      []DeadLetter
	peeks        int
	visibilities []time.Duration
}

func (f *fakeQueue) Peek(_ context.Context, visibility time.Duration) ([]DeadLetter, error) {
	f.visibilities = append(f.visibilities, visibility)
	if len(f.letters) == 0 {
		return nil, nil
	}
	start := (f.peeks * 10) % len(f.letters)
	f.peeks++
	return f.letters[start:min(start+10, len(f.letters))], nil
}

type panel struct {
	t        *testing.T
	objects  *store.Memory
	temporal *fakeTemporal
	events   *events.Log
	url      string
}

func newPanel(t *testing.T) *panel {
	t.Helper()
	cfg, err := configFromEnv(env(map[string]string{contract.EnvInstanceID: instance}))
	require.NoError(t, err)
	p := &panel{t: t, objects: store.NewMemory(), temporal: &fakeTemporal{}}
	p.events = events.NewLog(p.objects)
	server := httptest.NewServer(NewServer(cfg, p.objects, p.temporal).Handler())
	t.Cleanup(server.Close)
	p.url = server.URL
	return p
}

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func (p *panel) do(method, path, body string) (int, string) {
	p.t.Helper()
	request, err := http.NewRequest(method, p.url+path, strings.NewReader(body))
	require.NoError(p.t, err)
	response, err := http.DefaultClient.Do(request)
	require.NoError(p.t, err)
	defer response.Body.Close()
	content, err := io.ReadAll(response.Body)
	require.NoError(p.t, err)
	return response.StatusCode, string(content)
}

func (p *panel) state() stateView {
	p.t.Helper()
	status, body := p.do(http.MethodGet, "/api/state", "")
	require.Equal(p.t, http.StatusOK, status, body)
	var state stateView
	require.NoError(p.t, json.Unmarshal([]byte(body), &state))
	return state
}

func (p *panel) put(key, content string) {
	p.t.Helper()
	require.NoError(p.t, p.objects.Put(context.Background(), key, []byte(content)))
}

func (p *panel) content(key string) string {
	p.t.Helper()
	content, err := p.objects.Get(context.Background(), key)
	require.NoError(p.t, err)
	return string(content)
}

// supplierEvents puts supplier events of an order into the timeline, in order.
func (p *panel) supplierEvents(orderNumber string, quantity int, types ...string) {
	p.t.Helper()
	for i, eventType := range types {
		require.NoError(p.t, p.events.Write(context.Background(), instance, contract.Event{
			ID:          contract.WorkflowEventID(orderNumber, contract.SourceSupplier, eventType, 0),
			Time:        time.Date(2026, 12, 4, 12, 0, i, 0, time.UTC),
			Source:      contract.SourceSupplier,
			Type:        eventType,
			Message:     eventType,
			OrderNumber: orderNumber,
			Quantity:    &quantity,
		}))
	}
}

func eventsOfType(timeline []contract.Event, eventType string) []contract.Event {
	var found []contract.Event
	for _, event := range timeline {
		if event.Type == eventType {
			found = append(found, event)
		}
	}
	return found
}

func TestOrderStart(t *testing.T) {
	p := newPanel(t)

	status, body := p.do(http.MethodPost, "/api/orders", `{"sku":"WIDGET-1","quantity":7}`)

	require.Equal(t, http.StatusCreated, status, body)
	require.Len(t, p.temporal.starts, 1)
	started := p.temporal.starts[0]
	require.Equal(t, "WIDGET-1", started.SKU)
	require.Equal(t, 7, started.Quantity)
	require.True(t, contract.ValidOrderNumber(started.OrderNumber))
	require.JSONEq(t, `{"orderNumber":"`+started.OrderNumber+`"}`, body)

	// Quantities that the supplier rejects are still ordered (RF-31).
	for _, quantity := range []string{"0", "-3", "100000"} {
		status, body = p.do(http.MethodPost, "/api/orders", `{"sku":"NOPE","quantity":`+quantity+`}`)
		require.Equal(t, http.StatusCreated, status, body)
	}
	require.Len(t, p.temporal.starts, 4)
	require.NotEqual(t, p.temporal.starts[1].OrderNumber, p.temporal.starts[2].OrderNumber)
}

func TestOrderStartRefusesBadInput(t *testing.T) {
	p := newPanel(t)
	for _, body := range []string{
		`{"sku":"","quantity":1}`,
		`{"sku":"A*B","quantity":1}`,
		`{"sku":"A~B","quantity":1}`,
		`{"sku":"A>B","quantity":1}`,
		`{"sku":"WIDGET-1"}`,
		`{"sku":"WIDGET-1","quantity":1.5}`,
		`{"sku":"WIDGET-1","quantity":3000000000}`,
		`not JSON`,
	} {
		status, response := p.do(http.MethodPost, "/api/orders", body)
		require.Equal(t, http.StatusBadRequest, status, "%s: %s", body, response)
	}
	require.Empty(t, p.temporal.starts)

	p.temporal.failure = errors.New("Temporal is down")
	status, _ := p.do(http.MethodPost, "/api/orders", `{"sku":"WIDGET-1","quantity":1}`)
	require.Equal(t, http.StatusBadGateway, status)
}

func TestDecisions(t *testing.T) {
	waiting := []string{contract.EventValidated, contract.EventReserved, contract.EventAwaitingDecision}
	answered := func(eventType string) []string { return append(slices.Clone(waiting), eventType) }
	accept := contract.SupplierDecision{Decision: contract.DecisionAccept}
	change := func(quantity int) contract.SupplierDecision {
		return contract.SupplierDecision{Decision: contract.DecisionAcceptWithChanges, Quantity: quantity}
	}

	cases := []struct {
		name    string
		ordered int
		events  []string
		body    string
		status  int
		sent    *contract.SupplierDecision
	}{
		{"accept", 5, waiting, `{"decision":"ACCEPT"}`, http.StatusAccepted, &accept},
		{"accept drops a quantity", 5, waiting, `{"decision":"ACCEPT","quantity":2}`, http.StatusAccepted, &accept},
		{"reject", 5, waiting, `{"decision":"REJECT"}`, http.StatusAccepted,
			&contract.SupplierDecision{Decision: contract.DecisionReject}},
		{"change to the lowest", 5, waiting, `{"decision":"ACCEPT_WITH_CHANGES","quantity":1}`, http.StatusAccepted, new(change(1))},
		{"change to the highest", 5, waiting, `{"decision":"ACCEPT_WITH_CHANGES","quantity":4}`, http.StatusAccepted, new(change(4))},
		{"change to zero", 5, waiting, `{"decision":"ACCEPT_WITH_CHANGES","quantity":0}`, http.StatusBadRequest, nil},
		{"change to negative", 5, waiting, `{"decision":"ACCEPT_WITH_CHANGES","quantity":-1}`, http.StatusBadRequest, nil},
		{"change to the ordered", 5, waiting, `{"decision":"ACCEPT_WITH_CHANGES","quantity":5}`, http.StatusBadRequest, nil},
		{"change to more", 5, waiting, `{"decision":"ACCEPT_WITH_CHANGES","quantity":6}`, http.StatusBadRequest, nil},
		{"change without quantity", 5, waiting, `{"decision":"ACCEPT_WITH_CHANGES"}`, http.StatusBadRequest, nil},
		{"quantity 1 cannot change", 1, waiting, `{"decision":"ACCEPT_WITH_CHANGES","quantity":1}`, http.StatusBadRequest, nil},
		{"quantity 1 can be accepted", 1, waiting, `{"decision":"ACCEPT"}`, http.StatusAccepted, &accept},
		{"unknown decision", 5, waiting, `{"decision":"MAYBE"}`, http.StatusBadRequest, nil},
		{"unknown order", 5, nil, `{"decision":"ACCEPT"}`, http.StatusConflict, nil},
		{"not yet waiting", 5, waiting[:2], `{"decision":"ACCEPT"}`, http.StatusConflict, nil},
		{"already decided", 5, answered(contract.EventDecisionReceived), `{"decision":"ACCEPT"}`, http.StatusConflict, nil},
		{"expired", 5, answered(contract.EventDecisionExpired), `{"decision":"REJECT"}`, http.StatusConflict, nil},
		{"rejected automatically", 5, []string{contract.EventAutoRejected}, `{"decision":"ACCEPT"}`, http.StatusConflict, nil},
		{"855 written", 5, answered(contract.EventFileWritten), `{"decision":"ACCEPT"}`, http.StatusConflict, nil},
		{"still waiting after an ignored decision", 5, answered(contract.EventDecisionIgnored), `{"decision":"ACCEPT"}`, http.StatusAccepted, &accept},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := newPanel(t)
			p.supplierEvents(order, c.ordered, c.events...)

			status, body := p.do(http.MethodPost, "/api/orders/"+order+"/decision", c.body)

			require.Equal(t, c.status, status, body)
			if c.sent == nil {
				require.Empty(t, p.temporal.decisions)
			} else {
				require.Equal(t, []sentDecision{{order, *c.sent}}, p.temporal.decisions)
			}
		})
	}
}

func TestDecisionWhenTheSupplierWorkflowIsGone(t *testing.T) {
	p := newPanel(t)
	p.supplierEvents(order, 5, contract.EventAwaitingDecision)

	p.temporal.failure = errWorkflowNotFound
	status, _ := p.do(http.MethodPost, "/api/orders/"+order+"/decision", `{"decision":"ACCEPT"}`)
	require.Equal(t, http.StatusConflict, status)

	p.temporal.failure = errors.New("Temporal is down")
	status, _ = p.do(http.MethodPost, "/api/orders/"+order+"/decision", `{"decision":"ACCEPT"}`)
	require.Equal(t, http.StatusBadGateway, status)
}

func TestStateDescribesOrdersAndFiles(t *testing.T) {
	p := newPanel(t)
	p.supplierEvents(order, 5, contract.EventValidated, contract.EventReserved, contract.EventAwaitingDecision)
	quantity := 5
	for i, event := range []contract.Event{
		{Type: contract.EventOrderCreated, Message: "Purchase order created: 5 x WIDGET-1"},
		{Type: contract.EventReminderAlert, Message: "REMINDER: no 855 received after 5m0s"},
		{Type: contract.EventOutcome, Message: "Outcome: confirmed"},
		{Type: contract.EventDuplicateIgnored, Message: "Additional 855 ignored"},
	} {
		event.ID = contract.WorkflowEventID(order, contract.SourceRetailer, event.Type, 0)
		event.Source = contract.SourceRetailer
		event.OrderNumber = order
		event.Quantity = &quantity
		event.Time = time.Date(2026, 12, 4, 12, 1, i, 0, time.UTC)
		require.NoError(t, p.events.Write(context.Background(), instance, event))
	}
	p.put(contract.PurchaseOrderKey(instance, order), "850")
	p.put(contract.AcknowledgmentKey(instance, order), "855")
	p.put(contract.PurchaseOrderKey(earlier, order), "old 850")

	state := p.state()

	require.Equal(t, []orderView{{
		OrderNumber:      order,
		Summary:          "Purchase order created: 5 x WIDGET-1",
		RetailerStatus:   "Outcome: confirmed",
		Reminder:         "REMINDER: no 855 received after 5m0s",
		SupplierStatus:   contract.EventAwaitingDecision,
		AwaitingDecision: true,
		OrderedQuantity:  5,
	}}, state.Orders)
	require.Len(t, state.Events, 7)
	require.True(t, slices.IsSortedFunc(state.Events, func(a, b contract.Event) int { return a.Time.Compare(b.Time) }))
	var keys []string
	for _, file := range state.Files {
		keys = append(keys, file.Key)
	}
	require.Equal(t, []string{contract.PurchaseOrderKey(instance, order), contract.AcknowledgmentKey(instance, order)}, keys)
}

func TestBrokenFileIsNewEveryTime(t *testing.T) {
	p := newPanel(t)

	var keys []string
	for range 2 {
		status, body := p.do(http.MethodPost, "/api/broken", `{}`)
		require.Equal(t, http.StatusCreated, status, body)
		var response struct{ Key string }
		require.NoError(t, json.Unmarshal([]byte(body), &response))
		keys = append(keys, response.Key)
	}

	require.NotEqual(t, keys[0], keys[1])
	require.NotEqual(t, p.content(keys[0]), p.content(keys[1]))
	for _, key := range keys {
		parsed, err := contract.ParseFileKey(key)
		require.NoError(t, err)
		require.Equal(t, contract.PurchaseOrder, parsed.Type, "it must be on the 850 path")
		require.Equal(t, instance, parsed.InstanceID)
		_, err = x12.Parse850([]byte(p.content(key)))
		require.Error(t, err, "the file must be unusable")
	}
	state := p.state()
	require.Len(t, state.Files, 2)
	require.Len(t, eventsOfType(state.Events, contract.EventBrokenFileSent), 2)
}

// recordingStore remembers every write.
type recordingStore struct {
	*store.Memory
	puts map[string][]string
}

func (r *recordingStore) Put(ctx context.Context, key string, content []byte) error {
	r.puts[key] = append(r.puts[key], string(content))
	return r.Memory.Put(ctx, key, content)
}

func TestResendRewritesTheSameBytesToTheSameKey(t *testing.T) {
	objects := &recordingStore{Memory: store.NewMemory(), puts: map[string][]string{}}
	server := NewServer(Config{InstanceID: instance}, objects, &fakeTemporal{})
	key := contract.AcknowledgmentKey(instance, order)
	original := "ISA*00~\r\n\x00 <b>bytes</b> é \n"
	require.NoError(t, objects.Put(context.Background(), key, []byte(original)))

	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response,
		httptest.NewRequest(http.MethodPost, "/api/files/resend", strings.NewReader(`{"key":"`+key+`"}`)))

	require.Equal(t, http.StatusOK, response.Code, response.Body)
	require.Equal(t, []string{original, original}, objects.puts[key])
	timeline, err := events.NewLog(objects).List(context.Background(), instance)
	require.NoError(t, err)
	require.Len(t, timeline, 1)
	require.Equal(t, contract.EventFileResent, timeline[0].Type)
	require.Equal(t, key, timeline[0].Key)
	require.Equal(t, order, timeline[0].OrderNumber)
	require.Len(t, objects.puts, 2, "only the file and its timeline entry are written")
}

func TestForeignKeysAreRejected(t *testing.T) {
	p := newPanel(t)
	foreign := []string{
		contract.PurchaseOrderKey(earlier, order),
		contract.AcknowledgmentKey(earlier, order),
		contract.EventKey(earlier, "some-event"),
		"events/" + instance + "-other/file.x12",
		"deploy/bundle.tar.gz",
		contract.PurchaseOrderPrefix(instance),
		contract.PurchaseOrderPrefix(instance) + "../" + earlier + "/" + order + "-850.x12",
		"",
	}
	for _, key := range foreign {
		if key != "" {
			p.put(key, "secret")
		}
		status, body := p.do(http.MethodGet, "/api/files?key="+url.QueryEscape(key), "")
		require.Equal(t, http.StatusForbidden, status, key)
		require.NotContains(t, body, "secret")

		encoded, err := json.Marshal(map[string]string{"key": key})
		require.NoError(t, err)
		status, _ = p.do(http.MethodPost, "/api/files/resend", string(encoded))
		require.Equal(t, http.StatusForbidden, status, key)
	}
	require.Empty(t, eventsOfType(p.state().Events, contract.EventFileResent))

	missing := contract.PurchaseOrderKey(instance, order)
	status, _ := p.do(http.MethodGet, "/api/files?key="+url.QueryEscape(missing), "")
	require.Equal(t, http.StatusNotFound, status)
	status, _ = p.do(http.MethodPost, "/api/files/resend", `{"key":"`+missing+`"}`)
	require.Equal(t, http.StatusNotFound, status)
}

func TestFileContentEqualsTheObject(t *testing.T) {
	p := newPanel(t)
	files := map[string]string{
		contract.PurchaseOrderKey(instance, order):  "ISA*850~\n<script>alert(1)</script>~\n",
		contract.AcknowledgmentKey(instance, order): "ISA*855~\nACK*IA*5*EA~\n",
	}
	for key, content := range files {
		p.put(key, content)

		status, body := p.do(http.MethodGet, "/api/files?key="+url.QueryEscape(key), "")

		require.Equal(t, http.StatusOK, status)
		require.Equal(t, content, body)
	}
}

func notification(t *testing.T, key string) string {
	t.Helper()
	body, err := json.Marshal(contract.S3Notification{Records: []contract.S3Record{{
		EventSource: "aws:s3",
		EventName:   "ObjectCreated:Put",
		S3:          contract.S3Entity{Object: contract.S3Object{Key: url.QueryEscape(key)}},
	}}})
	require.NoError(t, err)
	return string(body)
}

func TestDeadLetterIsRecordedOnce(t *testing.T) {
	p := newPanel(t)
	broken := contract.NewBrokenFileKey(instance, time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))
	acknowledgment := contract.AcknowledgmentKey(instance, order)
	queue := &fakeQueue{letters: []DeadLetter{
		{MessageID: "broken", Body: notification(t, broken)},
		{MessageID: "old", Body: notification(t, contract.PurchaseOrderKey(earlier, order))},
		{MessageID: "garbage", Body: "not JSON"},
		{MessageID: "test", Body: `{"Event":"s3:TestEvent","Bucket":"b"}`},
	}}
	// More messages than one receive returns.
	for i := range 8 {
		queue.letters = append(queue.letters, DeadLetter{MessageID: "filler-" + string(rune('a'+i)), Body: "x"})
	}
	queue.letters = append(queue.letters, DeadLetter{MessageID: "ack", Body: notification(t, acknowledgment)})
	watcher := NewWatcher(queue, p.objects, instance, 3*time.Second)

	require.NoError(t, watcher.Poll(context.Background()))
	first := eventsOfType(p.state().Events, contract.EventDeadLettered)
	require.NoError(t, watcher.Poll(context.Background()))
	// A restarted panel has no memory but finds the events.
	restarted := NewWatcher(queue, p.objects, instance, 3*time.Second)
	restarted.now = func() time.Time { return time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC) }
	require.NoError(t, restarted.Poll(context.Background()))

	state := p.state()
	recorded := eventsOfType(state.Events, contract.EventDeadLettered)
	require.Len(t, recorded, 2)
	require.Equal(t, first, recorded)
	var keys []string
	for _, letter := range state.DeadLetters {
		keys = append(keys, letter.Key)
	}
	require.ElementsMatch(t, []string{broken, acknowledgment}, keys)
	for _, event := range recorded {
		require.Equal(t, contract.SourcePanel, event.Source)
		if event.Key == acknowledgment {
			require.Equal(t, order, event.OrderNumber)
		}
	}
	for _, visibility := range queue.visibilities {
		require.Equal(t, 2*time.Second, visibility)
	}
}

func TestDefaultRefresh(t *testing.T) {
	cfg, err := configFromEnv(env(map[string]string{contract.EnvInstanceID: instance}))
	require.NoError(t, err)
	require.Equal(t, Config{InstanceID: instance, RefreshSeconds: 3, TemporalUIURL: "http://localhost:8233"}, cfg)
	require.Equal(t, 3, newPanel(t).state().Config.RefreshSeconds)

	cfg, err = configFromEnv(env(map[string]string{
		contract.EnvInstanceID:          instance,
		contract.EnvPanelRefreshSeconds: "10",
		contract.EnvTemporalUIURL:       "http://localhost:9000",
	}))
	require.NoError(t, err)
	require.Equal(t, 10, cfg.RefreshSeconds)
	require.Equal(t, "http://localhost:9000", cfg.TemporalUIURL)

	for _, bad := range []string{"0", "-1", "soon"} {
		_, err = configFromEnv(env(map[string]string{contract.EnvInstanceID: instance, contract.EnvPanelRefreshSeconds: bad}))
		require.Error(t, err, bad)
	}
	_, err = configFromEnv(env(nil))
	require.Error(t, err, "the instance id is required")
}

func TestPageHasTheControls(t *testing.T) {
	status, page := newPanel(t).do(http.MethodGet, "/", "")
	require.Equal(t, http.StatusOK, status)

	for _, wanted := range []string{
		"<h2>Retailer</h2>", "<h2>Supplier</h2>",
		`id="sku"`, `id="quantity"`, "Send 850",
		`button("Accept"`, `button("Accept with changes"`, `button("Reject"`,
		"accepted <= 0 || accepted >= ordered", "ordered <= 1", "change.disabled = unchangeable",
		"Send broken file", "Resend same file", "DEAD-LETTERED",
		`<pre id="viewer-content">`, "textContent",
		"<h2>Timeline</h2>", "setTimeout(refreshForever, refreshSeconds * 1000)",
		`id="webui-link"`, "Temporal Web UI",
		`"REMINDER: order " + order.orderNumber`,
	} {
		require.Contains(t, page, wanted)
	}
	require.NotContains(t, page, "innerHTML")
	// No external asset and no framework: scripts and styles are inline, and the
	// only address is the link to the Web UI.
	require.NotRegexp(t, regexp.MustCompile(`<script[^>]+src=|<link[\s>]|@import|url\(`), page)
	addresses := regexp.MustCompile(`(?:src|href)="([^"]*)"`).FindAllStringSubmatch(page, -1)
	require.Len(t, addresses, 1)
	require.Equal(t, "http://localhost:8233", addresses[0][1])
}

func TestCrossSitePostIsRefused(t *testing.T) {
	p := newPanel(t)
	request, err := http.NewRequest(http.MethodPost, p.url+"/api/broken", strings.NewReader(`{}`))
	require.NoError(t, err)
	request.Header.Set("Sec-Fetch-Site", "cross-site")

	response, err := http.DefaultClient.Do(request)

	require.NoError(t, err)
	response.Body.Close()
	require.Equal(t, http.StatusForbidden, response.StatusCode)
	require.Empty(t, p.state().Files)
}

func TestTemporalClient(t *testing.T) {
	sdk := &mocks.Client{}
	t.Cleanup(func() { sdk.AssertExpectations(t) })
	start := contract.RetailerStart{OrderNumber: order, SKU: "WIDGET-1", Quantity: 5}
	sdk.On("ExecuteWorkflow", mock.Anything, client.StartWorkflowOptions{
		ID:                                       "retailer-po-" + order,
		TaskQueue:                                "retailer",
		WorkflowIDReusePolicy:                    enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
		WorkflowExecutionErrorWhenAlreadyStarted: true,
	}, "RetailerWorkflow", start).Return(&mocks.WorkflowRun{}, nil).Once()
	decision := contract.SupplierDecision{Decision: contract.DecisionAccept}
	sdk.On("SignalWorkflow", mock.Anything, "supplier-po-"+order, "", "decision", decision).Return(nil).Once()
	sdk.On("SignalWorkflow", mock.Anything, "supplier-po-"+order, "", "decision", decision).
		Return(serviceerror.NewNotFound("completed")).Once()
	temporal := &temporalClient{client: sdk}

	require.NoError(t, temporal.StartRetailer(context.Background(), start))
	require.NoError(t, temporal.SignalDecision(context.Background(), order, decision))
	require.ErrorIs(t, temporal.SignalDecision(context.Background(), order, decision), errWorkflowNotFound)
}
