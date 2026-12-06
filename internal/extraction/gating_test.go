package extraction_test

import (
	"slices"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

func TestGatingMissing(t *testing.T) {
	all := []extraction.PageType{extraction.PageClaimForm, extraction.PageHospitalBill, extraction.PagePaymentReceipt, extraction.PageDischargeSummary}
	tests := []struct {
		name    string
		present []extraction.PageType
		claimed int64
		want    []extraction.PageType
	}{
		{"nothing", nil, 1_000_00, []extraction.PageType{"claim_form", "hospital_bill", "payment_receipt", "discharge_summary"}},
		{"everything", all, 1_000_00, nil},
		{"a pharmacy bill shows the bills", []extraction.PageType{"claim_form", "pharmacy_bill", "payment_receipt", "discharge_summary"}, 1_000_00, nil},
		{"the limit itself needs no KYC", all, extraction.KYCThresholdPaise, nil},
		{"a paisa over asks for KYC", all, extraction.KYCThresholdPaise + 1, []extraction.PageType{"kyc"}},
		{"KYC shown", append(slices.Clone(all), extraction.PageKYC), 5_00_000_00, nil},
		{"other pages show nothing", []extraction.PageType{"other", "photo_id", "prescription"}, 1_000_00, []extraction.PageType{"claim_form", "hospital_bill", "payment_receipt", "discharge_summary"}},
		{"a missing form and KYC", []extraction.PageType{"hospital_bill", "payment_receipt", "discharge_summary"}, 2_00_000_00, []extraction.PageType{"claim_form", "kyc"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := extraction.GatingMissing(tt.present, tt.claimed); !slices.Equal(got, tt.want) {
				t.Errorf("GatingMissing = %v, want %v", got, tt.want)
			}
		})
	}
}

// The gating list is read off the wording's transcribed list: each item's page types are the
// transcription's, the first of them is what a request names, and every type is one the page
// classifier knows (ADR 0025).
func TestGatingListMatchesTheTranscription(t *testing.T) {
	d, err := rulepacks.DocumentsFor("GODHLIP24179V022324")
	if err != nil {
		t.Fatal(err)
	}
	l, ok := d.List("claim-documents")
	if !ok {
		t.Fatal("no claim-documents list")
	}
	known := map[extraction.PageType]bool{}
	for _, pt := range extraction.PageTypes() {
		known[pt] = true
	}
	for _, g := range extraction.GatingList {
		var item *rulepacks.DocumentItem
		for i := range l.Items {
			if l.Items[i].Numeral == g.Numeral {
				item = &l.Items[i]
			}
		}
		if item == nil || !item.Checkable {
			t.Errorf("item %s: not a checkable item of the transcription", g.Numeral)
			continue
		}
		var shown []string
		for _, s := range g.Shown {
			shown = append(shown, string(s))
			if !known[s] {
				t.Errorf("item %s: %q is not a page type", g.Numeral, s)
			}
		}
		if !slices.Equal(shown, item.PageTypes) {
			t.Errorf("item %s shows %v, the transcription maps %v", g.Numeral, shown, item.PageTypes)
		}
		if string(g.Asked) != item.PageTypes[0] {
			t.Errorf("item %s asks for %s, the transcription's first type is %s", g.Numeral, g.Asked, item.PageTypes[0])
		}
	}
}

// ClaimDocuments are the transcribed list's eleven checkable items, with its page types, and the
// gating list is the subset of them ADR 0025 asks for.
func TestClaimDocumentsAreTheTranscriptionsCheckableItems(t *testing.T) {
	d, err := rulepacks.DocumentsFor("GODHLIP24179V022324")
	if err != nil {
		t.Fatal(err)
	}
	l, _ := d.List("claim-documents")
	var checkable []rulepacks.DocumentItem
	for _, it := range l.Items {
		if it.Checkable {
			checkable = append(checkable, it)
		}
	}
	if len(checkable) != len(extraction.ClaimDocuments) {
		t.Fatalf("%d checkable items in the transcription, %d in ClaimDocuments", len(checkable), len(extraction.ClaimDocuments))
	}
	for i, it := range checkable {
		c := extraction.ClaimDocuments[i]
		var shown []string
		for _, s := range c.Shown {
			shown = append(shown, string(s))
		}
		if c.Numeral != it.Numeral || !slices.Equal(shown, it.PageTypes) {
			t.Errorf("item %d: ClaimDocuments has %s %v, the transcription %s %v", i, c.Numeral, shown, it.Numeral, it.PageTypes)
		}
	}
	for _, g := range extraction.GatingList {
		if !slices.ContainsFunc(extraction.ClaimDocuments, func(c extraction.ClaimDocument) bool { return c.Numeral == g.Numeral }) {
			t.Errorf("gating item %s is not a claim document", g.Numeral)
		}
	}
}

func TestChecklistV2(t *testing.T) {
	present := []extraction.PageType{"claim_form", "prescription", "pharmacy_bill", "payment_receipt", "discharge_summary", "ot_notes"}
	items := extraction.ChecklistV2(present, extraction.ContextV2{Surgery: true, KYCAmountPaise: extraction.KYCThresholdPaise})
	got := map[string]extraction.ItemV2{}
	for _, it := range items {
		got[it.Numeral] = it
	}
	if len(items) != 11 {
		t.Fatalf("%d items, want 11", len(items))
	}
	for numeral, want := range map[string][2]bool{ // required, present
		"i": {true, true}, "ii": {true, false}, "iii": {true, true}, "iv": {true, true}, "v": {true, true}, "vi": {true, true},
		"vii": {false, false}, "viii": {true, true}, "ix": {false, false}, "xi": {true, false}, "xii": {false, false},
	} {
		if got[numeral].Required != want[0] || got[numeral].Present != want[1] {
			t.Errorf("item %s: required %v present %v, want %v", numeral, got[numeral].Required, got[numeral].Present, want)
		}
	}
	over := extraction.ChecklistV2(present, extraction.ContextV2{KYCAmountPaise: extraction.KYCThresholdPaise + 1, InvestigationBilled: true, ImplantBilled: true})
	if !over[10].Required || over[10].Numeral != "xii" || !over[6].Required || !over[8].Required || over[7].Required {
		t.Errorf("conditions: %+v", over)
	}
}
