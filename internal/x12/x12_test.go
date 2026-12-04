package x12

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"temporal-edi-cloud/internal/contract"
)

const (
	orderNumber     = "PO261204120000A1B2C3"
	zeroOrderNumber = "PO261204120100D4E5F6"
)

var (
	orderedAt      = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	acknowledgedAt = time.Date(2026, 12, 4, 12, 3, 0, 0, time.UTC)
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", "..", "testdata", "x12", name))
	if err != nil {
		t.Fatal(err)
	}
	return content
}

var orders = map[string]PurchaseOrder{
	"850-valid.x12":         {OrderNumber: orderNumber, SKU: "WIDGET-1", Quantity: 10, CreatedAt: orderedAt},
	"850-zero-quantity.x12": {OrderNumber: zeroOrderNumber, SKU: "WIDGET-1", Quantity: 0, CreatedAt: orderedAt.Add(time.Minute)},
}

func acknowledgment(ackType, status string, quantity int) Acknowledgment {
	return Acknowledgment{
		OrderNumber: orderNumber,
		AckType:     ackType,
		Line: contract.AckLine{
			SKU: "WIDGET-1", OrderedQuantity: 10, StatusCode: status, AcknowledgedQuantity: quantity,
		},
		CreatedAt: acknowledgedAt,
	}
}

var acknowledgments = map[string]Acknowledgment{
	"855-accept.x12":       acknowledgment(AckAccepted, LineAccepted, 10),
	"855-change.x12":       acknowledgment(AckChanged, LineQuantityChanged, 6),
	"855-reject.x12":       acknowledgment(AckRejected, LineRejected, 0),
	"855-unknown-code.x12": acknowledgment("ZZ", LineAccepted, 10),
}

func TestBuild850MatchesFixturesAndRoundTrips(t *testing.T) {
	for name, order := range orders {
		t.Run(name, func(t *testing.T) {
			want := fixture(t, name)
			got, err := Build850(order)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("built:\n%s\nwant:\n%s", got, want)
			}
			parsed, err := Parse850(want)
			if err != nil {
				t.Fatal(err)
			}
			if parsed != order {
				t.Errorf("parsed %+v, want %+v", parsed, order)
			}
		})
	}
}

func TestBuild855MatchesFixturesAndRoundTrips(t *testing.T) {
	for name, ack := range acknowledgments {
		t.Run(name, func(t *testing.T) {
			want := fixture(t, name)
			got, err := Build855(ack)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("built:\n%s\nwant:\n%s", got, want)
			}
			parsed, err := Parse855(want)
			if err != nil {
				t.Fatal(err)
			}
			if parsed != ack {
				t.Errorf("parsed %+v, want %+v", parsed, ack)
			}
		})
	}
}

func TestBuildUsesUTC(t *testing.T) {
	order := orders["850-valid.x12"]
	order.CreatedAt = order.CreatedAt.In(time.FixedZone("UTC-3", -3*60*60))
	got, err := Build850(order)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, fixture(t, "850-valid.x12")) {
		t.Errorf("the time zone changed the document:\n%s", got)
	}
}

func TestEnvelopes(t *testing.T) {
	for name := range merged() {
		segments, err := split(fixture(t, name))
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, s := range segments {
			names = append(names, s[0])
		}
		all := strings.Join(names, " ")
		if !strings.HasPrefix(all, "ISA GS ST ") || !strings.HasSuffix(all, " SE GE IEA") {
			t.Errorf("%s: unexpected envelope: %s", name, all)
		}
	}
}

func merged() map[string]bool {
	names := map[string]bool{}
	for name := range orders {
		names[name] = true
	}
	for name := range acknowledgments {
		names[name] = true
	}
	return names
}

func TestNegativeQuantityIsReadable(t *testing.T) {
	order := orders["850-valid.x12"]
	order.Quantity = -3
	content, err := Build850(order)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := Parse850(content)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Quantity != -3 {
		t.Errorf("quantity %d, want -3", parsed.Quantity)
	}
}

func TestParseAcceptsSegmentsWithoutLineBreaks(t *testing.T) {
	content := bytes.ReplaceAll(fixture(t, "850-valid.x12"), []byte("\n"), nil)
	if _, err := Parse850(content); err != nil {
		t.Fatal(err)
	}
}

// edit replaces one occurrence of old in a fixture and fails if it is absent, so
// that a test case cannot silently leave the document unchanged.
func edit(t *testing.T, name, old, replacement string) []byte {
	t.Helper()
	content := string(fixture(t, name))
	if !strings.Contains(content, old) {
		t.Fatalf("%s does not contain %q", name, old)
	}
	return []byte(strings.Replace(content, old, replacement, 1))
}

func TestUnusable850(t *testing.T) {
	const valid = "850-valid.x12"
	line := "PO1*1*10*EA***VP*WIDGET-1~\n"
	cases := map[string][]byte{
		"empty":                 nil,
		"broken file":           fixture(t, "broken.x12"),
		"an 855":                fixture(t, "855-accept.x12"),
		"truncated":             edit(t, valid, "IEA*1*575240279~\n", ""),
		"unterminated":          edit(t, valid, "IEA*1*575240279~\n", "IEA*1*575240279"),
		"trailing data":         append(fixture(t, valid), "junk"...),
		"no ISA":                edit(t, valid, "ISA*", "XXX*"),
		"ISA not fixed width":   edit(t, valid, "RETAILER       ", "RETAILER"),
		"no GS":                 edit(t, valid, "GS*PO", "XX*PO"),
		"wrong functional id":   edit(t, valid, "GS*PO", "GS*PR"),
		"wrong transaction set": edit(t, valid, "ST*850", "ST*855"),
		"interchange control":   edit(t, valid, "IEA*1*575240279", "IEA*1*000000001"),
		"group control":         edit(t, valid, "GE*1*575240279", "GE*1*1"),
		"transaction control":   edit(t, valid, "SE*5*0001", "SE*5*0002"),
		"segment count":         edit(t, valid, "SE*5*", "SE*4*"),
		"group count":           edit(t, valid, "IEA*1*", "IEA*2*"),
		"transaction count":     edit(t, valid, "GE*1*", "GE*2*"),
		"line count":            edit(t, valid, "CTT*1", "CTT*2"),
		"invalid date":          edit(t, valid, "*20261204*1200*", "*20261304*1200*"),
		"missing BEG":           edit(t, valid, "BEG*00*NE*PO261204120000A1B2C3**20261204~\nPO1", "PO1"),
		"missing PO1":           edit(t, valid, line, ""),
		"missing CTT":           edit(t, valid, "CTT*1~\n", ""),
		"two PO1":               edit(t, valid, line+"CTT*1~\nSE*5*", line+line+"CTT*1~\nSE*6*"),
		"empty order number":    edit(t, valid, "*PO261204120000A1B2C3*", "**"),
		"invalid order number":  edit(t, valid, "*PO261204120000A1B2C3*", "*po/1*"),
		"quantity not integer":  edit(t, valid, "PO1*1*10*", "PO1*1*1.5*"),
		"quantity empty":        edit(t, valid, "PO1*1*10*", "PO1*1**"),
		"missing SKU":           edit(t, valid, "*VP*WIDGET-1", "*VP*"),
		"SKU with component":    edit(t, valid, "WIDGET-1", "WIDGET>1"),
		"wrong product id type": edit(t, valid, "*VP*", "*UP*"),
		"short PO1":             edit(t, valid, line, "PO1*1~\n"),
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			if order, err := Parse850(content); err == nil {
				t.Errorf("expected an error, parsed %+v", order)
			}
		})
	}
}

func TestUnusable855(t *testing.T) {
	const valid = "855-accept.x12"
	cases := map[string][]byte{
		"broken file":          fixture(t, "broken.x12"),
		"an 850":               fixture(t, "850-valid.x12"),
		"segment count":        edit(t, valid, "SE*6*", "SE*5*"),
		"group control":        edit(t, valid, "GE*1*575240279", "GE*1*1"),
		"missing BAK":          edit(t, valid, "BAK*00*AD*PO261204120000A1B2C3*20261204~\n", ""),
		"missing ACK":          edit(t, valid, "ACK*IA*10*EA~\n", ""),
		"two PO1":              edit(t, valid, "ACK*IA*10*EA~\nCTT*1~\nSE*6*", "ACK*IA*10*EA~\nPO1*2*1*EA***VP*GADGET-2~\nCTT*1~\nSE*7*"),
		"empty BAK02":          edit(t, valid, "BAK*00*AD*", "BAK*00**"),
		"empty ACK01":          edit(t, valid, "ACK*IA*", "ACK**"),
		"empty order number":   edit(t, valid, "*PO261204120000A1B2C3*", "**"),
		"ordered not integer":  edit(t, valid, "PO1*1*10*", "PO1*1*ten*"),
		"accepted not integer": edit(t, valid, "ACK*IA*10*", "ACK*IA*ten*"),
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			if ack, err := Parse855(content); err == nil {
				t.Errorf("expected an error, parsed %+v", ack)
			}
		})
	}
}

func TestBuildRefusesValuesThatBreakTheDocument(t *testing.T) {
	for _, sku := range []string{"", "A*B", "A~B", "A>B", "A\nB"} {
		order := orders["850-valid.x12"]
		order.SKU = sku
		if _, err := Build850(order); err == nil {
			t.Errorf("850 with SKU %q was built", sku)
		}
	}
	order := orders["850-valid.x12"]
	order.OrderNumber = ""
	if _, err := Build850(order); err == nil {
		t.Error("850 without order number was built")
	}
	ack := acknowledgments["855-accept.x12"]
	ack.AckType = "A*D"
	if _, err := Build855(ack); err == nil {
		t.Error("855 with a delimiter in BAK02 was built")
	}
}

func TestClassify(t *testing.T) {
	line := func(sku string, ordered int, status string, acknowledged int) []contract.AckLine {
		return []contract.AckLine{{SKU: sku, OrderedQuantity: ordered, StatusCode: status, AcknowledgedQuantity: acknowledged}}
	}
	same := line("WIDGET-1", 10, "IA", 10)
	cases := []struct {
		name    string
		ackType string
		lines   []contract.AckLine
		want    contract.Outcome
	}{
		{"accepted unchanged", "AD", same, contract.OutcomeConfirmed},
		{"rejected RD", "RD", line("WIDGET-1", 10, "IR", 0), contract.OutcomeRejected},
		{"rejected RJ", "RJ", same, contract.OutcomeRejected},
		{"changed", "AC", line("WIDGET-1", 10, "IQ", 6), contract.OutcomeNeedsReview},
		{"change type with unchanged line", "AC", same, contract.OutcomeNeedsReview},
		{"unknown type", "ZZ", same, contract.OutcomeNeedsReview},
		{"unknown line status", "AD", line("WIDGET-1", 10, "ZZ", 10), contract.OutcomeNeedsReview},
		{"line rejected", "AD", line("WIDGET-1", 10, "IR", 0), contract.OutcomeNeedsReview},
		{"other acknowledged quantity", "AD", line("WIDGET-1", 10, "IA", 9), contract.OutcomeNeedsReview},
		{"other ordered quantity", "AD", line("WIDGET-1", 9, "IA", 10), contract.OutcomeNeedsReview},
		{"other SKU", "AD", line("GADGET-2", 10, "IA", 10), contract.OutcomeNeedsReview},
		{"no lines", "AD", nil, contract.OutcomeNeedsReview},
		{"extra line", "AD", append(line("WIDGET-1", 10, "IA", 10), same...), contract.OutcomeNeedsReview},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Classify("WIDGET-1", 10, c.ackType, c.lines); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestClassifyFixtures(t *testing.T) {
	want := map[string]contract.Outcome{
		"855-accept.x12":       contract.OutcomeConfirmed,
		"855-change.x12":       contract.OutcomeNeedsReview,
		"855-reject.x12":       contract.OutcomeRejected,
		"855-unknown-code.x12": contract.OutcomeNeedsReview,
	}
	for name, outcome := range want {
		ack, err := Parse855(fixture(t, name))
		if err != nil {
			t.Fatal(err)
		}
		got := Classify("WIDGET-1", 10, ack.AckType, []contract.AckLine{ack.Line})
		if got != outcome {
			t.Errorf("%s: got %q, want %q", name, got, outcome)
		}
	}
}
