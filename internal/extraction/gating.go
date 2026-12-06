package extraction

import "slices"

// GatingItem is one document the ask for missing documents may require (ADR 0025): the item of
// the wording's claim-document list (clause 28.2(b), page 18) it comes from, the page types
// that show it, and whether it is always required or only above the KYC limit.
type GatingItem struct {
	// Numeral is the item's number in the wording's list ("i", "iv", ...).
	Numeral string
	// Asked is the page type a request names for it; Shown is every type that satisfies it.
	Asked PageType
	Shown []PageType
	// KYC items are required only when the claimed amount is over KYCThresholdPaise.
	OverKYCLimit bool
}

// GatingList is the list the ask uses, in the order a request names its types. It needs only
// page types and the claimed amount, so it runs before extraction and calls no model.
// A test holds each item's types to the transcribed list in rulepacks.
var GatingList = []GatingItem{
	{Numeral: "i", Asked: PageClaimForm, Shown: []PageType{PageClaimForm}},
	{Numeral: "iv", Asked: PageHospitalBill, Shown: []PageType{PageHospitalBill, PagePharmacyBill}},
	{Numeral: "v", Asked: PagePaymentReceipt, Shown: []PageType{PagePaymentReceipt}},
	{Numeral: "vi", Asked: PageDischargeSummary, Shown: []PageType{PageDischargeSummary}},
	{Numeral: "xii", Asked: PageKYC, Shown: []PageType{PageKYC}, OverKYCLimit: true},
}

// GatingMissing lists the page types to ask for: each gating item that no part of the packet
// shows, named by the type a request uses. The KYC item counts only when the claimed amount is
// over ₹1 lakh, a proxy for the wording's "claim liability" that can over-ask and never miss
// (ADR 0025). A packet that has everything gets nil.
func GatingMissing(present []PageType, claimedPaise int64) []PageType {
	var out []PageType
	for _, it := range GatingList {
		if it.OverKYCLimit && claimedPaise <= KYCThresholdPaise {
			continue
		}
		shown := false
		for _, t := range it.Shown {
			if slices.Contains(present, t) {
				shown = true
				break
			}
		}
		if !shown {
			out = append(out, it.Asked)
		}
	}
	return out
}
