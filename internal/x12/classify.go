package x12

import "temporal-edi-cloud/internal/contract"

// Classify decides what an 855 means for the retailer that ordered quantity
// units of sku. It is a pure function, so workflow code may call it directly.
//
// A rejection is "rejected"; an acceptance that changes nothing is "confirmed";
// anything else, including unknown codes, is "needs review".
func Classify(sku string, quantity int, ackType string, lines []contract.AckLine) contract.Outcome {
	switch ackType {
	case AckRejected, AckRejectedAlt:
		return contract.OutcomeRejected
	case AckAccepted:
		// The lab orders exactly one line.
		unchanged := contract.AckLine{
			SKU:                  sku,
			OrderedQuantity:      quantity,
			StatusCode:           LineAccepted,
			AcknowledgedQuantity: quantity,
		}
		if len(lines) == 1 && lines[0] == unchanged {
			return contract.OutcomeConfirmed
		}
	}
	return contract.OutcomeNeedsReview
}
