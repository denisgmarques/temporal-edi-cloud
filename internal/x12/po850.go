package x12

import (
	"fmt"
	"time"

	"temporal-edi-cloud/internal/contract"
)

// PurchaseOrder is the content of an 850.
type PurchaseOrder struct {
	OrderNumber string
	SKU         string
	Quantity    int
	// CreatedAt is written with minute precision, in UTC.
	CreatedAt time.Time
}

// Build850 renders a purchase order. Any quantity is accepted.
func Build850(order PurchaseOrder) ([]byte, error) {
	if err := checkIdentifiers(order.OrderNumber, order.SKU); err != nil {
		return nil, fmt.Errorf("build 850: %w", err)
	}
	body := []segment{
		{"BEG", "00", "NE", order.OrderNumber, "", order.CreatedAt.UTC().Format("20060102")},
		orderLine(order.SKU, order.Quantity),
		{"CTT", "1"},
	}
	return build(kind850, order.OrderNumber, order.CreatedAt, body), nil
}

// Parse850 reads a purchase order. An error means the file is unusable.
func Parse850(content []byte) (PurchaseOrder, error) {
	order, err := parse850(content)
	if err != nil {
		return PurchaseOrder{}, fmt.Errorf("unusable %s: %w", contract.PurchaseOrder, err)
	}
	return order, nil
}

func parse850(content []byte) (PurchaseOrder, error) {
	body, createdAt, err := parse(kind850, content, "BEG", "PO1", "CTT")
	if err != nil {
		return PurchaseOrder{}, err
	}
	beg, po1, ctt := body[0], body[1], body[2]
	sku, ordered, err := parseOrderLine(po1)
	if err != nil {
		return PurchaseOrder{}, err
	}
	if err := checkLineCount(ctt); err != nil {
		return PurchaseOrder{}, err
	}
	if err := checkIdentifiers(beg.element(3), sku); err != nil {
		return PurchaseOrder{}, err
	}
	return PurchaseOrder{OrderNumber: beg.element(3), SKU: sku, Quantity: ordered, CreatedAt: createdAt}, nil
}
