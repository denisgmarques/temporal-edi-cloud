package contract

import (
	"strconv"
	"time"
)

// Event sources.
const (
	SourceRetailer = "retailer"
	SourceSupplier = "supplier"
	SourceRouter   = "router"
	SourcePanel    = "panel"
)

// Event types shown in the panel timeline.
const (
	EventOrderCreated     = "order_created"
	EventFileWritten      = "file_written"
	EventRouted           = "routed"
	EventValidated        = "validated"
	EventReserved         = "reserved"
	EventAwaitingDecision = "awaiting_decision"
	EventDecisionReceived = "decision_received"
	EventDecisionExpired  = "decision_expired"
	EventAutoRejected     = "auto_rejected"
	EventReminderAlert    = "reminder_alert"
	EventOutcome          = "outcome"
	EventDuplicateIgnored = "duplicate_ignored"
	EventIgnored          = "ignored"
	EventDecisionIgnored  = "decision_ignored"
	EventFileResent       = "file_resent"
	EventBrokenFileSent   = "broken_file_sent"
	EventDeadLettered     = "dead_lettered"
)

// Event is one timeline entry, stored as one JSON object under events/.
type Event struct {
	ID string `json:"id"`
	// Time is encoded as RFC 3339.
	Time        time.Time `json:"time"`
	Source      string    `json:"source"`
	Type        string    `json:"type"`
	Message     string    `json:"message"`
	OrderNumber string    `json:"orderNumber,omitempty"`
	Key         string    `json:"key,omitempty"`
	// Quantity is a pointer so that a quantity of 0 differs from no quantity.
	Quantity *int `json:"quantity,omitempty"`
}

// WorkflowEventID builds the deterministic id of an event recorded by a
// workflow, so that an activity retry overwrites the event instead of adding
// one. Use n > 0 to number events of a type that can repeat, otherwise 0.
func WorkflowEventID(orderNumber, source, eventType string, n int) string {
	id := orderNumber + "-" + source + "-" + eventType
	if n > 0 {
		id += "-" + strconv.Itoa(n)
	}
	return id
}
