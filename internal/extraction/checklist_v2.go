package extraction

import "slices"

// ClaimDocument is one checkable item of the wording's list of claim documents (clause 28.2(b),
// page 18, ADR 0025): its numeral, the page types that show it, and the page type a request names.
// A test holds the table to the transcription in rulepacks.
type ClaimDocument struct {
	Numeral string
	Shown   []PageType
}

// ClaimDocuments are the eleven checkable items, in the wording's order. Items x, xiii and xiv
// aren't checkable by page type.
var ClaimDocuments = []ClaimDocument{
	{"i", []PageType{PageClaimForm}},
	{"ii", []PageType{PagePhotoID}},
	{"iii", []PageType{PageAdmissionAdvice, PagePrescription}},
	{"iv", []PageType{PageHospitalBill, PagePharmacyBill}},
	{"v", []PageType{PagePaymentReceipt}},
	{"vi", []PageType{PageDischargeSummary}},
	{"vii", []PageType{PageInvestigationReport}},
	{"viii", []PageType{PageOTNotes}},
	{"ix", []PageType{PageImplantInvoice}},
	{"xi", []PageType{PageBankDetails}},
	{"xii", []PageType{PageKYC}},
}

// ContextV2 is what checklist_v2 needs to know about the claim beyond its pages.
type ContextV2 struct {
	// Surgery: the claim is for an operation (item viii).
	Surgery bool
	// ImplantBilled: an implant is billed (item ix).
	ImplantBilled bool
	// InvestigationBilled: the bills charge for an investigation or diagnostic test (item vii).
	InvestigationBilled bool
	// KYCAmountPaise is the amount the KYC condition is judged on: the computed payable where the
	// engine has computed one, else the claimed amount (item xii, ADR 0025).
	KYCAmountPaise int64
}

// ItemV2 is one item of checklist_v2: whether the claim requires it and whether a part shows it.
type ItemV2 struct {
	Numeral  string `json:"numeral"`
	Required bool   `json:"required"`
	Present  bool   `json:"present"`
}

// ChecklistV2 lists the eleven checkable items of the wording's claim-document list, each with
// whether this claim requires it and whether the packet shows it. Items i to vi and xi are
// required of every claim; vii, viii, ix and xii by the claim's context: an investigation
// billed, surgery, an implant billed, and an amount over ₹1 lakh. checklist_v2 is scored beside
// v1 and doesn't gate the ask (ADR 0025).
func ChecklistV2(present []PageType, c ContextV2) []ItemV2 {
	out := make([]ItemV2, len(ClaimDocuments))
	for i, d := range ClaimDocuments {
		required := true
		switch d.Numeral {
		case "vii":
			required = c.InvestigationBilled
		case "viii":
			required = c.Surgery
		case "ix":
			required = c.ImplantBilled
		case "xii":
			required = c.KYCAmountPaise > KYCThresholdPaise
		}
		out[i] = ItemV2{Numeral: d.Numeral, Required: required,
			Present: slices.ContainsFunc(d.Shown, func(t PageType) bool { return slices.Contains(present, t) })}
	}
	return out
}
