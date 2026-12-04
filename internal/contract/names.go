// Package contract holds what the Go applications must agree on with each other
// and with the Java supplier: names, S3 keys, purchase order numbers, JSON
// payloads (see asyncapi.yaml) and timeline events.
package contract

// Resource names.
const (
	Prefix              = "temporal-edi-cloud"
	InboundQueueName    = Prefix + "-inbound"
	DeadLetterQueueName = Prefix + "-dlq"
)

// Temporal names. A task queue is roughly a Camunda job type: workers poll it.
const (
	Namespace = "default"

	RetailerWorkflowType = "RetailerWorkflow"
	SupplierWorkflowType = "SupplierWorkflow"

	RetailerTaskQueue = "retailer"
	SupplierTaskQueue = "supplier"

	// Signals are the Temporal counterpart of Camunda message correlation.
	Ack855SignalName   = "ack855"
	DecisionSignalName = "decision"

	// ContentSHA256MemoKey is the supplier workflow memo that holds the hash of
	// the 850 that started it, used to tell a duplicate from a reused number.
	ContentSHA256MemoKey = "contentSha256"
)

// Environment variables read by the applications.
const (
	EnvAWSRegion                       = "AWS_REGION"
	EnvBucket                          = "LAB_BUCKET"
	EnvInstanceID                      = "LAB_INSTANCE_ID"
	EnvDeadLetterQueueURL              = "LAB_DLQ_URL"
	EnvTemporalAddress                 = "TEMPORAL_ADDRESS"
	EnvRetailerResponseDeadlineSeconds = "RETAILER_RESPONSE_DEADLINE_SECONDS"
	EnvRetailerReminderAfterSeconds    = "RETAILER_REMINDER_AFTER_SECONDS"
	EnvSupplierDecisionDeadlineSeconds = "SUPPLIER_DECISION_DEADLINE_SECONDS"
	EnvPanelRefreshSeconds             = "PANEL_REFRESH_SECONDS"
	EnvTemporalUIURL                   = "TEMPORAL_UI_URL"
)

// RetailerWorkflowID is the business key of the retailer side of an order.
func RetailerWorkflowID(orderNumber string) string {
	return "retailer-po-" + orderNumber
}

// SupplierWorkflowID is the business key of the supplier side of an order.
func SupplierWorkflowID(orderNumber string) string {
	return "supplier-po-" + orderNumber
}
