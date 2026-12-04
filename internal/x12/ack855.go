package x12

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"temporal-edi-cloud/internal/contract"
)

// Acknowledgment type codes (BAK02).
const (
	AckAccepted    = "AD"
	AckChanged     = "AC"
	AckRejected    = "RD"
	AckRejectedAlt = "RJ"
)

// Line status codes (ACK01).
const (
	LineAccepted        = "IA"
	LineQuantityChanged = "IQ"
	LineRejected        = "IR"
)

// Acknowledgment is the content of an 855.
type Acknowledgment struct {
	OrderNumber string
	AckType     string // BAK02
	// Line echoes the ordered line and states what happened to it.
	Line contract.AckLine
	// CreatedAt is written with minute precision, in UTC.
	CreatedAt time.Time
}

// Build855 renders an acknowledgment. Codes are written as given.
func Build855(ack Acknowledgment) ([]byte, error) {
	if err := checkIdentifiers(ack.OrderNumber, ack.Line.SKU); err != nil {
		return nil, fmt.Errorf("build 855: %w", err)
	}
	if !validCode(ack.AckType) || !validCode(ack.Line.StatusCode) {
		return nil, fmt.Errorf("build 855: invalid code: BAK02 %q, ACK01 %q", ack.AckType, ack.Line.StatusCode)
	}
	body := []segment{
		{"BAK", "00", ack.AckType, ack.OrderNumber, ack.CreatedAt.UTC().Format("20060102")},
		orderLine(ack.Line.SKU, ack.Line.OrderedQuantity),
		{"ACK", ack.Line.StatusCode, strconv.Itoa(ack.Line.AcknowledgedQuantity), "EA"},
		{"CTT", "1"},
	}
	return build(kind855, ack.OrderNumber, ack.CreatedAt, body), nil
}

// Parse855 reads an acknowledgment. Unknown codes are readable; an error means
// the file is unusable.
func Parse855(content []byte) (Acknowledgment, error) {
	ack, err := parse855(content)
	if err != nil {
		return Acknowledgment{}, fmt.Errorf("unusable %s: %w", contract.Acknowledgment, err)
	}
	return ack, nil
}

func parse855(content []byte) (Acknowledgment, error) {
	body, createdAt, err := parse(kind855, content, "BAK", "PO1", "ACK", "CTT")
	if err != nil {
		return Acknowledgment{}, err
	}
	bak, po1, line, ctt := body[0], body[1], body[2], body[3]
	sku, ordered, err := parseOrderLine(po1)
	if err != nil {
		return Acknowledgment{}, err
	}
	acknowledged, err := quantity(line, 2)
	if err != nil {
		return Acknowledgment{}, err
	}
	if err := checkLineCount(ctt); err != nil {
		return Acknowledgment{}, err
	}
	if err := checkIdentifiers(bak.element(3), sku); err != nil {
		return Acknowledgment{}, err
	}
	if bak.element(2) == "" || line.element(1) == "" {
		return Acknowledgment{}, errors.New("acknowledgment code is missing in BAK or ACK")
	}
	return Acknowledgment{
		OrderNumber: bak.element(3),
		AckType:     bak.element(2),
		Line: contract.AckLine{
			SKU:                  sku,
			OrderedQuantity:      ordered,
			StatusCode:           line.element(1),
			AcknowledgedQuantity: acknowledged,
		},
		CreatedAt: createdAt,
	}, nil
}

func validCode(code string) bool {
	return code != "" && !strings.ContainsAny(code, "*~>\r\n")
}
