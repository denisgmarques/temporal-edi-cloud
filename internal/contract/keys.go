package contract

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// S3 key prefixes. Only the first two emit notifications.
const (
	ToSupplierPrefix = "to-supplier/"
	ToRetailerPrefix = "to-retailer/"
	EventsPrefix     = "events/"
)

// DocumentType is the X12 transaction set that a key is expected to hold.
type DocumentType string

const (
	PurchaseOrder  DocumentType = "850"
	Acknowledgment DocumentType = "855"
)

// FileKey is a parsed EDI object key.
type FileKey struct {
	// Type follows from the prefix: to-supplier/ is 850, to-retailer/ is 855.
	Type       DocumentType
	InstanceID string
	FileName   string
	// OrderNumber is empty for a broken file.
	OrderNumber string
}

var brokenFileName = regexp.MustCompile(`^broken-[0-9]{8}T[0-9]{6}Z-[A-F0-9]{6}\.x12$`)

// PurchaseOrderPrefix lists the 850 files of one instance.
func PurchaseOrderPrefix(instanceID string) string {
	return ToSupplierPrefix + instanceID + "/"
}

// AcknowledgmentPrefix lists the 855 files of one instance.
func AcknowledgmentPrefix(instanceID string) string {
	return ToRetailerPrefix + instanceID + "/"
}

// EventPrefix lists the timeline events of one instance.
func EventPrefix(instanceID string) string {
	return EventsPrefix + instanceID + "/"
}

// PurchaseOrderKey is the deterministic key of the 850 of an order.
func PurchaseOrderKey(instanceID, orderNumber string) string {
	return PurchaseOrderPrefix(instanceID) + orderNumber + "-850.x12"
}

// AcknowledgmentKey is the deterministic key of the 855 of an order.
func AcknowledgmentKey(instanceID, orderNumber string) string {
	return AcknowledgmentPrefix(instanceID) + orderNumber + "-855.x12"
}

// NewBrokenFileKey returns a new key on the 850 path for a deliberately broken
// file.
func NewBrokenFileKey(instanceID string, now time.Time) string {
	return PurchaseOrderPrefix(instanceID) +
		"broken-" + now.UTC().Format("20060102T150405Z") + "-" + randomHex() + ".x12"
}

// EventKey is the key of one timeline event.
func EventKey(instanceID, eventID string) string {
	return EventPrefix(instanceID) + eventID + ".json"
}

// ParseFileKey parses the key of an EDI file. The key must already be URL
// decoded.
func ParseFileKey(key string) (FileKey, error) {
	parts := strings.Split(key, "/")
	if len(parts) != 3 || parts[1] == "" {
		return FileKey{}, fmt.Errorf("not an EDI file key: %q", key)
	}
	parsed := FileKey{InstanceID: parts[1], FileName: parts[2]}
	switch parts[0] + "/" {
	case ToSupplierPrefix:
		parsed.Type = PurchaseOrder
		if brokenFileName.MatchString(parsed.FileName) {
			return parsed, nil
		}
	case ToRetailerPrefix:
		parsed.Type = Acknowledgment
	default:
		return FileKey{}, fmt.Errorf("not an EDI file key: %q", key)
	}
	orderNumber, found := strings.CutSuffix(parsed.FileName, "-"+string(parsed.Type)+".x12")
	if !found || !ValidOrderNumber(orderNumber) {
		return FileKey{}, fmt.Errorf("unexpected file name in EDI file key: %q", key)
	}
	parsed.OrderNumber = orderNumber
	return parsed, nil
}
