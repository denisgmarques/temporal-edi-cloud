package main

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"go.temporal.io/sdk/temporal"

	"temporal-edi-cloud/internal/contract"
	"temporal-edi-cloud/internal/events"
	"temporal-edi-cloud/internal/store"
	"temporal-edi-cloud/internal/x12"
)

const (
	defaultResponseDeadline = 600 * time.Second
	defaultReminderAfter    = 300 * time.Second
)

// Timers are the two waiting limits of the retailer workflow, both counted from
// the moment the 850 was written.
type Timers struct {
	ResponseDeadline time.Duration
	ReminderAfter    time.Duration
}

// TimersFromEnv reads the timers, given in seconds, applying the defaults to
// unset variables. The reminder must come before the deadline.
func TimersFromEnv(getenv func(string) string) (Timers, error) {
	deadline, err := seconds(getenv, contract.EnvRetailerResponseDeadlineSeconds, defaultResponseDeadline)
	if err != nil {
		return Timers{}, err
	}
	reminder, err := seconds(getenv, contract.EnvRetailerReminderAfterSeconds, defaultReminderAfter)
	if err != nil {
		return Timers{}, err
	}
	if reminder >= deadline {
		return Timers{}, fmt.Errorf("%s (%s) must be less than %s (%s)",
			contract.EnvRetailerReminderAfterSeconds, reminder,
			contract.EnvRetailerResponseDeadlineSeconds, deadline)
	}
	return Timers{ResponseDeadline: deadline, ReminderAfter: reminder}, nil
}

func seconds(getenv func(string) string, name string, fallback time.Duration) (time.Duration, error) {
	text := getenv(name)
	if text == "" {
		return fallback, nil
	}
	value, err := strconv.ParseInt(text, 10, 32)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("%s must be a positive number of seconds, got %q", name, text)
	}
	return time.Duration(value) * time.Second, nil
}

// Activities are the side effects of the retailer workflow, comparable to the
// Java delegates or job workers behind Camunda service tasks.
type Activities struct {
	objects    store.ObjectStore
	events     *events.Log
	instanceID string
	timers     Timers
}

// NewActivities returns the activities of one lab instance.
func NewActivities(objects store.ObjectStore, instanceID string, timers Timers) *Activities {
	return &Activities{objects: objects, events: events.NewLog(objects), instanceID: instanceID, timers: timers}
}

// LoadTimers returns the configured timers. It runs as a local activity.
func (a *Activities) LoadTimers(context.Context) (Timers, error) {
	return a.timers, nil
}

// Write850 writes the purchase order and returns its key. The key and the bytes
// depend only on the input, so a retry rewrites the same file.
func (a *Activities) Write850(ctx context.Context, order x12.PurchaseOrder) (string, error) {
	content, err := x12.Build850(order)
	if err != nil {
		// Retrying cannot fix invalid input.
		return "", temporal.NewNonRetryableApplicationError(err.Error(), "InvalidPurchaseOrder", err)
	}
	key := contract.PurchaseOrderKey(a.instanceID, order.OrderNumber)
	if err := a.objects.Put(ctx, key, content); err != nil {
		return "", err
	}
	return key, nil
}

// RecordEvent adds an event to the timeline.
func (a *Activities) RecordEvent(ctx context.Context, event contract.Event) error {
	return a.events.Write(ctx, a.instanceID, event)
}
