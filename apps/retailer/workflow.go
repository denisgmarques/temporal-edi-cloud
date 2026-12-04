package main

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"

	"temporal-edi-cloud/internal/contract"
	"temporal-edi-cloud/internal/x12"
)

// RetailerWorkflow is the retailer side of one purchase order: it writes the 850
// and waits for the 855.
//
// For a Camunda reader: this function is the process definition and one
// execution of it is a process instance. Temporal persists no variables; after a
// restart it replays the recorded history through this code, so the code must be
// deterministic and everything with side effects lives in activities.
func RetailerWorkflow(ctx workflow.Context, order contract.RetailerStart) (contract.RetailerResult, error) {
	var none contract.RetailerResult
	// A nil pointer is enough to name the activity methods.
	var activities *Activities

	// An activity is like a service task. Temporal retries it until it succeeds
	// unless the error is marked as non-retryable.
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: 30 * time.Second})

	// A local activity runs inside the workflow worker and its result is stored
	// in the history: a later change of the settings does not break the replay.
	localCtx := workflow.WithLocalActivityOptions(ctx, workflow.LocalActivityOptions{StartToCloseTimeout: 5 * time.Second})
	var timers Timers
	if err := workflow.ExecuteLocalActivity(localCtx, activities.LoadTimers).Get(ctx, &timers); err != nil {
		return none, fmt.Errorf("load the timers: %w", err)
	}

	// record adds a timeline event. n numbers the types that can repeat.
	record := func(eventType string, n int, key, message string) error {
		quantity := order.Quantity
		event := contract.Event{
			ID:          contract.WorkflowEventID(order.OrderNumber, contract.SourceRetailer, eventType, n),
			Time:        workflow.Now(ctx).UTC(),
			Source:      contract.SourceRetailer,
			Type:        eventType,
			Message:     message,
			OrderNumber: order.OrderNumber,
			Key:         key,
			Quantity:    &quantity,
		}
		return workflow.ExecuteActivity(ctx, activities.RecordEvent, event).Get(ctx, nil)
	}

	created := fmt.Sprintf("Purchase order created: %d x %s", order.Quantity, order.SKU)
	if err := record(contract.EventOrderCreated, 0, "", created); err != nil {
		return none, err
	}

	var key string
	purchaseOrder := x12.PurchaseOrder{
		OrderNumber: order.OrderNumber,
		SKU:         order.SKU,
		Quantity:    order.Quantity,
		CreatedAt:   workflow.Now(ctx),
	}
	if err := workflow.ExecuteActivity(ctx, activities.Write850, purchaseOrder).Get(ctx, &key); err != nil {
		return none, fmt.Errorf("write the 850: %w", err)
	}
	if err := record(contract.EventFileWritten, 0, key, "850 written"); err != nil {
		return none, err
	}

	// A signal is like a correlated message. Signals that arrive before the
	// workflow reads them are buffered, so an early 855 is not lost.
	signals := workflow.GetSignalChannel(ctx, contract.Ack855SignalName)

	// The two timers are like timer boundary events on a receive task: the
	// reminder is non-interrupting, the deadline is interrupting.
	timerCtx, cancelTimers := workflow.WithCancel(ctx)
	var ack *contract.Ack855Signal
	var reminderDue, expired bool

	// A selector is like an event-based gateway. When several cases are ready,
	// the first one added wins: an 855 beats a timer.
	selector := workflow.NewSelector(ctx)
	selector.AddReceive(signals, func(channel workflow.ReceiveChannel, _ bool) {
		var received contract.Ack855Signal
		channel.Receive(ctx, &received)
		ack = &received
	})
	selector.AddFuture(workflow.NewTimer(timerCtx, timers.ReminderAfter), func(workflow.Future) {
		reminderDue = true
	})
	selector.AddFuture(workflow.NewTimer(timerCtx, timers.ResponseDeadline), func(workflow.Future) {
		expired = true
	})

	for ack == nil && !expired {
		selector.Select(ctx)
		if err := ctx.Err(); err != nil {
			return none, err // the workflow was cancelled
		}
		if reminderDue {
			reminderDue = false
			message := fmt.Sprintf("REMINDER: no 855 received after %s", timers.ReminderAfter)
			if err := record(contract.EventReminderAlert, 0, key, message); err != nil {
				return none, err
			}
		}
	}
	cancelTimers()

	result := contract.RetailerResult{OrderNumber: order.OrderNumber, Outcome: contract.OutcomeCancelledWithoutResponse}
	ackKey := ""
	if ack != nil {
		// Classify is a pure function, so it is safe to call in workflow code.
		result.Outcome = x12.Classify(order.SKU, order.Quantity, ack.AckType, ack.Lines)
		result.AckSHA256 = ack.ContentSHA256
		ackKey = ack.SourceKey
	}
	if err := record(contract.EventOutcome, 0, ackKey, "Outcome: "+string(result.Outcome)); err != nil {
		return none, err
	}

	// Consume the signals that are still buffered, so that a repeated delivery
	// shows up in the timeline and changes nothing. This comes last: signals can
	// arrive while the activities above run.
	eventType, message := contract.EventDuplicateIgnored, "Additional 855 ignored: the outcome is already decided"
	if ack == nil {
		eventType, message = contract.EventIgnored, "855 ignored: it arrived after the deadline"
	}
	for n := 1; ; n++ {
		var extra contract.Ack855Signal
		if !signals.ReceiveAsync(&extra) {
			return result, nil
		}
		if err := record(eventType, n, extra.SourceKey, message); err != nil {
			return none, err
		}
	}
}
