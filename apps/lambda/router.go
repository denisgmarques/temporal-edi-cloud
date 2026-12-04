package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"time"

	awsevents "github.com/aws/aws-lambda-go/events"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"

	"temporal-edi-cloud/internal/contract"
	"temporal-edi-cloud/internal/events"
	"temporal-edi-cloud/internal/store"
	"temporal-edi-cloud/internal/x12"
)

// messageTimeout limits the work on one message, so that a batch of five stays
// within the timeout of the Lambda.
const messageTimeout = 3 * time.Second

var (
	errAlreadyStarted   = errors.New("the workflow id was already used")
	errWorkflowNotFound = errors.New("workflow not found")
	// errNoResult marks a closed workflow that failed, was terminated or
	// cancelled, and therefore has no result.
	errNoResult = errors.New("the workflow closed without a result")
)

type workflowState int

const (
	workflowRunning workflowState = iota + 1
	workflowClosed
)

// Temporal is what the router needs from the Temporal client.
type Temporal interface {
	// StartSupplier returns errAlreadyStarted when the order was started before,
	// whether that workflow is still running or not.
	StartSupplier(ctx context.Context, input contract.SupplierStart, contentSHA256 string) error
	// SupplierContentSHA256 is the hash of the 850 that started the workflow.
	SupplierContentSHA256(ctx context.Context, orderNumber string) (string, error)
	// RetailerState returns errWorkflowNotFound for an unknown order.
	RetailerState(ctx context.Context, orderNumber string) (workflowState, error)
	// SignalRetailer returns errWorkflowNotFound when no workflow is running.
	SignalRetailer(ctx context.Context, orderNumber string, signal contract.Ack855Signal) error
	// RetailerResult is the result of a closed workflow.
	RetailerResult(ctx context.Context, orderNumber string) (contract.RetailerResult, error)
}

// supplierStartOptions make the order number the business key: Temporal refuses
// a second start with the same id, also after the first workflow completed.
func supplierStartOptions(orderNumber, contentSHA256 string) client.StartWorkflowOptions {
	return client.StartWorkflowOptions{
		ID:                                       contract.SupplierWorkflowID(orderNumber),
		TaskQueue:                                contract.SupplierTaskQueue,
		WorkflowIDReusePolicy:                    enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
		WorkflowExecutionErrorWhenAlreadyStarted: true,
		Memo:                                     map[string]any{contract.ContentSHA256MemoKey: contentSHA256},
	}
}

// Router turns S3 notifications into Temporal calls. Delivery is "at least
// once", so every path must tolerate a repeated message.
type Router struct {
	objects  store.ObjectStore
	events   *events.Log
	temporal Temporal
	now      func() time.Time
}

// NewRouter returns a router that reads files from objects.
func NewRouter(objects store.ObjectStore, temporal Temporal) *Router {
	return &Router{objects: objects, events: events.NewLog(objects), temporal: temporal, now: time.Now}
}

// Handle processes a batch. Only the failed messages are reported back: SQS
// delivers them again and moves them to the dead-letter queue after too many
// attempts. The other messages are deleted.
func (r *Router) Handle(ctx context.Context, batch awsevents.SQSEvent) (awsevents.SQSEventResponse, error) {
	var response awsevents.SQSEventResponse
	for _, message := range batch.Records {
		if err := r.handleMessage(ctx, message); err != nil {
			log.Printf("message %s failed: %v", message.MessageId, err)
			response.BatchItemFailures = append(response.BatchItemFailures,
				awsevents.SQSBatchItemFailure{ItemIdentifier: message.MessageId})
		}
	}
	return response, nil
}

func (r *Router) handleMessage(ctx context.Context, message awsevents.SQSMessage) error {
	ctx, cancel := context.WithTimeout(ctx, messageTimeout)
	defer cancel()

	var testEvent contract.S3TestEvent
	var notification contract.S3Notification
	body := []byte(message.Body)
	if err := errors.Join(json.Unmarshal(body, &testEvent), json.Unmarshal(body, &notification)); err != nil {
		return fmt.Errorf("the body is not an S3 notification: %w", err)
	}
	if testEvent.Event == contract.S3TestEventName {
		return nil
	}
	if len(notification.Records) == 0 {
		return errors.New("the body is not an S3 notification: it has no records")
	}
	for i, record := range notification.Records {
		if record.EventSource != "aws:s3" || !strings.HasPrefix(record.EventName, "ObjectCreated:") {
			return fmt.Errorf("unexpected record: source %q, event %q", record.EventSource, record.EventName)
		}
		// The id of a delivery stays the same when SQS delivers the message
		// again, so its events are overwritten instead of repeated.
		delivery := fmt.Sprintf("%s-%d", message.MessageId, i)
		if err := r.route(ctx, record.S3.Object.Key, delivery); err != nil {
			return err
		}
	}
	return nil
}

// file is one delivered EDI file.
type file struct {
	key      string
	parsed   contract.FileKey
	content  []byte
	delivery string
}

func (r *Router) route(ctx context.Context, encodedKey, delivery string) error {
	// S3 encodes keys in notifications like a query string.
	key, err := url.QueryUnescape(encodedKey)
	if err != nil {
		return fmt.Errorf("decode the key %q: %w", encodedKey, err)
	}
	parsed, err := contract.ParseFileKey(key)
	if err != nil {
		return err
	}
	content, err := r.objects.Get(ctx, key)
	if err != nil {
		return err
	}
	received := file{key: key, parsed: parsed, content: content, delivery: delivery}
	if parsed.Type == contract.PurchaseOrder {
		return r.routePurchaseOrder(ctx, received)
	}
	return r.routeAcknowledgment(ctx, received)
}

// routePurchaseOrder starts the supplier workflow of an 850, comparable to a
// Camunda message start event.
func (r *Router) routePurchaseOrder(ctx context.Context, f file) error {
	order, err := x12.Parse850(f.content)
	if err != nil {
		return fmt.Errorf("%s: %w", f.key, err)
	}
	hash := contract.ContentSHA256(f.content)
	input := contract.SupplierStart{OrderNumber: order.OrderNumber, SKU: order.SKU, Quantity: order.Quantity, SourceKey: f.key}

	err = r.temporal.StartSupplier(ctx, input, hash)
	switch {
	case err == nil:
		r.record(ctx, f, order.OrderNumber, contract.EventRouted, "850 routed: supplier workflow started")
		return nil
	case !errors.Is(err, errAlreadyStarted):
		return fmt.Errorf("start the supplier workflow of %s: %w", order.OrderNumber, err)
	}

	original, err := r.temporal.SupplierContentSHA256(ctx, order.OrderNumber)
	if err != nil {
		return fmt.Errorf("describe the supplier workflow of %s: %w", order.OrderNumber, err)
	}
	if original == hash {
		r.record(ctx, f, order.OrderNumber, contract.EventDuplicateIgnored, "850 delivered again: ignored")
	} else {
		r.record(ctx, f, order.OrderNumber, contract.EventIgnored, "850 reuses an order number with other content: ignored")
	}
	return nil
}

// routeAcknowledgment signals the retailer workflow of an 855, comparable to
// Camunda message correlation by business key.
func (r *Router) routeAcknowledgment(ctx context.Context, f file) error {
	ack, err := x12.Parse855(f.content)
	if err != nil {
		return fmt.Errorf("%s: %w", f.key, err)
	}
	number := ack.OrderNumber
	hash := contract.ContentSHA256(f.content)

	// An unknown order fails the message, which ends in the dead-letter queue.
	state, err := r.temporal.RetailerState(ctx, number)
	if err != nil {
		return fmt.Errorf("describe the retailer workflow of %s: %w", number, err)
	}
	if state == workflowRunning {
		signal := contract.Ack855Signal{
			OrderNumber:   number,
			AckType:       ack.AckType,
			Lines:         []contract.AckLine{ack.Line},
			SourceKey:     f.key,
			ContentSHA256: hash,
		}
		err := r.temporal.SignalRetailer(ctx, number, signal)
		if err == nil {
			r.record(ctx, f, number, contract.EventRouted, "855 routed: retailer workflow signaled")
			return nil
		}
		if !errors.Is(err, errWorkflowNotFound) {
			return fmt.Errorf("signal the retailer workflow of %s: %w", number, err)
		}
		// The workflow may have ended between the two calls.
		state, err = r.temporal.RetailerState(ctx, number)
		if err != nil {
			return fmt.Errorf("describe the retailer workflow of %s: %w", number, err)
		}
		if state != workflowClosed {
			return fmt.Errorf("the retailer workflow of %s did not accept the signal", number)
		}
	}

	result, err := r.temporal.RetailerResult(ctx, number)
	if err != nil && !errors.Is(err, errNoResult) {
		return fmt.Errorf("read the result of the retailer workflow of %s: %w", number, err)
	}
	if err == nil && result.AckSHA256 == hash {
		r.record(ctx, f, number, contract.EventDuplicateIgnored, "855 delivered again: it was already applied")
	} else {
		r.record(ctx, f, number, contract.EventIgnored, "855 ignored: the retailer workflow has already ended")
	}
	return nil
}

// record adds a timeline event under the instance that wrote the file. A failure
// is only logged: the routing itself already happened.
func (r *Router) record(ctx context.Context, f file, orderNumber, eventType, message string) {
	event := contract.Event{
		ID:          orderNumber + "-" + contract.SourceRouter + "-" + eventType + "-" + f.delivery,
		Time:        r.now().UTC(),
		Source:      contract.SourceRouter,
		Type:        eventType,
		Message:     message,
		OrderNumber: orderNumber,
		Key:         f.key,
	}
	if err := r.events.Write(ctx, f.parsed.InstanceID, event); err != nil {
		log.Printf("event %s was not recorded: %v", event.ID, err)
	}
}
