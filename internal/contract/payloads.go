package contract

import (
	"crypto/sha256"
	"encoding/hex"
)

// The JSON shapes below follow asyncapi.yaml; the Java supplier reads and writes
// the same ones. Shared samples live in testdata/contracts.

// Outcome is the final result of a retailer workflow.
type Outcome string

const (
	OutcomeConfirmed                Outcome = "confirmed"
	OutcomeRejected                 Outcome = "rejected"
	OutcomeNeedsReview              Outcome = "needs review"
	OutcomeCancelledWithoutResponse Outcome = "cancelled without response"
)

// Decision is the answer of the supplier panel user.
type Decision string

const (
	DecisionAccept            Decision = "ACCEPT"
	DecisionAcceptWithChanges Decision = "ACCEPT_WITH_CHANGES"
	DecisionReject            Decision = "REJECT"
)

// RetailerStart is the input of the retailer workflow.
type RetailerStart struct {
	OrderNumber string `json:"orderNumber"`
	SKU         string `json:"sku"`
	Quantity    int    `json:"quantity"`
}

// SupplierStart is the input of the supplier workflow.
type SupplierStart struct {
	OrderNumber string `json:"orderNumber"`
	SKU         string `json:"sku"`
	Quantity    int    `json:"quantity"`
	SourceKey   string `json:"sourceKey"`
}

// AckLine is one acknowledged order line of an 855.
type AckLine struct {
	SKU                  string `json:"sku"`
	OrderedQuantity      int    `json:"orderedQuantity"`
	StatusCode           string `json:"statusCode"`
	AcknowledgedQuantity int    `json:"acknowledgedQuantity"`
}

// Ack855Signal carries a received 855 to the retailer workflow.
type Ack855Signal struct {
	OrderNumber   string    `json:"orderNumber"`
	AckType       string    `json:"ackType"`
	Lines         []AckLine `json:"lines"`
	SourceKey     string    `json:"sourceKey"`
	ContentSHA256 string    `json:"contentSha256"`
}

// SupplierDecision is the decision signal of the supplier workflow.
type SupplierDecision struct {
	Decision Decision `json:"decision"`
	// Quantity is set only for ACCEPT_WITH_CHANGES.
	Quantity int `json:"quantity,omitempty"`
}

// RetailerResult is the result of the retailer workflow.
type RetailerResult struct {
	OrderNumber string  `json:"orderNumber"`
	Outcome     Outcome `json:"outcome"`
	// AckSHA256 is the hash of the applied 855; empty when none arrived.
	AckSHA256 string `json:"ackSha256,omitempty"`
}

// S3Notification is the SQS message body that S3 produces when an object is
// created. It is also what ends up in the dead-letter queue. AWS sends further
// fields, which are ignored.
type S3Notification struct {
	Records []S3Record `json:"Records"`
}

// S3Record describes one created object.
type S3Record struct {
	EventSource string   `json:"eventSource"`
	EventName   string   `json:"eventName"`
	S3          S3Entity `json:"s3"`
}

// S3Entity names the bucket and the object of a record.
type S3Entity struct {
	Bucket S3Bucket `json:"bucket"`
	Object S3Object `json:"object"`
}

// S3Bucket identifies a bucket.
type S3Bucket struct {
	Name string `json:"name"`
}

// S3Object identifies an object. The key is URL encoded.
type S3Object struct {
	Key string `json:"key"`
}

// S3TestEventName is the Event value of the message S3 sends once when the
// notification is configured.
const S3TestEventName = "s3:TestEvent"

// S3TestEvent is that message; it is consumed and ignored.
type S3TestEvent struct {
	Event  string `json:"Event"`
	Bucket string `json:"Bucket"`
}

// ContentSHA256 returns the lowercase hexadecimal SHA-256 of a file.
func ContentSHA256(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}
