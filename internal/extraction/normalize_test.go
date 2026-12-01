package extraction

import (
	"reflect"
	"slices"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

func nd(t *testing.T, s string) rules.Date {
	t.Helper()
	d, err := rules.ParseDate(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func nfd(t *testing.T, s string) *FactDate {
	t.Helper()
	d := nd(t, s)
	return &FactDate{Printed: s, ISO: s, Date: d}
}

func ncopied(s string) *Copied { return &Copied{Text: s} }

// nline is a charge line, whole and grounded. A blank date is an undated line.
func nline(t *testing.T, desc, date string, page int, amount int64) ExtractedLine {
	t.Helper()
	l := ExtractedLine{
		Page: page, Description: Description{Text: desc}, Quantity: &Quantity{Printed: "1", Units: 1},
		UnitPrice: &Amount{Printed: "x", Paise: amount}, Amount: &Amount{Printed: "x", Paise: amount},
	}
	if date != "" {
		d := nd(t, date)
		l.ServiceDate = &d
	}
	return l
}

func nbill(file string, first, last int, lines ...ExtractedLine) ExtractedBill {
	return ExtractedBill{Part: Part{File: file, Type: PageHospitalBill, FirstPage: first, LastPage: last}, Lines: lines}
}

func nparts(bills []ExtractedBill, facts ...ExtractedFacts) []Part {
	var out []Part
	for _, b := range bills {
		out = append(out, b.Part)
	}
	for _, f := range facts {
		out = append(out, f.Part)
	}
	return out
}

// nsummary is a discharge summary that prints a stay.
func nsummary(t *testing.T, adm, dis string, rows ...StayEntry) ExtractedFacts {
	t.Helper()
	return ExtractedFacts{
		Part:      Part{File: "a.pdf", Type: PageDischargeSummary, FirstPage: 1, LastPage: 1},
		Admission: nfd(t, adm), Discharge: nfd(t, dis), Stay: rows,
		HospitalRegistration: ncopied("SYN-HR-0001"), Flags: []string{}, Checks: []Check{},
	}
}

func nrow(t *testing.T, kind rules.SegmentKind, from, to string) StayEntry {
	t.Helper()
	return StayEntry{Label: Copied{Text: string(kind)}, Kind: kind, From: nfd(t, from), To: nfd(t, to)}
}

func nindex(t *testing.T) *policy.Index {
	t.Helper()
	x, err := policy.ForWording("GODHLIP24179V022324")
	if err != nil {
		t.Fatal(err)
	}
	return x
}

var nregister = []Hospital{
	{Registration: "SYN-HR-0001", Name: "A", DifferentialBilling: rules.AnswerNo},
	{Registration: "SYN-HR-0002", Name: "B", DifferentialBilling: rules.AnswerYes},
}

func hasFlags(t *testing.T, got []string, want ...string) {
	t.Helper()
	w := slices.Clone(want)
	slices.Sort(w)
	if w == nil {
		w = []string{}
	}
	if !reflect.DeepEqual(got, w) {
		t.Errorf("flags %v, want %v", got, w)
	}
}

// TestNormalizeStayAndDates: the dates come from the discharge summary and
// are checked against the claim's own; the stay is the printed rows, or one
// segment inferred from the bill's room and ICU lines when they are all of
// one kind, or nothing (the rule is the plan's: week-4.md, session 4).
func TestNormalizeStayAndDates(t *testing.T) {
	claim := ClaimInput{Admission: nd(t, "2025-03-01"), Discharge: nd(t, "2025-03-05"), ClaimedPaise: 100}
	room := nline(t, "Room Rent - Twin Sharing", "2025-03-01", 1, 500000)
	icu := nline(t, "ICU Bed Charges", "2025-03-01", 1, 900000)
	fee := nline(t, "Surgeon Fees", "2025-03-02", 1, 100000)
	ward := nline(t, "Ward Charges - General Ward", "2025-03-02", 1, 100000)

	tests := []struct {
		name  string
		facts []ExtractedFacts
		lines []ExtractedLine
		claim *ClaimInput
		segs  []DraftSegment
		adm   string
		dis   string
		flags []string
	}{
		{
			name:  "a printed stay with two segments",
			facts: []ExtractedFacts{nsummary(t, "2025-03-01", "2025-03-05", nrow(t, rules.SegmentICU, "2025-03-01", "2025-03-02"), nrow(t, rules.SegmentRoom, "2025-03-03", "2025-03-05"))},
			lines: []ExtractedLine{room},
			segs:  []DraftSegment{{"2025-03-01", "2025-03-02", rules.SegmentICU}, {"2025-03-03", "2025-03-05", rules.SegmentRoom}},
			adm:   "2025-03-01", dis: "2025-03-05",
			flags: []string{},
		},
		{
			name:  "the summary's dates differ from the claim's",
			facts: []ExtractedFacts{nsummary(t, "2025-03-01", "2025-03-04", nrow(t, rules.SegmentRoom, "2025-03-01", "2025-03-04"))},
			lines: []ExtractedLine{room},
			segs:  []DraftSegment{{"2025-03-01", "2025-03-04", rules.SegmentRoom}},
			adm:   "2025-03-01", dis: "2025-03-04",
			flags: []string{FlagDatesDisagree},
		},
		{
			name:  "a stay that doesn't tile the stay",
			facts: []ExtractedFacts{nsummary(t, "2025-03-01", "2025-03-05", nrow(t, rules.SegmentRoom, "2025-03-01", "2025-03-03"))},
			lines: []ExtractedLine{room},
			segs:  []DraftSegment{{"2025-03-01", "2025-03-03", rules.SegmentRoom}},
			adm:   "2025-03-01", dis: "2025-03-05",
			flags: []string{FlagStayNotTiled},
		},
		{
			name:  "no discharge summary, room lines of one kind: inferred",
			lines: []ExtractedLine{room, fee, ward},
			segs:  []DraftSegment{{"2025-03-01", "2025-03-05", rules.SegmentRoom}},
			adm:   "2025-03-01", dis: "2025-03-05",
			flags: []string{FlagNoDischargeSummary, FlagNoRegistration, FlagStayInferred},
		},
		{
			name:  "no discharge summary, ICU lines of one kind: inferred as ICU",
			lines: []ExtractedLine{icu, fee},
			segs:  []DraftSegment{{"2025-03-01", "2025-03-05", rules.SegmentICU}},
			adm:   "2025-03-01", dis: "2025-03-05",
			flags: []string{FlagNoDischargeSummary, FlagNoRegistration, FlagStayInferred},
		},
		{
			name:  "no discharge summary, both kinds: no stay",
			lines: []ExtractedLine{room, icu},
			adm:   "2025-03-01", dis: "2025-03-05",
			flags: []string{FlagNoDischargeSummary, FlagNoRegistration, FlagNoStay},
		},
		{
			name:  "no discharge summary and no room or ICU line: no stay, never a guess from nothing",
			lines: []ExtractedLine{fee},
			adm:   "2025-03-01", dis: "2025-03-05",
			flags: []string{FlagNoDischargeSummary, FlagNoRegistration, FlagNoStay},
		},
		{
			name:  "no discharge summary and no dates: no stay",
			lines: []ExtractedLine{room},
			claim: &ClaimInput{},
			flags: []string{FlagNoDates, FlagNoDischargeSummary, FlagNoRegistration, FlagNoStay},
		},
		{
			name:  "a summary with no stay rows infers one, as if none were printed",
			facts: []ExtractedFacts{nsummary(t, "2025-03-01", "2025-03-05")},
			lines: []ExtractedLine{ward},
			segs:  []DraftSegment{{"2025-03-01", "2025-03-05", rules.SegmentRoom}},
			adm:   "2025-03-01", dis: "2025-03-05",
			flags: []string{FlagStayInferred},
		},
		{
			name: "a row with an unknown label isn't a stay",
			facts: []ExtractedFacts{func() ExtractedFacts {
				f := nsummary(t, "2025-03-01", "2025-03-05", nrow(t, rules.SegmentRoom, "2025-03-01", "2025-03-05"))
				f.Stay[0].Kind = ""
				return f
			}()},
			lines: []ExtractedLine{room},
			adm:   "2025-03-01", dis: "2025-03-05",
			flags: []string{FlagStayUnreadable},
		},
		{
			name: "a summary that prints no dates falls back to the claim's",
			facts: []ExtractedFacts{func() ExtractedFacts {
				f := nsummary(t, "2025-03-01", "2025-03-05")
				f.Admission, f.Discharge = nil, nil
				return f
			}()},
			lines: []ExtractedLine{room},
			segs:  []DraftSegment{{"2025-03-01", "2025-03-05", rules.SegmentRoom}},
			adm:   "2025-03-01", dis: "2025-03-05",
			flags: []string{FlagFactsDateMissing, FlagStayInferred},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := nbill("a.pdf", 2, 2, tc.lines...)
			c := claim
			if tc.claim != nil {
				c = *tc.claim
			}
			d := Normalize(NormalizeInput{Claim: c, Parts: nparts([]ExtractedBill{b}, tc.facts...), Bills: []ExtractedBill{b},
				Facts: tc.facts, Register: nregister})
			if d.Admission != tc.adm || d.Discharge != tc.dis {
				t.Errorf("dates %q to %q, want %q to %q", d.Admission, d.Discharge, tc.adm, tc.dis)
			}
			if !reflect.DeepEqual(d.Segments, append([]DraftSegment{}, tc.segs...)) {
				t.Errorf("segments %v, want %v", d.Segments, tc.segs)
			}
			hasFlags(t, d.Flags, tc.flags...)
		})
	}
}

// TestNormalizeRegister: differential billing comes from the register, by the
// registration number the discharge summary copied; a number that isn't there,
// and a packet that copied none, are unknown, and flagged differently.
func TestNormalizeRegister(t *testing.T) {
	claim := ClaimInput{Admission: nd(t, "2025-03-01"), Discharge: nd(t, "2025-03-01")}
	mk := func(reg *Copied) NormalizeInput {
		f := nsummary(t, "2025-03-01", "2025-03-01", nrow(t, rules.SegmentRoom, "2025-03-01", "2025-03-01"))
		f.HospitalRegistration = reg
		return NormalizeInput{Claim: claim, Parts: nparts(nil, f), Facts: []ExtractedFacts{f}, Register: nregister}
	}
	tests := []struct {
		name string
		reg  *Copied
		want rules.Answer
		flag []string
	}{
		{"registered, no differential billing", ncopied("SYN-HR-0001"), rules.AnswerNo, nil},
		{"registered, case and spacing differ", ncopied("syn-hr-0002 "), rules.AnswerYes, nil},
		{"not in the register", ncopied("SYN-HR-9999"), rules.AnswerUnknown, []string{FlagNotInRegister}},
		{"no registration copied", nil, rules.AnswerUnknown, []string{FlagNoRegistration}},
		{"an empty registration", ncopied(""), rules.AnswerUnknown, []string{FlagNoRegistration}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := Normalize(mk(tc.reg))
			if d.DifferentialBilling != tc.want {
				t.Errorf("differential billing %q, want %q", d.DifferentialBilling, tc.want)
			}
			hasFlags(t, d.Flags, tc.flag...)
		})
	}
}

// TestNormalizeLines: labels follow bills by file and first page, lines by
// their order in the bill; a line carries its date, quantity, unit price and
// amount; the discount is the bills' discounts added.
func TestNormalizeLines(t *testing.T) {
	claim := ClaimInput{Admission: nd(t, "2025-03-01"), Discharge: nd(t, "2025-03-02")}
	// Given out of claim order: b.pdf before a.pdf, and a.pdf's page 5 first.
	pharmacy := nbill("b.pdf", 1, 1, nline(t, "Paracetamol", "2025-03-02", 1, 5000))
	pharmacy.Part.Type = PagePharmacyBill
	pharmacy.Discount = &Amount{Printed: "50.00", Paise: 5000}
	late := nbill("a.pdf", 5, 5, nline(t, "Dressing", "2025-03-02", 5, 2000))
	early := nbill("a.pdf", 1, 2, nline(t, "Room Rent", "2025-03-01", 1, 3000), nline(t, "Fees", "", 2, 4000))
	early.Discount = &Amount{Printed: "100.00", Paise: 10000}
	bills := []ExtractedBill{pharmacy, late, early}
	d := Normalize(NormalizeInput{Claim: claim, Parts: nparts(bills), Bills: bills, Register: nregister})

	var labels []string
	for _, l := range d.Lines {
		labels = append(labels, l.Label+" "+l.Description.Text)
	}
	want := []string{"B1-L001 Room Rent", "B1-L002 Fees", "B2-L001 Dressing", "B3-L001 Paracetamol"}
	if !reflect.DeepEqual(labels, want) {
		t.Errorf("labels %v, want %v", labels, want)
	}
	if d.BillDiscountPaise != 15000 {
		t.Errorf("discount %d, want 15000", d.BillDiscountPaise)
	}
	first := d.Lines[0]
	if first.ServiceDate == nil || *first.ServiceDate != "2025-03-01" || *first.Quantity != 1 || *first.UnitPrice != 3000 || *first.Amount != 3000 || first.Page != 1 || first.BillType != PageHospitalBill {
		t.Errorf("first line %+v", first)
	}
	if d.Lines[3].BillType != PagePharmacyBill {
		t.Errorf("the pharmacy line's bill type is %s", d.Lines[3].BillType)
	}
	// The same input gives the same draft however the bills came.
	rev := []ExtractedBill{early, late, pharmacy}
	if again := Normalize(NormalizeInput{Claim: claim, Parts: nparts(rev), Bills: rev, Register: nregister}); !reflect.DeepEqual(d, again) {
		t.Errorf("the draft depends on the order the bills came in")
	}
}

// TestNormalizeClaimOrder: which bill is B1 follows the order Files gives, never the
// order the files' names compare in. The eval names a packet's files and the workflow
// names them by UUID, so the same claim must label its lines the same either way, even
// when the names and the claim order disagree.
func TestNormalizeClaimOrder(t *testing.T) {
	claim := ClaimInput{Admission: nd(t, "2025-03-01"), Discharge: nd(t, "2025-03-02")}
	build := func(hospitalFile, pharmacyFile string) (hospital, pharmacy ExtractedBill) {
		hospital = nbill(hospitalFile, 1, 1, nline(t, "Room Rent", "2025-03-01", 1, 3000))
		pharmacy = nbill(pharmacyFile, 1, 1, nline(t, "Paracetamol", "2025-03-02", 1, 5000))
		pharmacy.Part.Type = PagePharmacyBill
		return hospital, pharmacy
	}
	labelled := func(in NormalizeInput) []string {
		var out []string
		for _, l := range Normalize(in).Lines {
			out = append(out, l.Label+" "+l.Description.Text)
		}
		return out
	}
	want := []string{"B1-L001 Room Rent", "B2-L001 Paracetamol"}

	tests := []struct {
		name                   string
		hospitalFile, pharmacy string
	}{
		{"names that sort in claim order", "a-hospital.pdf", "b-pharmacy.pdf"},
		{"names that sort against claim order", "z-hospital.pdf", "a-pharmacy.pdf"},
		// UUIDv7s as the workflow names its files: the first registered is the smaller.
		{"IDs that sort in claim order", "0192f3a0-0000-7000-8000-000000000001", "0192f3a0-0000-7000-8000-000000000002"},
		// A claim whose files were registered in the other order than their IDs compare
		// (a clock set back, or an ID made elsewhere).
		{"IDs that sort against claim order", "0192f3a0-0000-7000-8000-000000000009", "0192f3a0-0000-7000-8000-000000000001"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, p := build(tc.hospitalFile, tc.pharmacy)
			// Handed over in the opposite order to the claim's, so only Files decides.
			bills := []ExtractedBill{p, h}
			in := NormalizeInput{Claim: claim, Files: []string{tc.hospitalFile, tc.pharmacy}, Parts: nparts(bills), Bills: bills, Register: nregister}
			if got := labelled(in); !reflect.DeepEqual(got, want) {
				t.Errorf("labels %v, want %v", got, want)
			}
		})
	}

	t.Run("without Files, the files' names decide", func(t *testing.T) {
		h, p := build("z-hospital.pdf", "a-pharmacy.pdf")
		bills := []ExtractedBill{h, p}
		got := labelled(NormalizeInput{Claim: claim, Parts: nparts(bills), Bills: bills, Register: nregister})
		if wantByName := []string{"B1-L001 Paracetamol", "B2-L001 Room Rent"}; !reflect.DeepEqual(got, wantByName) {
			t.Errorf("labels %v, want %v", got, wantByName)
		}
	})
	t.Run("a file Files leaves out comes after those it lists", func(t *testing.T) {
		h, p := build("z-hospital.pdf", "a-pharmacy.pdf")
		bills := []ExtractedBill{p, h}
		got := labelled(NormalizeInput{Claim: claim, Files: []string{"z-hospital.pdf"}, Parts: nparts(bills), Bills: bills, Register: nregister})
		if !reflect.DeepEqual(got, want) {
			t.Errorf("labels %v, want %v", got, want)
		}
	})
}

// TestNormalizeFlags: what extraction couldn't settle is carried forward.
func TestNormalizeFlags(t *testing.T) {
	claim := ClaimInput{Admission: nd(t, "2025-03-01"), Discharge: nd(t, "2025-03-02")}
	f := nsummary(t, "2025-03-01", "2025-03-02", nrow(t, rules.SegmentRoom, "2025-03-01", "2025-03-01"), nrow(t, rules.SegmentICU, "2025-03-02", "2025-03-02"))
	two := []ExtractedFacts{f}

	t.Run("an undated line in a stay with two segments", func(t *testing.T) {
		b := nbill("a.pdf", 2, 2, nline(t, "Fees", "", 2, 100), nline(t, "Fees", "2025-03-01", 2, 100))
		d := Normalize(NormalizeInput{Claim: claim, Parts: nparts([]ExtractedBill{b}, f), Bills: []ExtractedBill{b}, Facts: two, Register: nregister})
		hasFlags(t, d.Lines[0].Flags, FlagUndatedInMultiSegmentStay)
		hasFlags(t, d.Lines[1].Flags)
	})
	t.Run("an undated line in a one-segment stay is no problem", func(t *testing.T) {
		one := nsummary(t, "2025-03-01", "2025-03-02", nrow(t, rules.SegmentRoom, "2025-03-01", "2025-03-02"))
		b := nbill("a.pdf", 2, 2, nline(t, "Fees", "", 2, 100))
		d := Normalize(NormalizeInput{Claim: claim, Parts: nparts([]ExtractedBill{b}, one), Bills: []ExtractedBill{b}, Facts: []ExtractedFacts{one}, Register: nregister})
		hasFlags(t, d.Lines[0].Flags)
	})
	t.Run("failed extraction checks and the lines' own flags", func(t *testing.T) {
		b := nbill("a.pdf", 2, 2, nline(t, "Fees", "2025-03-01", 2, 100), nline(t, "Fees", "2025-03-01", 2, 100))
		b.Lines[1].Flags = []string{FlagTotalsMismatch}
		b.Checks = []Check{
			{Name: CheckArithmetic, Line: 0, Outcome: Fail},
			{Name: CheckAmountGrounded, Line: 1, Outcome: NotChecked},
			{Name: CheckGross, Line: -1, Outcome: Fail},
		}
		d := Normalize(NormalizeInput{Claim: claim, Parts: nparts([]ExtractedBill{b}, f), Bills: []ExtractedBill{b}, Facts: two, Register: nregister})
		hasFlags(t, d.Lines[0].Flags, "check_arithmetic")
		hasFlags(t, d.Lines[1].Flags, FlagTotalsMismatch)
		hasFlags(t, d.Flags, "check_lines_add_up_to_gross")
	})
	t.Run("a fraction and a missing value", func(t *testing.T) {
		b := nbill("a.pdf", 2, 2, nline(t, "Fees", "2025-03-01", 2, 100), nline(t, "Fees", "2025-03-01", 2, 100))
		b.Lines[0].Quantity = &Quantity{Printed: "1.5", Units: 15, Scale: 1}
		b.Lines[1].UnitPrice = nil
		d := Normalize(NormalizeInput{Claim: claim, Parts: nparts([]ExtractedBill{b}, f), Bills: []ExtractedBill{b}, Facts: two, Register: nregister})
		hasFlags(t, d.Lines[0].Flags, FlagFractionalQuantity, FlagLineValueMissing)
		hasFlags(t, d.Lines[1].Flags, FlagLineValueMissing)
		if d.Lines[0].Quantity != nil || d.Lines[1].UnitPrice != nil {
			t.Errorf("a value that isn't whole or isn't printed is null: %+v %+v", d.Lines[0].Quantity, d.Lines[1].UnitPrice)
		}
	})
	t.Run("a part nobody extracted", func(t *testing.T) {
		b := nbill("a.pdf", 2, 2, nline(t, "Fees", "2025-03-01", 2, 100))
		missing := Part{File: "a.pdf", Type: PageHospitalBill, FirstPage: 3, LastPage: 4}
		d := Normalize(NormalizeInput{Claim: claim, Parts: append(nparts([]ExtractedBill{b}, f), missing), Bills: []ExtractedBill{b}, Facts: two, Register: nregister})
		hasFlags(t, d.Flags, FlagPartNotExtracted)
	})
	t.Run("a page with no text layer", func(t *testing.T) {
		b := nbill("a.pdf", 2, 3, nline(t, "Fees", "2025-03-01", 2, 100), nline(t, "Fees", "2025-03-01", 3, 100))
		pages := []ClassifiedPage{
			{ID: documents.PageID{File: "a.pdf", Page: 2}, HasTextLayer: true},
			{ID: documents.PageID{File: "a.pdf", Page: 3}, HasTextLayer: false},
			{ID: documents.PageID{File: "a.pdf", Page: 9}, HasTextLayer: false},
		}
		d := Normalize(NormalizeInput{Claim: claim, Parts: nparts([]ExtractedBill{b}, f), Pages: pages, Bills: []ExtractedBill{b}, Facts: two, Register: nregister})
		hasFlags(t, d.Flags, FlagNoTextLayer)
		hasFlags(t, d.Lines[0].Flags)
		hasFlags(t, d.Lines[1].Flags, FlagNoTextLayer)
	})
	t.Run("a second discharge summary", func(t *testing.T) {
		g := f
		g.Part.FirstPage, g.Part.LastPage = 7, 7
		b := nbill("a.pdf", 2, 2, nline(t, "Fees", "2025-03-01", 2, 100))
		d := Normalize(NormalizeInput{Claim: claim, Parts: nparts([]ExtractedBill{b}, f, g), Bills: []ExtractedBill{b}, Facts: []ExtractedFacts{f, g}, Register: nregister})
		hasFlags(t, d.Flags, FlagMultipleSummaries)
	})
}

// TestCodeRules: Definition 24, the road ambulance and its tie, the implant
// words, and the Annexure A lookup.
func TestCodeRules(t *testing.T) {
	idx := nindex(t)
	claim := ClaimInput{Admission: nd(t, "2025-03-01"), Discharge: nd(t, "2025-03-04")}
	icuThenRoom := nsummary(t, "2025-03-01", "2025-03-04",
		nrow(t, rules.SegmentICU, "2025-03-01", "2025-03-02"), nrow(t, rules.SegmentRoom, "2025-03-03", "2025-03-04"))

	cat := func(l DraftLine) string {
		if l.Category == nil {
			return ""
		}
		return string(l.Category.Category) + " by " + l.Category.Rule
	}
	t.Run("Definition 24", func(t *testing.T) {
		b := nbill("a.pdf", 1, 1,
			nline(t, "Intensivist Charges", "2025-03-01", 1, 1),             // ICU day: icu-charges
			nline(t, "Intensivist Charges", "2025-03-03", 1, 1),             // room day: the classifier's
			nline(t, "Intensivist Charges", "", 1, 1),                       // undated: no segment to be in
			nline(t, "ICU Nursing Charges", "2025-03-02", 1, 1),             // critical-care nursing
			nline(t, "Critical Care Nursing - Night", "2025-03-01", 1, 1),   // critical-care nursing
			nline(t, "Intensive Care Nurses", "2025-03-01", 1, 1),           // critical-care nursing
			nline(t, "Nursing Charges", "2025-03-01", 1, 1),                 // plain nursing on an ICU day: the classifier's
			nline(t, "ICU Bed Charges", "2025-03-01", 1, 1),                 // an ICU line, but not Definition 24's
			nline(t, "Cardiology Consultant Visit", "2025-03-01", 1, 1),     // another doctor's fee
			nline(t, "Critical Care Equipment Charges", "2025-03-01", 1, 1), // critical care, not nursing
		)
		d := Normalize(NormalizeInput{Claim: claim, Parts: nparts([]ExtractedBill{b}, icuThenRoom), Bills: []ExtractedBill{b}, Facts: []ExtractedFacts{icuThenRoom}, Register: nregister, Index: idx})
		want := []string{
			"icu-charges by definition-24", "", "", "icu-charges by definition-24", "icu-charges by definition-24", "icu-charges by definition-24",
			"", "", "", "",
		}
		for i, l := range d.Lines {
			if got := cat(l); got != want[i] {
				t.Errorf("%s %q on %v: %q, want %q", l.Label, l.Description.Text, l.ServiceDate, got, want[i])
			}
		}
		if c := d.Lines[0].Category; c.Clause != "Definition 24" {
			t.Errorf("clause %q", c.Clause)
		}
	})

	t.Run("an inferred ICU stay counts for Definition 24", func(t *testing.T) {
		b := nbill("a.pdf", 1, 1, nline(t, "ICU Bed Charges", "2025-03-01", 1, 1), nline(t, "Intensivist Charges", "2025-03-02", 1, 1))
		d := Normalize(NormalizeInput{Claim: claim, Parts: nparts([]ExtractedBill{b}), Bills: []ExtractedBill{b}, Register: nregister, Index: idx})
		hasFlags(t, d.Flags, FlagNoDischargeSummary, FlagNoRegistration, FlagStayInferred)
		if got := cat(d.Lines[1]); got != "icu-charges by definition-24" {
			t.Errorf("%q", got)
		}
	})

	ambulance := func(desc string) ExtractedBill {
		return nbill("a.pdf", 1, 1, nline(t, desc, "2025-03-01", 1, 1))
	}
	withProcedure := func(proc string) ExtractedFacts {
		f := nsummary(t, "2025-03-01", "2025-03-04", nrow(t, rules.SegmentRoom, "2025-03-01", "2025-03-04"))
		if proc != "" {
			f.Procedure = ncopied(proc)
		}
		return f
	}
	tie := func(l DraftLine) string {
		if l.Treatment == nil {
			return ""
		}
		return string(l.Treatment.Kind) + "/" + string(l.Treatment.Eye) + " by " + l.Treatment.Rule
	}
	ambTests := []struct {
		name string
		desc string
		proc string
		cat  string
		tie  string
		flag []string
	}{
		{"a road ambulance with a cataract that names the eye", "Road Ambulance Charges", "Phacoemulsification with foldable IOL, right eye",
			"road-ambulance by road-ambulance-name", "cataract/right by claim-treatment", nil},
		{"the eye is on the line", "Road Ambulance Charges - Left Eye", "Phacoemulsification with foldable IOL",
			"road-ambulance by road-ambulance-name", "cataract/left by claim-treatment", nil},
		{"the eye is on neither", "Road Ambulance Charges", "Cataract surgery",
			"road-ambulance by road-ambulance-name", "", []string{FlagTreatmentEyeUnknown}},
		{"both eyes are named, so neither", "Road Ambulance Charges", "Cataract surgery, left eye and right eye",
			"road-ambulance by road-ambulance-name", "", []string{FlagTreatmentEyeUnknown}},
		{"a C.I.6 treatment", "Road Ambulance Charges", "Robotic surgeries",
			"road-ambulance by road-ambulance-name", "modern-treatment/ by claim-treatment", nil},
		{"a procedure that is neither", "Road Ambulance Charges", "Closed reduction and plaster cast",
			"road-ambulance by road-ambulance-name", "", nil},
		{"no procedure copied", "Road Ambulance Charges - Left Eye", "",
			"road-ambulance by road-ambulance-name", "", nil},
		{"an air ambulance isn't a road ambulance", "Air Ambulance Charges", "Cataract surgery, left eye", "", "", nil},
		{"a plain ambulance isn't named a road ambulance", "Ambulance Charges", "Cataract surgery, left eye", "", "", nil},
	}
	for _, tc := range ambTests {
		t.Run(tc.name, func(t *testing.T) {
			f := withProcedure(tc.proc)
			b := ambulance(tc.desc)
			d := Normalize(NormalizeInput{Claim: claim, Parts: nparts([]ExtractedBill{b}, f), Bills: []ExtractedBill{b}, Facts: []ExtractedFacts{f}, Register: nregister, Index: idx})
			l := d.Lines[0]
			if got := cat(l); got != tc.cat {
				t.Errorf("category %q, want %q", got, tc.cat)
			}
			if got := tie(l); got != tc.tie {
				t.Errorf("tie %q, want %q", got, tc.tie)
			}
			hasFlags(t, l.Flags, tc.flag...)
		})
	}

	t.Run("a tie only on an ambulance line", func(t *testing.T) {
		f := withProcedure("Phacoemulsification with foldable IOL, right eye")
		b := nbill("a.pdf", 1, 1, nline(t, "Foldable IOL - Right Eye", "2025-03-01", 1, 1), nline(t, "Surgeon Fees", "2025-03-01", 1, 1))
		d := Normalize(NormalizeInput{Claim: claim, Parts: nparts([]ExtractedBill{b}, f), Bills: []ExtractedBill{b}, Facts: []ExtractedFacts{f}, Register: nregister, Index: idx})
		for _, l := range d.Lines {
			if l.Treatment != nil {
				t.Errorf("%s tied to %v: the classifier ties the rest", l.Label, l.Treatment)
			}
		}
		if got := cat(d.Lines[0]); got != "implants-devices by implant-words" {
			t.Errorf("the lens: %q", got)
		}
	})

	// A claim with no copied procedure follows a cataract its own bill names.
	billTests := []struct {
		name  string
		lines []string
		tie   string
		flag  []string
	}{
		{"the cataract line names the eye", []string{"Cataract Surgery - Surgeon Fees - Left Eye", "Road Ambulance Charges"}, "cataract/left by bill-treatment", nil},
		{"the ambulance line names the eye", []string{"Cataract Surgery - Surgeon Fees", "Road Ambulance Charges - Right Eye"}, "cataract/right by bill-treatment", nil},
		{"phacoemulsification is a cataract's surgery", []string{"Phacoemulsification Fees - Left Eye", "Road Ambulance Charges"}, "cataract/left by bill-treatment", nil},
		{"the cataract lines name both eyes, so the ambulance line's own eye", []string{"Cataract Surgery - Left Eye", "Cataract Surgery - Right Eye", "Road Ambulance Charges - Right Eye"}, "cataract/right by bill-treatment", nil},
		{"no eye anywhere", []string{"Cataract Surgery - Surgeon Fees", "Road Ambulance Charges"}, "", []string{FlagTreatmentEyeUnknown}},
		{"no cataract line", []string{"Surgeon Fees - Left Eye", "Road Ambulance Charges - Left Eye"}, "", nil},
	}
	for _, tc := range billTests {
		t.Run("no procedure copied: "+tc.name, func(t *testing.T) {
			var lines []ExtractedLine
			for _, d := range tc.lines {
				lines = append(lines, nline(t, d, "2025-03-01", 1, 1))
			}
			b := nbill("a.pdf", 1, 1, lines...)
			d := Normalize(NormalizeInput{Claim: claim, Parts: nparts([]ExtractedBill{b}), Bills: []ExtractedBill{b}, Register: nregister, Index: idx})
			amb := d.Lines[len(d.Lines)-1]
			if got := tie(amb); got != tc.tie {
				t.Errorf("tie %q, want %q", got, tc.tie)
			}
			hasFlags(t, amb.Flags, tc.flag...)
			for _, l := range d.Lines[:len(d.Lines)-1] {
				if l.Treatment != nil {
					t.Errorf("%s tied: only an ambulance line is", l.Label)
				}
			}
		})
	}
	t.Run("a copied procedure that isn't a cataract wins over the bill", func(t *testing.T) {
		f := withProcedure("Closed reduction and plaster cast")
		b := nbill("a.pdf", 1, 1, nline(t, "Cataract Surgery - Left Eye", "2025-03-01", 1, 1), nline(t, "Road Ambulance Charges - Left Eye", "2025-03-01", 1, 1))
		d := Normalize(NormalizeInput{Claim: claim, Parts: nparts([]ExtractedBill{b}, f), Bills: []ExtractedBill{b}, Facts: []ExtractedFacts{f}, Register: nregister, Index: idx})
		if got := tie(d.Lines[1]); got != "" {
			t.Errorf("tie %q, want none: the summary's procedure is what the claim is", got)
		}
	})

	t.Run("implants", func(t *testing.T) {
		for desc, want := range map[string]bool{
			"Foldable IOL - Left Eye": true, "Knee Prosthesis - Cemented": true, "Drug Eluting Coronary Stent": true,
			"Dual Chamber Pacemaker": true, "Locking Plate and Screw Set": true, "Tension Band Wire Set": true,
			"Surgeon Fees": false, "Nursing Charges": false, "Room Rent - Twin Sharing": false, "Platelet Transfusion": false,
		} {
			b := nbill("a.pdf", 1, 1, nline(t, desc, "2025-03-01", 1, 1))
			d := Normalize(NormalizeInput{Claim: claim, Parts: nparts([]ExtractedBill{b}), Bills: []ExtractedBill{b}, Register: nregister, Index: idx})
			if got := d.Lines[0].Category != nil && d.Lines[0].Category.Category == rules.CategoryImplantsDevices; got != want {
				t.Errorf("%q: implant %v, want %v", desc, got, want)
			}
		}
	})

	t.Run("the Annexure A lookup", func(t *testing.T) {
		b := nbill("a.pdf", 1, 1, nline(t, "BABY FOOD", "2025-03-01", 1, 1), nline(t, "Surgeon Fees", "2025-03-01", 1, 1))
		d := Normalize(NormalizeInput{Claim: claim, Parts: nparts([]ExtractedBill{b}), Bills: []ExtractedBill{b}, Register: nregister, Index: idx})
		if len(d.Lines[0].Items) != 1 || d.Lines[0].Items[0].ID != "list-i/1" || d.Lines[0].Items[0].List != "list-i" || d.Lines[0].Items[0].Rule != "name" {
			t.Errorf("baby food: %+v", d.Lines[0].Items)
		}
		if len(d.Lines[1].Items) != 0 {
			t.Errorf("surgeon fees: %+v", d.Lines[1].Items)
		}
		// With no index, no candidate.
		d = Normalize(NormalizeInput{Claim: claim, Parts: nparts([]ExtractedBill{b}), Bills: []ExtractedBill{b}, Register: nregister})
		if len(d.Lines[0].Items) != 0 {
			t.Errorf("with no lookups: %+v", d.Lines[0].Items)
		}
	})
}

// TestDraftClaimContext: the checklist's context is derived from the draft
// and the parts: surgery from the procedure copied, an implant from a line's
// candidate or an invoice among the parts.
func TestDraftClaimContext(t *testing.T) {
	claim := ClaimInput{Admission: nd(t, "2025-03-01"), Discharge: nd(t, "2025-03-01"), ClaimedPaise: 123}
	f := nsummary(t, "2025-03-01", "2025-03-01", nrow(t, rules.SegmentRoom, "2025-03-01", "2025-03-01"))
	proc := f
	proc.Procedure = ncopied("Total knee replacement, right")
	stent := nbill("a.pdf", 1, 1, nline(t, "Drug Eluting Coronary Stent", "2025-03-01", 1, 1))
	fees := nbill("a.pdf", 1, 1, nline(t, "Surgeon Fees", "2025-03-01", 1, 1))
	invoice := Part{File: "a.pdf", Type: PageImplantInvoice, FirstPage: 9, LastPage: 9}

	tests := []struct {
		name  string
		facts ExtractedFacts
		bill  ExtractedBill
		parts []Part
		want  ClaimContext
	}{
		{"nothing", f, fees, nil, ClaimContext{ClaimedPaise: 123}},
		{"a procedure copied", proc, fees, nil, ClaimContext{ClaimedPaise: 123, Surgery: true}},
		{"an implant line", f, stent, nil, ClaimContext{ClaimedPaise: 123, ImplantBilled: true}},
		{"an invoice among the parts", f, fees, []Part{invoice}, ClaimContext{ClaimedPaise: 123, ImplantBilled: true}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := Normalize(NormalizeInput{Claim: claim, Parts: nparts([]ExtractedBill{tc.bill}, tc.facts), Bills: []ExtractedBill{tc.bill}, Facts: []ExtractedFacts{tc.facts}, Register: nregister})
			if got := d.ClaimContext(claim.ClaimedPaise, append(nparts([]ExtractedBill{tc.bill}, tc.facts), tc.parts...)); got != tc.want {
				t.Errorf("context %+v, want %+v", got, tc.want)
			}
		})
	}
	// No discharge summary: no procedure, so no surgery.
	d := Normalize(NormalizeInput{Claim: claim, Parts: nparts([]ExtractedBill{fees}), Bills: []ExtractedBill{fees}, Register: nregister})
	if got := d.ClaimContext(0, nil); got.Surgery {
		t.Errorf("a packet with no discharge summary has no surgery: %+v", got)
	}
}

// TestTileError: the segments' rule is the engine's.
func TestTileError(t *testing.T) {
	adm, dis := nd(t, "2025-03-01"), nd(t, "2025-03-05")
	seg := func(from, to string) rules.Segment {
		return rules.Segment{From: nd(t, from), To: nd(t, to), Kind: rules.SegmentRoom}
	}
	ok := [][]rules.Segment{
		{seg("2025-03-01", "2025-03-05")},
		{seg("2025-03-01", "2025-03-02"), seg("2025-03-03", "2025-03-05")},
	}
	for _, s := range ok {
		if why := tileError(adm, dis, s); why != "" {
			t.Errorf("%v: %s", s, why)
		}
	}
	bad := [][]rules.Segment{
		nil,
		{seg("2025-03-02", "2025-03-05")},
		{seg("2025-03-01", "2025-03-03")},
		{seg("2025-03-01", "2025-03-06")},
		{seg("2025-03-01", "2025-03-02"), seg("2025-03-04", "2025-03-05")},
		{seg("2025-03-01", "2025-03-05"), seg("2025-03-06", "2025-03-07")},
		{seg("2025-03-05", "2025-03-01")},
	}
	for _, s := range bad {
		if why := tileError(adm, dis, s); why == "" {
			t.Errorf("%v tiles, want an error", s)
		}
	}
}
