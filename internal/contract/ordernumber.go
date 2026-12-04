package contract

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"strings"
	"time"
)

var orderNumberPattern = regexp.MustCompile(`^[A-Z0-9]{1,22}$`)

// NewOrderNumber returns "PO" + UTC yyMMddHHmmss + 6 random hex characters.
// The time and the random part keep numbers unique across EC2 instances without
// any stored sequence.
func NewOrderNumber(now time.Time) string {
	return "PO" + now.UTC().Format("060102150405") + randomHex()
}

// ValidOrderNumber reports whether s is an acceptable purchase order number.
func ValidOrderNumber(s string) bool {
	return orderNumberPattern.MatchString(s)
}

// ValidSKU reports whether s can be written into an X12 element: it is not empty
// and holds no delimiter or line break.
func ValidSKU(s string) bool {
	return s != "" && !strings.ContainsAny(s, "*~>\r\n")
}

// randomHex returns 6 random uppercase hexadecimal characters.
func randomHex() string {
	var b [3]byte
	rand.Read(b[:]) // never returns an error
	return strings.ToUpper(hex.EncodeToString(b[:]))
}
