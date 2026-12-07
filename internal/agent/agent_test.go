package agent

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules/money"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

func ptr[T any](v T) *T { return &v }

// draft is a two-line claim of four days in a room, with a summary that
// prints the accident answer no and an onset date.
func draft() extraction.Draft {
	return extraction.Draft{
		Admission: "2026-05-01", Discharge: "2026-05-04",
		Segments:            []extraction.DraftSegment{{From: "2026-05-01", To: "2026-05-04", Kind: rules.SegmentRoom}},
		DifferentialBilling: rules.AnswerNo, BillDiscountPaise: 0,
		Claim: extraction.DraftClaim{
			Diagnosis: &extraction.Copied{Text: "Community-acquired pneumonia"},
			Accident:  ptr(false), Onset: ptr("2026-04-28"),
		},
		Lines: []extraction.DraftLine{
			{Label: "B1-L001", BillType: extraction.PageHospitalBill, ServiceDate: ptr("2026-05-01"),
				Description: extraction.Description{Text: "Room Rent"}, Quantity: ptr(int64(4)), UnitPrice: ptr(int64(200000)), Amount: ptr(int64(800000)),
				Items: []extraction.ItemCandidate{}, Flags: []string{}},
			{Label: "B1-L002", BillType: extraction.PageHospitalBill, ServiceDate: ptr("2026-05-02"),
				Description: extraction.Description{Text: "Consultant Visit"}, Quantity: ptr(int64(1)), UnitPrice: ptr(int64(300000)), Amount: ptr(int64(300000)),
				Items: []extraction.ItemCandidate{}, Flags: []string{}},
		},
		Flags: []string{},
	}
}

func classification() extraction.Classification {
	return extraction.Classification{
		Valid:     true,
		Condition: extraction.ClassifiedCondition{PreExisting: "no", Accident: "no", Confidence: 95},
		Lines: []extraction.ClassifiedLine{
			{Label: "B1-L001", Category: rules.CategoryRoomRent, Confidence: 95, ClauseIDs: []string{}},
			{Label: "B1-L002", Category: rules.CategoryProfessionalFees, Confidence: 95, ClauseIDs: []string{}},
		},
		Disagreements: []extraction.Disagreement{},
	}
}

func lists(t *testing.T) *rulepacks.Lists {
	t.Helper()
	ix := index(t)
	return ix.Lists()
}

func index(t *testing.T) *policy.Index {
	t.Helper()
	reg, err := rulepacks.Registry()
	if err != nil {
		t.Fatal(err)
	}
	ix, err := policy.ForWording(reg.Packs()[0].Wording.UIN)
	if err != nil {
		t.Fatal(err)
	}
	return ix
}

func TestFacts(t *testing.T) {
	f, err := Facts(draft(), classification(), lists(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Lines) != 2 || f.Lines[0].Amount != money.Paise(800000) || f.Lines[0].UnitPrice != 200000 || f.Lines[0].Quantity != 4 {
		t.Errorf("lines %+v: the money must be the draft's, copied", f.Lines)
	}
	if f.Lines[1].Category != rules.CategoryProfessionalFees || f.Lines[0].ServiceDate.String() != "2026-05-01" {
		t.Errorf("line facts %+v", f.Lines)
	}
	if f.Admission.String() != "2026-05-01" || len(f.Segments) != 1 || f.Condition.Onset.String() != "2026-04-28" {
		t.Errorf("stay or onset %+v", f)
	}
}

// TestFactsLeavesOutARepeatedLine: a line marked as a repeat of an earlier
// bill's isn't an engine fact, whatever the classifier said of it.
func TestFactsLeavesOutARepeatedLine(t *testing.T) {
	d := draft()
	repeat := d.Lines[0]
	repeat.Label, repeat.DuplicateOf, repeat.Flags = "B2-L001", "B1-L001", []string{extraction.FlagDuplicateLine}
	d.Lines = append(d.Lines, repeat)
	f, err := Facts(d, classification(), lists(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Lines) != 2 || f.Lines[0].ID != "B1-L001" || f.Lines[1].ID != "B1-L002" {
		t.Errorf("lines %+v: the repeat must be left out", f.Lines)
	}
}

func TestFactsCondition(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		pre, acc              string
		printed               *bool
		wantPre, wantAccident bool
	}{
		{"unknown pre-existing runs as the claim as presented", "unknown", "no", ptr(false), false, false},
		{"yes is pre-existing", "yes", "no", ptr(false), true, false},
		{"the printed accident answer wins over the model's", "no", "no", ptr(true), false, true},
		{"with none printed, the model's yes", "no", "yes", nil, false, true},
		{"with none printed, unknown is no accident", "no", "unknown", nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, c := draft(), classification()
			d.Claim.Accident = tc.printed
			c.Condition.PreExisting, c.Condition.Accident = tc.pre, tc.acc
			f, err := Facts(d, c, lists(t))
			if err != nil {
				t.Fatal(err)
			}
			if f.Condition.PreExisting != tc.wantPre || f.Condition.Accident != tc.wantAccident {
				t.Errorf("condition %+v", f.Condition)
			}
		})
	}
}

func TestFactsNotComputable(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(d *extraction.Draft, c *extraction.Classification)
		want   []string
	}{
		{"no stay", func(d *extraction.Draft, _ *extraction.Classification) {
			d.Flags, d.Segments = []string{extraction.FlagNoStay}, []extraction.DraftSegment{}
		}, []string{review.ReasonNoStay}},
		{"a part not extracted", func(d *extraction.Draft, _ *extraction.Classification) {
			d.Flags = []string{extraction.FlagPartNotExtracted}
		}, []string{review.ReasonPartNotExtracted}},
		{"a missing amount", func(d *extraction.Draft, _ *extraction.Classification) {
			d.Lines[1].Amount = nil
		}, []string{review.ReasonExtractionCheckFailed}},
		{"an invalid classification", func(_ *extraction.Draft, c *extraction.Classification) {
			*c = extraction.Classification{Valid: false}
		}, []string{review.ReasonClassificationInvalid}},
		{"a classification missing a line", func(_ *extraction.Draft, c *extraction.Classification) {
			c.Lines = c.Lines[:1]
		}, []string{review.ReasonClassificationInvalid}},
		{"no admission date", func(d *extraction.Draft, _ *extraction.Classification) {
			d.Admission = ""
		}, []string{review.ReasonNoStay}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, c := draft(), classification()
			tc.change(&d, &c)
			_, err := Facts(d, c, lists(t))
			var nc *NotComputableError
			if !errors.As(err, &nc) || !errors.Is(err, ErrNotComputable) {
				t.Fatalf("got %v, want not computable", err)
			}
			if !slices.Equal(nc.Reasons, tc.want) {
				t.Errorf("reasons %v, want %v", nc.Reasons, tc.want)
			}
		})
	}
}

// TestFactsNotPayableListing: a line the model left unlisted, whose Annexure
// A candidate's note says "Not Payable", runs as that list; one whose note
// says it can be payable keeps the model's answer (ADR 0022).
func TestFactsNotPayableListing(t *testing.T) {
	for _, tc := range []struct {
		item, want string
	}{
		{"list-i/1", "list-i"}, // BABY FOOD (Not Payable)
		{"list-i/4", ""},       // BELTS/BRACES (Payable in cases where ...)
	} {
		d, c := draft(), classification()
		d.Lines[1].Items = []extraction.ItemCandidate{{ID: tc.item, List: "list-i", Rule: "name"}}
		c.Disagreements = []extraction.Disagreement{{Label: "B1-L002", Kind: extraction.DisagreeItemMissed, Code: tc.item}}
		f, err := Facts(d, c, lists(t))
		if err != nil {
			t.Fatal(err)
		}
		if f.Lines[1].ItemList != tc.want {
			t.Errorf("%s: ran as %q, want %q", tc.item, f.Lines[1].ItemList, tc.want)
		}
	}
}

// TestFactsItemNotInLookup: an Annexure A item the model proposes that the
// lookup doesn't find for the line runs as unlisted, so the model can't make a
// line not payable on its own say-so; a not-payable item the lookup did find
// still wins; and an item the lookup agrees with runs as the model said (ADR
// 0022).
func TestFactsItemNotInLookup(t *testing.T) {
	for _, tc := range []struct {
		name      string
		model     string // the model's item, on list-ii
		found     []extraction.ItemCandidate
		disagrees bool
		want      string
	}{
		{"the lookup finds nothing: unlisted", "list-ii/1", []extraction.ItemCandidate{}, true, ""},
		{"the lookup finds a not-payable item of its own: that list", "list-ii/1",
			[]extraction.ItemCandidate{{ID: "list-i/1", List: "list-i", Rule: "name"}}, true, "list-i"},
		{"the lookup finds a payable-in-cases item of its own: unlisted", "list-ii/1",
			[]extraction.ItemCandidate{{ID: "list-i/4", List: "list-i", Rule: "name"}}, true, ""},
		{"the lookup agrees: the model's list", "list-ii/1",
			[]extraction.ItemCandidate{{ID: "list-ii/1", List: "list-ii", Rule: "name"}}, false, "list-ii"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, c := draft(), classification()
			d.Lines[1].Items = tc.found
			c.Lines[1].ItemID, c.Lines[1].ItemList = tc.model, "list-ii"
			c.Lines[1].Category = rules.CategoryOtherHospitalCharges
			if tc.disagrees {
				c.Disagreements = []extraction.Disagreement{{Label: "B1-L002", Kind: extraction.DisagreeItemNotFound, Model: tc.model}}
			}
			f, err := Facts(d, c, lists(t))
			if err != nil {
				t.Fatal(err)
			}
			if f.Lines[1].ItemList != tc.want {
				t.Errorf("ran as %q, want %q", f.Lines[1].ItemList, tc.want)
			}
			if c.Lines[1].ItemList != "list-ii" {
				t.Errorf("the classification changed: %q", c.Lines[1].ItemList)
			}
		})
	}
}

func TestRupees(t *testing.T) {
	for in, want := range map[int64]string{
		0: "₹0.00", 99: "₹0.99", 100000: "₹1,000.00", 12345678: "₹1,23,456.78",
		1234567890: "₹1,23,45,678.90", -150: "-₹1.50",
	} {
		if got := Rupees(in); got != want {
			t.Errorf("Rupees(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestExplain(t *testing.T) {
	got := Explain(rules.Adjustment{LineID: "B1-L001", RuleID: "daily-cap-room", Clause: "C.I.1(i)", Amount: 50000,
		Inputs: []rules.Input{{Name: "daily_cap", Value: 150000}, {Name: "days", Value: 4}, {Name: "rate_bp", Value: 250}}})
	want := "Room charges above the daily room cap (C.I.1(i)): ₹500.00 deducted from B1-L001. Figures: daily cap ₹1,500.00, days 4, rate 2.50%."
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if !strings.HasPrefix(Explain(rules.Adjustment{RuleID: "co-payment", Amount: 1}), "The co-payment: ₹0.01 deducted from the claim.") {
		t.Errorf("a claim-level adjustment: %q", Explain(rules.Adjustment{RuleID: "co-payment", Amount: 1}))
	}
}

func cover() rules.Cover {
	since, _ := rules.ParseDate("2020-01-01")
	return rules.Cover{Tranches: []rules.Tranche{{SumInsured: 50000000, ContinuousSince: since}}}
}

func routing() review.Config {
	return review.Config{Single: review.Floor{ConfidenceFloor: 90, Source: "test"}, HighValue: review.Amount{Paise: 100000000, Source: "test"}}
}

// TestRouteUncovered: a claim admitted outside every policy year is routed with
// outside_policy_period beside not_computable and the draft's and the packet's
// own reasons, with no result. It never gets classification_invalid: the
// classifier wasn't asked, and a classification passed in is ignored.
func TestRouteUncovered(t *testing.T) {
	d := draft()
	d.Flags = append(d.Flags, extraction.FlagStayInferred)
	c := classification()
	c.Valid = false
	o, err := RouteUncovered(routing(), Claim{
		ClaimedPaise: 1100000, Draft: d, Classification: &c, Source: review.SourceSingle, MissingDocuments: []string{"kyc"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{review.ReasonIncompletePacket, review.ReasonNotComputable, review.ReasonOutsidePolicyPeriod, review.ReasonStayInferred}
	if o.Result != nil || o.Facts != nil || !slices.Equal(o.Reasons, want) {
		t.Errorf("outcome %v, want no result and reasons %v", o, want)
	}
	if !slices.Equal(o.NotComputable, []string{review.ReasonOutsidePolicyPeriod}) {
		t.Errorf("not computable %v, want [%s]", o.NotComputable, review.ReasonOutsidePolicyPeriod)
	}
}

func TestAdjudicate(t *testing.T) {
	reg, err := rulepacks.Registry()
	if err != nil {
		t.Fatal(err)
	}
	pack := reg.Packs()[0]
	c := classification()
	o, err := Adjudicate(pack, cover(), index(t), routing(), Claim{ClaimedPaise: 1100000, Draft: draft(), Classification: &c, Source: review.SourceSingle})
	if err != nil {
		t.Fatal(err)
	}
	if o.Result == nil || o.Result.Billed != 1100000 || len(o.NotComputable) != 0 {
		t.Fatalf("outcome %v", o)
	}
	if len(o.Explanations) != len(o.Result.Adjustments) {
		t.Errorf("%d explanations for %d adjustments", len(o.Explanations), len(o.Result.Adjustments))
	}
	if o.Reasons == nil {
		t.Error("reasons are nil; a clean claim's are empty")
	}

	// The same claim with no stay is routed, with no result.
	d := draft()
	d.Flags, d.Segments = []string{extraction.FlagNoStay}, []extraction.DraftSegment{}
	o, err = Adjudicate(pack, cover(), index(t), routing(), Claim{ClaimedPaise: 1100000, Draft: d, Classification: &c, Source: review.SourceSingle})
	if err != nil {
		t.Fatal(err)
	}
	if o.Result != nil || !slices.Contains(o.Reasons, review.ReasonNotComputable) || !slices.Contains(o.Reasons, review.ReasonNoStay) {
		t.Errorf("outcome %v", o)
	}

	// The engine refusing a line (quantity times unit price isn't the amount)
	// routes it; it doesn't fail.
	d = draft()
	d.Lines[1].Amount = ptr(int64(300001))
	o, err = Adjudicate(pack, cover(), index(t), routing(), Claim{ClaimedPaise: 1100001, Draft: d, Classification: &c, Source: review.SourceSingle})
	if err != nil {
		t.Fatal(err)
	}
	if o.Result != nil || !slices.Contains(o.Reasons, review.ReasonExtractionCheckFailed) {
		t.Errorf("outcome %v", o)
	}

	// A cataract line with no eye, which the engine refuses, routes with the reason that names
	// it, not as an extraction failure (week 6, item 5(a)).
	noEye := classification()
	noEye.Lines[0].Treatment, noEye.Lines[0].Eye = rules.TreatmentCataract, rules.EyeNone
	o, err = Adjudicate(pack, cover(), index(t), routing(), Claim{ClaimedPaise: 1100000, Draft: draft(), Classification: &noEye, Source: review.SourceLoop})
	if err != nil {
		t.Fatal(err)
	}
	if o.Result != nil || !slices.Contains(o.Reasons, review.ReasonTreatmentEyeUnknown) || slices.Contains(o.Reasons, review.ReasonExtractionCheckFailed) {
		t.Errorf("a cataract line with no eye: %v", o)
	}

	// The backstop: a printed listed condition the classifier didn't propose.
	d = draft()
	d.Claim.Procedure = &extraction.Copied{Text: "Total hip replacement, left"}
	o, err = Adjudicate(pack, cover(), index(t), routing(), Claim{ClaimedPaise: 1100000, Draft: d, Classification: &c, Source: review.SourceSingle})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(o.Reasons, review.ReasonConditionJudgment) || !slices.Contains(o.LookupGroups, "listed-36-months") {
		t.Errorf("outcome %v, lookup groups %v", o, o.LookupGroups)
	}
	if o.Facts.Condition.ListedGroup != "" {
		t.Errorf("the backstop moved the engine's listed group to %q; it only routes", o.Facts.Condition.ListedGroup)
	}
}

// TestAdjudicateWithChanges: a reviewer's changes reach the engine, a correction makes a line the
// extraction couldn't read computable, and the draft the caller holds is never changed.
func TestAdjudicateWithChanges(t *testing.T) {
	reg, err := rulepacks.Registry()
	if err != nil {
		t.Fatal(err)
	}
	pack := reg.Packs()[0]
	noAmount := draft()
	noAmount.Lines = slices.Clone(noAmount.Lines)
	noAmount.Lines[1].Amount = nil
	tests := []struct {
		name         string
		draft        extraction.Draft
		changes      []review.Change
		wantBilled   int64
		wantComputed bool
		wantLine2Cat rules.Category
	}{
		{"no change", draft(), nil, 1100000, true, rules.CategoryProfessionalFees},
		{"a corrected amount", draft(),
			[]review.Change{{Label: "B1-L002", Field: review.FieldAmountPaise, Value: "250000"},
				{Label: "B1-L002", Field: review.FieldUnitPricePaise, Value: "250000"}},
			1050000, true, rules.CategoryProfessionalFees},
		{"an overridden category", draft(),
			[]review.Change{{Label: "B1-L002", Field: review.FieldCategory, Value: string(rules.CategoryDiagnostics)}},
			1100000, true, rules.CategoryDiagnostics},
		{"a missing amount, not computable", noAmount, nil, 0, false, ""},
		{"a missing amount, read by a person", noAmount,
			[]review.Change{{Label: "B1-L002", Field: review.FieldAmountPaise, Value: "300000"}},
			1100000, true, rules.CategoryProfessionalFees},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := classification()
			before, err := json.Marshal(tt.draft)
			if err != nil {
				t.Fatal(err)
			}
			o, err := Adjudicate(pack, cover(), index(t), routing(),
				Claim{ClaimedPaise: 1100000, Draft: tt.draft, Classification: &c, Source: review.SourceSingle, Changes: tt.changes})
			if err != nil {
				t.Fatal(err)
			}
			if after, _ := json.Marshal(tt.draft); string(after) != string(before) {
				t.Error("Adjudicate changed the caller's draft")
			}
			if (o.Result != nil) != tt.wantComputed {
				t.Fatalf("computed %v, want %v (%v)", o.Result != nil, tt.wantComputed, o)
			}
			if !tt.wantComputed {
				return
			}
			if int64(o.Result.Billed) != tt.wantBilled || o.Facts.Lines[1].Category != tt.wantLine2Cat {
				t.Errorf("billed %d, line 2 %s; want %d and %s", o.Result.Billed, o.Facts.Lines[1].Category, tt.wantBilled, tt.wantLine2Cat)
			}
		})
	}
}
