package extraction

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// Normalisation (week 4, session 4, ADR 0017): Normalize turns a claim's
// assembled bills, its claim facts and the hospital register into the draft
// of the engine's facts, with the code-side rules' candidates beside each
// line. It is a pure function of stored rows: no clock, no I/O and no model
// call, so the workflow recomputes the draft wherever it is needed, and the
// eval computes the same one. It decides no category the classifier decides
// (week 5); a candidate is recorded with the rule that fired, and a later
// disagreement is a routing reason.

// The flags a draft carries for review. Flags that the extraction steps raise
// (FlagTotalsMismatch, FlagUngrounded, FlagStayNotTiled and the others in
// factscheck.go) are carried as they are, and a failed extraction check
// becomes "check_" and the check's name.
const (
	// FlagStayInferred: no stay was printed, so one segment from the admission
	// to the discharge was inferred from the bill's room and ICU lines, which
	// are all of one kind.
	FlagStayInferred = "stay_inferred"
	// FlagNoStay: no stay was printed and none can be inferred, because the
	// bill has no room or ICU line, or has both kinds. The engine doesn't run.
	FlagNoStay = "no_stay"
	// FlagStayUnreadable: a stay row has an unknown label or an unreadable
	// date, so the printed rows aren't a stay.
	FlagStayUnreadable = "stay_unreadable"
	// FlagNoDates: neither the claim nor a discharge summary gives the
	// admission or the discharge date.
	FlagNoDates = "no_dates"
	// FlagDatesDisagree: the discharge summary's admission or discharge date
	// isn't the claim's own. The summary's is used.
	FlagDatesDisagree = "dates_disagree"
	// FlagFactsDateMissing: a discharge summary doesn't print the admission or
	// the discharge date, so the claim's own is used.
	FlagFactsDateMissing = "facts_date_missing"
	// FlagNoDischargeSummary: the claim has no discharge summary, so there are
	// no condition facts and no stay rows.
	FlagNoDischargeSummary = "no_discharge_summary"
	// FlagMultipleSummaries: the claim has more than one discharge summary.
	// The first, in claim order, is used.
	FlagMultipleSummaries = "multiple_discharge_summaries"
	// FlagNoRegistration: no registration number was copied, so the hospital
	// can't be found in the register and differential billing is unknown.
	FlagNoRegistration = "no_hospital_registration"
	// FlagNotInRegister: the registration number copied isn't in the register,
	// so differential billing is unknown.
	FlagNotInRegister = "hospital_not_in_register"
	// FlagPartNotExtracted: a bill or discharge-summary part grouping made has
	// no extraction. Its lines or facts are missing from the draft.
	FlagPartNotExtracted = "part_not_extracted"
	// FlagNoTextLayer: a page of a bill or discharge summary has no text
	// layer, so what was copied from it can't be grounded.
	FlagNoTextLayer = "page_without_text_layer"
	// FlagUndatedInMultiSegmentStay: a line has no service date in a stay with
	// more than one segment, so no segment can be told for it.
	FlagUndatedInMultiSegmentStay = "undated_line_in_multi_segment_stay"
	// FlagLineValueMissing: a line's quantity, unit price or amount is
	// missing or didn't parse. FlagFractionalQuantity: its quantity isn't a
	// whole number.
	FlagLineValueMissing   = "line_value_missing"
	FlagFractionalQuantity = "fractional_quantity"
	// FlagAmountOverflow: the bills' discounts add up to more than an int64.
	FlagAmountOverflow = "amount_overflow"
	// FlagTreatmentEyeUnknown: an ambulance line follows a cataract, but no
	// eye is named by the procedure or the line.
	FlagTreatmentEyeUnknown = "treatment_eye_unknown"
	// FlagDuplicateLine: a line repeats one on an earlier bill exactly, so it
	// is left out of the engine's facts. FlagPossibleDuplicate: a line nearly
	// matches one on another bill; it runs as it is (duplicates.go).
	FlagDuplicateLine     = "duplicate_line"
	FlagPossibleDuplicate = "possible_duplicate"
	// FlagPatientMismatch: the discharge summary's patient isn't the member.
	FlagPatientMismatch = "patient_mismatch"
)

// ClaimInput is what the claim's own record says: the dates and the amount
// claimed, as the member gave them, and the member's name. They are the
// claim's, not extracted. The name is compared with the discharge summary's
// and kept out of the draft.
type ClaimInput struct {
	Admission    rules.Date
	Discharge    rules.Date
	ClaimedPaise int64
	MemberName   string
}

// Hospital is one entry of the register ADR 0019 describes: a hospital by the
// registration number its pages print.
type Hospital struct {
	Registration        string
	Name                string
	DifferentialBilling rules.Answer
}

// NormalizeInput is everything Normalize reads. Parts is every part grouping
// made, so a part that wasn't extracted is noticed; Pages are the claim's
// classified pages, which say which have a text layer; Index is the wording's
// lookups, and nil leaves the lookups' candidates out. Files names the claim's
// files as parts name them (Part.File), in claim order: a bill's label
// (B1-L007) counts bills by that order, then by first page. The eval passes
// its packet's files in order and the workflow the claim's accepted files in
// the order they were registered, so the two agree whatever the files are
// called. A file Files doesn't list sorts after those it does, by name.
type NormalizeInput struct {
	Claim    ClaimInput
	Files    []string
	Parts    []Part
	Pages    []ClassifiedPage
	Bills    []ExtractedBill
	Facts    []ExtractedFacts
	Register []Hospital
	Index    *policy.Index
}

// Draft is the draft of the engine's facts. Its JSON has no maps and its
// lines are in label order, so the same input always encodes to the same
// bytes. It holds amounts, which the engine needs; the line classifier's
// request is built from it without them (ADR 0020).
type Draft struct {
	Admission           string         `json:"admission"`
	Discharge           string         `json:"discharge"`
	Segments            []DraftSegment `json:"segments"`
	DifferentialBilling rules.Answer   `json:"differential_billing"`
	BillDiscountPaise   int64          `json:"bill_discount_paise"`
	Claim               DraftClaim     `json:"claim"`
	Lines               []DraftLine    `json:"lines"`
	// Flags are sorted, each once.
	Flags []string `json:"flags"`
}

// DraftSegment is a run of days in one kind of room, from and to inclusive.
type DraftSegment struct {
	From string            `json:"from"`
	To   string            `json:"to"`
	Kind rules.SegmentKind `json:"kind"`
}

// DraftClaim is what the discharge summary prints about the condition, as it
// printed it. Judging it (a listed condition, a pre-existing disease) is the
// classifier's (ADR 0019).
type DraftClaim struct {
	Diagnosis *Copied `json:"diagnosis"`
	Procedure *Copied `json:"procedure"`
	Accident  *bool   `json:"accident"`
	Onset     *string `json:"onset"`
	History   *Copied `json:"history"`
}

// DraftLine is one bill line. Label names it in claim order, bills by file and
// first page and lines as extraction found them, by page and printed order
// ("B1-L007"); nothing about a database row is in it (ADR 0017). A value that
// wasn't printed or didn't parse is null, and the line is flagged.
type DraftLine struct {
	Label       string      `json:"label"`
	BillType    PageType    `json:"bill_type"`
	File        string      `json:"file"`
	Page        int         `json:"page"`
	ServiceDate *string     `json:"service_date"`
	Description Description `json:"description"`
	Quantity    *int64      `json:"quantity"`
	UnitPrice   *int64      `json:"unit_price_paise"`
	Amount      *int64      `json:"amount_paise"`
	// Category, Items and Treatment are what the code-side rules propose, each
	// with the rule that fired. The classifier decides.
	Category  *CategoryCandidate  `json:"category_candidate"`
	Items     []ItemCandidate     `json:"item_candidates"`
	Treatment *TreatmentCandidate `json:"treatment_candidate"`
	Flags     []string            `json:"flags"`
	// DuplicateOf is the label of the earlier line this one repeats. Such a
	// line stays in the draft and out of the engine's facts. It is absent
	// from every other line, so their encoding is what it always was.
	DuplicateOf string `json:"duplicate_of,omitempty"`
}

// CategoryCandidate is a category a code-side rule proposes for a line.
type CategoryCandidate struct {
	Category rules.Category `json:"category"`
	Rule     string         `json:"rule"`
	// Clause is the wording's clause the rule follows, when it follows one.
	Clause string `json:"clause,omitempty"`
}

// ItemCandidate is an Annexure A item the lookup thinks a line may be. The
// item's note may say it is payable, so a candidate is never a decision.
type ItemCandidate struct {
	ID      string `json:"id"`
	List    string `json:"list"`
	Rule    string `json:"rule"`
	Matched string `json:"matched"`
}

// TreatmentCandidate is the treatment a code-side rule ties a line to.
type TreatmentCandidate struct {
	Kind rules.TreatmentKind `json:"kind"`
	Eye  rules.Eye           `json:"eye,omitempty"`
	Rule string              `json:"rule"`
}

func (d *Draft) flag(names ...string) {
	d.Flags = addFlag(d.Flags, names...)
}

func addFlag(flags []string, names ...string) []string {
	for _, n := range names {
		if !slices.Contains(flags, n) {
			flags = append(flags, n)
		}
	}
	return flags
}

// claimOrder compares two parts by their file's place in files, then by first
// page. A file that files doesn't list comes after every file it does, and
// those compare by name, so the order is total even for a caller that left
// files out.
func claimOrder(files []string) func(a, b Part) int {
	rank := make(map[string]int, len(files))
	for i, f := range files {
		if _, seen := rank[f]; !seen {
			rank[f] = i
		}
	}
	at := func(f string) int {
		if r, ok := rank[f]; ok {
			return r
		}
		return len(files)
	}
	return func(a, b Part) int {
		return cmp.Or(cmp.Compare(at(a.File), at(b.File)), cmp.Compare(a.File, b.File), cmp.Compare(a.FirstPage, b.FirstPage))
	}
}

// Normalize builds the draft. See the flags above for everything it can't
// settle. It never fails: whatever it can't read is flagged, and the draft
// says what it is missing.
func Normalize(in NormalizeInput) Draft {
	d := Draft{
		Segments: []DraftSegment{}, Lines: []DraftLine{}, Flags: []string{},
		DifferentialBilling: rules.AnswerUnknown,
	}

	// The parts that weren't extracted.
	for _, p := range in.Parts {
		switch p.Type {
		case PageHospitalBill, PagePharmacyBill:
			if !slices.ContainsFunc(in.Bills, func(b ExtractedBill) bool { return samePart(b.Part, p) }) {
				d.flag(FlagPartNotExtracted)
			}
		case PageDischargeSummary:
			if !slices.ContainsFunc(in.Facts, func(f ExtractedFacts) bool { return samePart(f.Part, p) }) {
				d.flag(FlagPartNotExtracted)
			}
		case PageClaimForm, PagePhotoID, PageAdmissionAdvice, PagePaymentReceipt, PageInvestigationReport,
			PagePrescription, PageOTNotes, PageImplantInvoice, PageBankDetails, PageKYC, PageOther:
		}
	}

	// The discharge summaries, in claim order: the first is the one used.
	inClaimOrder := claimOrder(in.Files)
	summaries := slices.Clone(in.Facts)
	slices.SortStableFunc(summaries, func(a, b ExtractedFacts) int { return inClaimOrder(a.Part, b.Part) })
	var facts *ExtractedFacts
	switch len(summaries) {
	case 0:
		d.flag(FlagNoDischargeSummary)
	default:
		facts = &summaries[0]
		if len(summaries) > 1 {
			d.flag(FlagMultipleSummaries)
		}
	}

	// The dates: the summary's, checked against the claim's own.
	adm, dis := in.Claim.Admission, in.Claim.Discharge
	if facts != nil {
		pick := func(own rules.Date, f *FactDate) rules.Date {
			switch {
			case f == nil:
				d.flag(FlagFactsDateMissing)
				return own
			case own != f.Date:
				d.flag(FlagDatesDisagree)
			}
			return f.Date
		}
		adm, dis = pick(adm, facts.Admission), pick(dis, facts.Discharge)
		d.flag(facts.Flags...)
	}
	if adm.IsZero() || dis.IsZero() {
		d.flag(FlagNoDates)
	}
	d.Admission, d.Discharge = isoOrEmpty(adm), isoOrEmpty(dis)

	// The pages with no text layer, among the bills' and the summary's.
	noLayer := func(file string, page int) bool {
		return slices.ContainsFunc(in.Pages, func(p ClassifiedPage) bool {
			return p.ID.File == file && p.ID.Page == page && !p.HasTextLayer
		})
	}
	if facts != nil {
		for pg := facts.Part.FirstPage; pg <= facts.Part.LastPage; pg++ {
			if noLayer(facts.Part.File, pg) {
				d.flag(FlagNoTextLayer)
			}
		}
		for _, c := range facts.Failed() {
			d.flag(checkFlag(c))
		}
	}

	// The patient the summary names, against the member. A summary that names
	// none says nothing either way.
	if facts != nil && facts.Patient != nil && facts.Patient.Text != "" &&
		in.Claim.MemberName != "" && !SamePatient(facts.Patient.Text, in.Claim.MemberName) {
		d.flag(FlagPatientMismatch)
	}

	// The condition facts, as the summary printed them.
	if facts != nil {
		d.Claim = DraftClaim{Diagnosis: facts.Diagnosis, Procedure: facts.Procedure, History: facts.History}
		if facts.Accident != nil {
			yes := facts.Accident.Yes
			d.Claim.Accident = &yes
		}
		if facts.Onset != nil {
			iso := facts.Onset.ISO
			d.Claim.Onset = &iso
		}
	}

	// The register.
	switch {
	case facts == nil || facts.HospitalRegistration == nil || facts.HospitalRegistration.Text == "":
		d.flag(FlagNoRegistration)
	default:
		i := slices.IndexFunc(in.Register, func(h Hospital) bool {
			return strings.EqualFold(foldSpace(h.Registration), foldSpace(facts.HospitalRegistration.Text))
		})
		if i < 0 {
			d.flag(FlagNotInRegister)
		} else {
			d.DifferentialBilling = in.Register[i].DifferentialBilling
		}
	}

	// The bills, in claim order.
	bills := slices.Clone(in.Bills)
	slices.SortStableFunc(bills, func(a, b ExtractedBill) int { return inClaimOrder(a.Part, b.Part) })
	for _, b := range bills {
		for pg := b.Part.FirstPage; pg <= b.Part.LastPage; pg++ {
			if noLayer(b.Part.File, pg) {
				d.flag(FlagNoTextLayer)
			}
		}
		for _, c := range b.Failed() {
			if c.Line < 0 {
				d.flag(checkFlag(c))
			}
		}
		if b.SecondPass.Disagrees() {
			d.flag(FlagPassesDisagree)
		}
		if b.Discount != nil {
			sum, ok := addExact(d.BillDiscountPaise, b.Discount.Paise)
			if !ok {
				d.flag(FlagAmountOverflow)
			}
			d.BillDiscountPaise = sum
		}
	}

	// The stay: printed, or inferred from the lines, or neither.
	var segs []rules.Segment
	switch {
	case facts != nil && len(facts.Stay) > 0:
		for _, e := range facts.Stay {
			if e.Kind == "" || e.From == nil || e.To == nil {
				d.flag(FlagStayUnreadable)
				continue
			}
			segs = append(segs, rules.Segment{From: e.From.Date, To: e.To.Date, Kind: e.Kind})
		}
		if !slices.Contains(d.Flags, FlagStayUnreadable) && tileError(adm, dis, segs) != "" {
			d.flag(FlagStayNotTiled)
		}
	default:
		if kind, ok := inferStayKind(bills); ok && !adm.IsZero() && !dis.IsZero() && !dis.Before(adm) {
			segs = []rules.Segment{{From: adm, To: dis, Kind: kind}}
			d.flag(FlagStayInferred)
		} else {
			d.flag(FlagNoStay)
		}
	}
	for _, s := range segs {
		d.Segments = append(d.Segments, DraftSegment{From: s.From.String(), To: s.To.String(), Kind: s.Kind})
	}

	// The lines.
	treatment := claimTreatment(d.Claim.Procedure, in.Index)
	if treatment == nil && (d.Claim.Procedure == nil || d.Claim.Procedure.Text == "") {
		treatment = billTreatment(bills)
	}
	for bi, b := range bills {
		for li, l := range b.Lines {
			d.Lines = append(d.Lines, normalizeLine(in, segs, treatment, bi, li, b, l, noLayer(b.Part.File, l.Page)))
		}
	}
	markDuplicates(d.Lines)
	slices.Sort(d.Flags)
	return d
}

// markDuplicates records on the lines what FindDuplicates found.
func markDuplicates(lines []DraftLine) {
	m := FindDuplicates(lines)
	for i := range lines {
		l := &lines[i]
		if of, ok := m.Exact[l.Label]; ok {
			l.DuplicateOf = of
			l.Flags = addFlag(l.Flags, FlagDuplicateLine)
		}
		if slices.Contains(m.Near, l.Label) {
			l.Flags = addFlag(l.Flags, FlagPossibleDuplicate)
		}
		slices.Sort(l.Flags)
	}
}

// samePart reports whether two parts are the same range of the same file.
func samePart(a, b Part) bool {
	return a.File == b.File && a.Type == b.Type && a.FirstPage == b.FirstPage && a.LastPage == b.LastPage
}

func isoOrEmpty(d rules.Date) string {
	if d.IsZero() {
		return ""
	}
	return d.String()
}

func checkFlag(c Check) string { return "check_" + string(c.Name) }

// normalizeLine builds one line and runs the code-side rules on it.
func normalizeLine(in NormalizeInput, segs []rules.Segment, treatment *claimTreatmentFact,
	bi, li int, b ExtractedBill, l ExtractedLine, noLayer bool) DraftLine {
	out := DraftLine{
		Label: fmt.Sprintf("B%d-L%03d", bi+1, li+1), BillType: b.Part.Type, File: b.Part.File, Page: l.Page,
		Description: l.Description, Items: []ItemCandidate{}, Flags: slices.Clone(l.Flags),
	}
	if out.Flags == nil {
		out.Flags = []string{}
	}
	if l.ServiceDate != nil {
		iso := l.ServiceDate.String()
		out.ServiceDate = &iso
	}
	if l.Quantity != nil {
		if q, whole := l.Quantity.Whole(); whole {
			out.Quantity = &q
		} else {
			out.Flags = addFlag(out.Flags, FlagFractionalQuantity)
		}
	}
	if l.UnitPrice != nil {
		p := l.UnitPrice.Paise
		out.UnitPrice = &p
	}
	if l.Amount != nil {
		p := l.Amount.Paise
		out.Amount = &p
	}
	if out.Quantity == nil || out.UnitPrice == nil || out.Amount == nil {
		out.Flags = addFlag(out.Flags, FlagLineValueMissing)
	}
	for _, c := range b.Failed() {
		if c.Line == li {
			out.Flags = addFlag(out.Flags, checkFlag(c))
		}
	}
	if noLayer {
		out.Flags = addFlag(out.Flags, FlagNoTextLayer)
	}
	if l.ServiceDate == nil && len(segs) > 1 {
		out.Flags = addFlag(out.Flags, FlagUndatedInMultiSegmentStay)
	}
	applyCodeRules(&out, l, segs, treatment, in.Index)
	slices.Sort(out.Flags)
	return out
}

// tileError says why segments don't tile admission to discharge, or "" when
// they do: the engine's own rule (internal/rules/check.go).
func tileError(adm, dis rules.Date, segs []rules.Segment) string {
	switch {
	case adm.IsZero() || dis.IsZero():
		return "no admission or discharge date"
	case dis.Before(adm):
		return fmt.Sprintf("the discharge on %s is before the admission on %s", dis, adm)
	case len(segs) == 0:
		return "no segments"
	}
	next := adm
	for i, s := range segs {
		switch {
		case s.From != next:
			return fmt.Sprintf("segment %d starts on %s, want %s", i+1, s.From, next)
		case s.To.Before(s.From):
			return fmt.Sprintf("segment %d ends on %s, before it starts on %s", i+1, s.To, s.From)
		case s.To.After(dis):
			return fmt.Sprintf("segment %d ends on %s, after the discharge on %s", i+1, s.To, dis)
		case s.To == dis && i != len(segs)-1:
			return fmt.Sprintf("segment %d starts after the discharge on %s", i+2, dis)
		case s.To == dis:
			return ""
		}
		var err error
		if next, err = s.To.AddDays(1); err != nil {
			return err.Error()
		}
	}
	return fmt.Sprintf("the segments end on %s, before the discharge on %s", segs[len(segs)-1].To, dis)
}

// ClaimContext is what the packet checklist needs, derived from the packet:
// surgery is a procedure the discharge summary copied, an implant is billed
// when a line has the implant candidate or the packet has an implant invoice
// among its parts, and the amount claimed is the claim's own (ADR 0017).
func (d Draft) ClaimContext(claimedPaise int64, parts []Part) ClaimContext {
	c := ClaimContext{ClaimedPaise: claimedPaise, Surgery: d.Claim.Procedure != nil && d.Claim.Procedure.Text != ""}
	for _, l := range d.Lines {
		if l.Category != nil && l.Category.Category == rules.CategoryImplantsDevices {
			c.ImplantBilled = true
		}
	}
	if slices.Contains(PartTypes(parts), PageImplantInvoice) {
		c.ImplantBilled = true
	}
	return c
}
