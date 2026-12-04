// Package x12 builds and parses the small X12 004010 subset of the lab: the 850
// purchase order and the 855 purchase order acknowledgment, one line each.
//
// Elements are separated by "*", components by ">" and every segment ends with
// "~" and a newline. A document is nested as ISA (interchange) > GS (group) >
// ST (transaction set), closed by SE, GE and IEA.
package x12

import (
	"errors"
	"fmt"
	"hash/crc32"
	"strconv"
	"strings"
	"time"

	"temporal-edi-cloud/internal/contract"
)

const (
	elementSeparator   = "*"
	componentSeparator = ">"
	segmentTerminator  = "~"

	retailerID = "RETAILER"
	supplierID = "SUPPLIER"

	transactionControlNumber = "0001"

	// ISA is fixed width: this is its length without the terminator.
	isaLength = 105

	gsDateTime = "20060102 1504"
)

// documentKind is what differs between the envelopes of the two documents.
type documentKind struct {
	transactionSet contract.DocumentType
	functionalID   string // GS01
	sender         string
	receiver       string
}

var (
	kind850 = documentKind{contract.PurchaseOrder, "PO", retailerID, supplierID}
	kind855 = documentKind{contract.Acknowledgment, "PR", supplierID, retailerID}
)

// segment is a segment split into elements; element 0 is the segment name.
type segment []string

// element returns element i, or "" when the segment is shorter.
func (s segment) element(i int) string {
	if i < len(s) {
		return s[i]
	}
	return ""
}

// build wraps the body segments in the envelopes. The control numbers derive
// from the order number and all dates from createdAt, so the same input always
// gives the same bytes.
func build(kind documentKind, orderNumber string, createdAt time.Time, body []segment) []byte {
	at := createdAt.UTC()
	control := crc32.ChecksumIEEE([]byte(orderNumber)) % 1_000_000_000
	interchange := fmt.Sprintf("%09d", control)
	group := strconv.FormatUint(uint64(control), 10)

	segments := []segment{
		{"ISA", "00", pad("", 10), "00", pad("", 10),
			"ZZ", pad(kind.sender, 15), "ZZ", pad(kind.receiver, 15),
			at.Format("060102"), at.Format("1504"), "U", "00401", interchange, "0", "T", componentSeparator},
		{"GS", kind.functionalID, kind.sender, kind.receiver,
			at.Format("20060102"), at.Format("1504"), group, "X", "004010"},
		{"ST", string(kind.transactionSet), transactionControlNumber},
	}
	segments = append(segments, body...)
	// SE01 counts the segments from ST to SE, both included.
	segments = append(segments,
		segment{"SE", strconv.Itoa(len(body) + 2), transactionControlNumber},
		segment{"GE", "1", group},
		segment{"IEA", "1", interchange},
	)

	var out strings.Builder
	for _, s := range segments {
		out.WriteString(strings.Join(s, elementSeparator))
		out.WriteString(segmentTerminator + "\n")
	}
	return []byte(out.String())
}

func pad(s string, width int) string {
	return fmt.Sprintf("%-*s", width, s)
}

// split cuts a document into segments. Line breaks after a terminator are
// optional.
func split(content []byte) ([]segment, error) {
	parts := strings.Split(string(content), segmentTerminator)
	last := len(parts) - 1
	if strings.Trim(parts[last], "\r\n") != "" {
		return nil, errors.New("the last segment is not terminated")
	}
	segments := make([]segment, 0, last)
	for _, part := range parts[:last] {
		segments = append(segments, strings.Split(strings.TrimLeft(part, "\r\n"), elementSeparator))
	}
	return segments, nil
}

// parse checks the envelopes of a document of the given kind and that its body
// consists of exactly the named segments, in order. It returns the body and the
// time of the functional group.
func parse(kind documentKind, content []byte, names ...string) ([]segment, time.Time, error) {
	var none time.Time
	segments, err := split(content)
	if err != nil {
		return nil, none, err
	}
	// Three opening and three closing envelope segments.
	if len(segments) < 6 {
		return nil, none, errors.New("envelope segments are missing")
	}
	n := len(segments)
	isa, gs, st := segments[0], segments[1], segments[2]
	se, ge, iea := segments[n-3], segments[n-2], segments[n-1]
	for i, s := range []segment{isa, gs, st, se, ge, iea} {
		want := [...]string{"ISA", "GS", "ST", "SE", "GE", "IEA"}[i]
		if s[0] != want {
			return nil, none, fmt.Errorf("expected segment %s, found %q", want, s[0])
		}
	}

	if len(isa) != 17 || len(strings.Join(isa, elementSeparator)) != isaLength {
		return nil, none, errors.New("ISA does not have its fixed width layout")
	}
	if gs.element(1) != kind.functionalID || st.element(1) != string(kind.transactionSet) {
		return nil, none, fmt.Errorf("not an %s document: GS01 %q, ST01 %q",
			kind.transactionSet, gs.element(1), st.element(1))
	}
	if isa[13] == "" || iea.element(2) != isa[13] {
		return nil, none, errors.New("interchange control numbers of ISA and IEA do not match")
	}
	if gs.element(6) == "" || ge.element(2) != gs.element(6) {
		return nil, none, errors.New("group control numbers of GS and GE do not match")
	}
	if st.element(2) == "" || se.element(2) != st.element(2) {
		return nil, none, errors.New("transaction control numbers of ST and SE do not match")
	}
	if iea.element(1) != "1" || ge.element(1) != "1" {
		return nil, none, errors.New("IEA and GE must count exactly one group and one transaction")
	}
	// The transaction spans from ST to SE, which is all but four segments.
	if se.element(1) != strconv.Itoa(n-4) {
		return nil, none, fmt.Errorf("SE counts %q segments, found %d", se.element(1), n-4)
	}

	createdAt, err := time.Parse(gsDateTime, gs.element(4)+" "+gs.element(5))
	if err != nil {
		return nil, none, fmt.Errorf("invalid date or time in GS: %w", err)
	}

	body := segments[3 : n-3]
	found := make([]string, len(body))
	for i, s := range body {
		found[i] = s[0]
	}
	if got, want := strings.Join(found, " "), strings.Join(names, " "); got != want {
		return nil, none, fmt.Errorf("expected body segments %q, found %q", want, got)
	}
	return body, createdAt, nil
}

// quantity parses a quantity element. Zero and negative values are readable:
// rejecting them is a business decision of the supplier.
func quantity(s segment, i int) (int, error) {
	value, err := strconv.Atoi(s.element(i))
	if err != nil {
		return 0, fmt.Errorf("quantity in %s is not an integer: %q", s[0], s.element(i))
	}
	return value, nil
}

// orderLine renders the single PO1 line shared by both documents.
func orderLine(sku string, ordered int) segment {
	return segment{"PO1", "1", strconv.Itoa(ordered), "EA", "", "", "VP", sku}
}

func parseOrderLine(po1 segment) (sku string, ordered int, err error) {
	ordered, err = quantity(po1, 2)
	if err != nil {
		return "", 0, err
	}
	sku = po1.element(7)
	if po1.element(6) != "VP" || !contract.ValidSKU(sku) {
		return "", 0, errors.New("PO1 has no valid VP product number")
	}
	return sku, ordered, nil
}

func checkLineCount(ctt segment) error {
	if ctt.element(1) != "1" {
		return fmt.Errorf("CTT counts %q lines, found 1", ctt.element(1))
	}
	return nil
}

func checkIdentifiers(orderNumber, sku string) error {
	if !contract.ValidOrderNumber(orderNumber) {
		return fmt.Errorf("invalid purchase order number: %q", orderNumber)
	}
	if !contract.ValidSKU(sku) {
		return fmt.Errorf("invalid SKU: %q", sku)
	}
	return nil
}
