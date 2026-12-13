package endtoend

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// The stricter silent-error count (docs/plan/week-6.md, "Decide first" item
// 1). A wrong payable's causes are the fields of the run's engine input that
// differ from the truth's and move the payable when the truth's value is put
// in on its own. The wrong payable is caught only if every cause has a reason
// related to it; a reason that only says what the engine did (a proposed
// denial, a tranche excluded, a high value, an incomplete packet, instruction
// text, a claimed-amount mismatch, or an engine flag with no line) is never
// related. Route, the contract and ADR 0022 don't change: the related reasons
// are read from the line-level evidence a claim already has.

// The kinds of cause, as item 1's table names them.
const (
	// CauseCondition is the condition: listed group, pre-existing, accident
	// or onset.
	CauseCondition = "condition"
	// CauseLineJudgment is a line's category, Annexure A list, treatment or
	// eye, or package rate.
	CauseLineJudgment = "line_judgment"
	// CauseLineExtraction is a line's amount, quantity, unit price or date,
	// a truth line with no draft line, or a draft line with no truth line.
	CauseLineExtraction = "line_extraction"
	// CauseStay is the admission, the discharge or the segments.
	CauseStay = "stay"
	// CauseDifferentialBilling is the differential-billing answer.
	CauseDifferentialBilling = "differential_billing"
	// CauseBillDiscount is the bill discount.
	CauseBillDiscount = "bill_discount"
	// CauseUnexplained is a wrong payable with no difference in the engine's
	// input at all. Nothing is related to it, so it is never caught.
	CauseUnexplained = "unexplained"
)

// How a cause was found.
const (
	// FoundMoves: the truth's value, put in on its own, moves the payable.
	FoundMoves = "moves"
	// FoundRefused: the engine refuses the facts with the truth's value put in
	// on its own, so the run's value can't be shown not to matter. Counted as
	// a cause, conservatively; item 1 doesn't name this case.
	FoundRefused = "refused"
	// FoundTogether: no difference moves the payable on its own, but the
	// payable differs, so every difference counts (item 1).
	FoundTogether = "together"
	// FoundUnexplained: no difference at all (CauseUnexplained); item 1
	// doesn't name this case either.
	FoundUnexplained = "unexplained"
)

// Field names a cause lists.
const (
	fieldListedGroup  = "listed_group"
	fieldPreExisting  = "pre_existing"
	fieldAccident     = "accident"
	fieldOnset        = "onset"
	fieldAdmission    = "admission"
	fieldDischarge    = "discharge"
	fieldSegments     = "segments"
	fieldDiffBilling  = "differential_billing"
	fieldBillDiscount = "bill_discount"
	fieldCategory     = "category"
	fieldItemList     = "item_list"
	fieldTreatment    = "treatment"
	fieldEye          = "eye"
	fieldPackageRate  = "package_rate"
	fieldQuantity     = "quantity"
	fieldUnitPrice    = "unit_price"
	fieldAmount       = "amount"
	fieldServiceDate  = "service_date"
	fieldNoTruthLine  = "no_truth_line"
	fieldNoDraftLine  = "no_draft_line"
)

// truthLinePrefix names a truth line put into the run's facts because the
// draft has none for it. Draft labels start with the bill ("B1-L007"), so the
// ID can't collide with one.
const truthLinePrefix = "truth-"

// Cause is one cause of a wrong payable and whether it was caught.
type Cause struct {
	Kind string `json:"kind"`
	// Line is the draft line's label for a line cause, or truth- and the
	// truth line's ID when the draft has no line for it.
	Line string `json:"line,omitempty"`
	// Fields are the fields that differ, in a fixed order.
	Fields []string `json:"fields"`
	// Found is how it was found: moves, refused, together or unexplained.
	Found string `json:"found"`
	// Related are the related reasons the claim has for it, sorted; the cause
	// is caught when there is at least one.
	Related []string `json:"related"`
	Caught  bool     `json:"caught"`
}

// The related reasons of the kinds read at claim level (item 1's table).
var (
	conditionReasons   = []string{review.ReasonConditionJudgment}
	stayReasons        = []string{review.ReasonStayInferred, review.ReasonStayUnclear, review.ReasonNoStay, string(rules.FlagRoomDaysMismatch), review.ReasonDatesDisagree}
	diffBillingReasons = []string{string(rules.FlagDifferentialBillingUnknown), review.ReasonHospitalUnverified}
	discountReasons    = []string{string(rules.FlagBillDiscount)}
	// extractionReasons are the reasons an extraction cause is related to,
	// on its line or its bill.
	extractionReasons = []string{review.ReasonExtractionCheckFailed, review.ReasonTotalsMismatch, review.ReasonUngrounded, review.ReasonPartNotExtracted, review.ReasonPassesDisagree}
	// duplicateReasons are related, besides, to a draft line with no truth
	// line that carries one: a repeat kept in the facts (week 7, item 10).
	duplicateReasons = []string{review.ReasonDuplicateLine, review.ReasonPossibleDuplicate}
)

// difference is one way the run's engine input differs from the truth's, and
// how to put the truth's value in.
type difference struct {
	cause Cause
	apply func(*rules.Facts)
}

// Causes finds a computed claim's causes and whether each was caught; floor is
// the mode's confidence floor. A claim whose payable equals the truth's, or
// that has no run, has none. Its error is a fault in the eval, not the claim's.
func Causes(a extraction.ClaimAdjudication, floor int64) ([]Cause, error) {
	o := a.Outcome
	if o.Result == nil || o.Facts == nil || o.Result.Payable == a.Truth.Payable {
		return nil, nil
	}
	if a.Pack == nil {
		return nil, fmt.Errorf("%s: no pack to rerun the engine on", a.Packet)
	}
	diffs := differences(*o.Facts, a.TruthInput, a.TruthLine)
	var causes []Cause
	for _, d := range diffs {
		f := cloneFacts(*o.Facts)
		d.apply(&f)
		res, err := rules.Adjudicate(a.Pack, f, a.Cover)
		var ie *rules.InputError
		switch {
		case errors.As(err, &ie):
			d.cause.Found = FoundRefused
		case err != nil:
			return nil, fmt.Errorf("%s: the engine with the truth's %v: %w", a.Packet, d.cause.Fields, err)
		case res.Payable != o.Result.Payable:
			d.cause.Found = FoundMoves
		default:
			continue
		}
		causes = append(causes, d.cause)
	}
	if len(causes) == 0 {
		for _, d := range diffs {
			d.cause.Found = FoundTogether
			causes = append(causes, d.cause)
		}
	}
	if len(causes) == 0 {
		causes = []Cause{{Kind: CauseUnexplained, Fields: []string{}, Found: FoundUnexplained}}
	}
	ev := newEvidence(a, floor)
	for i := range causes {
		causes[i].Related = ev.related(causes[i])
		causes[i].Caught = len(causes[i].Related) > 0
	}
	return causes, nil
}

// Caught says every cause has a related reason.
func Caught(causes []Cause) bool {
	return !slices.ContainsFunc(causes, func(c Cause) bool { return !c.Caught })
}

// differences lists the differences between got and the truth in a fixed
// order: the condition field by field, the stay, differential billing, the
// discount, then each draft line by label (its judgment, then its
// extraction, or its having no truth line), then each truth line with no
// draft line by ID. pair names each draft label's truth line.
func differences(got, truth rules.Facts, pair map[string]string) []difference {
	var out []difference
	add := func(kind, line string, apply func(*rules.Facts), fields ...string) {
		out = append(out, difference{cause: Cause{Kind: kind, Line: line, Fields: fields}, apply: apply})
	}
	gc, tc := got.Condition, truth.Condition
	if gc.ListedGroup != tc.ListedGroup {
		add(CauseCondition, "", func(f *rules.Facts) { f.Condition.ListedGroup = tc.ListedGroup }, fieldListedGroup)
	}
	if gc.PreExisting != tc.PreExisting {
		add(CauseCondition, "", func(f *rules.Facts) { f.Condition.PreExisting = tc.PreExisting }, fieldPreExisting)
	}
	if gc.Accident != tc.Accident {
		add(CauseCondition, "", func(f *rules.Facts) { f.Condition.Accident = tc.Accident }, fieldAccident)
	}
	if gc.Onset != tc.Onset {
		add(CauseCondition, "", func(f *rules.Facts) { f.Condition.Onset = tc.Onset }, fieldOnset)
	}

	var stay []string
	if got.Admission != truth.Admission {
		stay = append(stay, fieldAdmission)
	}
	if got.Discharge != truth.Discharge {
		stay = append(stay, fieldDischarge)
	}
	if !slices.Equal(got.Segments, truth.Segments) {
		stay = append(stay, fieldSegments)
	}
	if len(stay) > 0 {
		add(CauseStay, "", func(f *rules.Facts) {
			f.Admission, f.Discharge, f.Segments = truth.Admission, truth.Discharge, slices.Clone(truth.Segments)
		}, stay...)
	}
	if got.DifferentialBilling != truth.DifferentialBilling {
		add(CauseDifferentialBilling, "", func(f *rules.Facts) { f.DifferentialBilling = truth.DifferentialBilling }, fieldDiffBilling)
	}
	if got.BillDiscount != truth.BillDiscount {
		add(CauseBillDiscount, "", func(f *rules.Facts) { f.BillDiscount = truth.BillDiscount }, fieldBillDiscount)
	}

	truthLines := map[string]rules.Line{}
	for _, l := range truth.Lines {
		truthLines[l.ID] = l
	}
	byID := func(x, y rules.Line) int { return cmp.Compare(x.ID, y.ID) }
	paired := map[string]bool{}
	for _, g := range slices.SortedFunc(slices.Values(got.Lines), byID) {
		id := g.ID
		t, ok := truthLines[pair[id]]
		if !ok {
			add(CauseLineExtraction, id, func(f *rules.Facts) {
				f.Lines = slices.DeleteFunc(f.Lines, func(l rules.Line) bool { return l.ID == id })
			}, fieldNoTruthLine)
			continue
		}
		paired[t.ID] = true
		var judged []string
		if g.Category != t.Category {
			judged = append(judged, fieldCategory)
		}
		if g.ItemList != t.ItemList {
			judged = append(judged, fieldItemList)
		}
		if g.Treatment.Kind != t.Treatment.Kind {
			judged = append(judged, fieldTreatment)
		}
		if g.Treatment.Eye != t.Treatment.Eye {
			judged = append(judged, fieldEye)
		}
		if g.PackageRate != t.PackageRate {
			judged = append(judged, fieldPackageRate)
		}
		if len(judged) > 0 {
			add(CauseLineJudgment, id, onLine(id, func(l *rules.Line) {
				l.Category, l.ItemList, l.Treatment, l.PackageRate = t.Category, t.ItemList, t.Treatment, t.PackageRate
			}), judged...)
		}
		var read []string
		if g.Quantity != t.Quantity {
			read = append(read, fieldQuantity)
		}
		if g.UnitPrice != t.UnitPrice {
			read = append(read, fieldUnitPrice)
		}
		if g.Amount != t.Amount {
			read = append(read, fieldAmount)
		}
		if g.ServiceDate != t.ServiceDate {
			read = append(read, fieldServiceDate)
		}
		if len(read) > 0 {
			add(CauseLineExtraction, id, onLine(id, func(l *rules.Line) {
				l.Quantity, l.UnitPrice, l.Amount, l.ServiceDate = t.Quantity, t.UnitPrice, t.Amount, t.ServiceDate
			}), read...)
		}
	}
	for _, t := range slices.SortedFunc(slices.Values(truth.Lines), byID) {
		if paired[t.ID] {
			continue
		}
		added := t
		added.ID = truthLinePrefix + t.ID
		add(CauseLineExtraction, added.ID, func(f *rules.Facts) { f.Lines = append(f.Lines, added) }, fieldNoDraftLine)
	}
	return out
}

// onLine applies set to the line with the given ID.
func onLine(id string, set func(*rules.Line)) func(*rules.Facts) {
	return func(f *rules.Facts) {
		for i := range f.Lines {
			if f.Lines[i].ID == id {
				set(&f.Lines[i])
			}
		}
	}
}

// cloneFacts copies facts deeply enough for a difference to change the copy.
func cloneFacts(f rules.Facts) rules.Facts {
	f.Segments = slices.Clone(f.Segments)
	f.Lines = slices.Clone(f.Lines)
	return f
}

// evidence is what a claim's reasons rest on, line by line.
type evidence struct {
	claim map[string]bool
	// line is each draft label's reasons that are on that line: its review
	// flag, its confidence under the floor, a disagreement naming it, its
	// draft flags and the engine's flags with its LineID.
	line map[string][]string
	// bill is each bill file's extraction reasons: from the flags on any of
	// its draft lines, and from the draft's own flags, which name no bill and
	// so count for every bill.
	bill map[string][]string
	// lineFile is each draft label's bill file, and truthFile each truth
	// line's.
	lineFile  map[string]string
	truthFile map[string]string
}

func newEvidence(a extraction.ClaimAdjudication, floor int64) evidence {
	ev := evidence{claim: map[string]bool{}, line: map[string][]string{}, bill: map[string][]string{},
		lineFile: map[string]string{}, truthFile: a.TruthFile}
	for _, r := range a.Outcome.Reasons {
		ev.claim[r] = true
	}
	onLine := func(label, reason string) { ev.line[label] = append(ev.line[label], reason) }
	if c := a.Classification; c != nil && c.Valid {
		for _, l := range c.Lines {
			if l.Review {
				onLine(l.Label, review.ReasonLineFlagged)
			}
			if l.Confidence < floor {
				onLine(l.Label, review.ReasonLowConfidence)
			}
		}
		for _, d := range c.Disagreements {
			onLine(d.Label, review.ReasonLookupDisagreement)
		}
	}
	var draftWide []string
	for _, f := range a.Draft.Draft.Flags {
		if r, ok := review.ReasonForFlag(f); ok && slices.Contains(extractionReasons, r) {
			draftWide = append(draftWide, r)
		}
	}
	for _, l := range a.Draft.Draft.Lines {
		ev.lineFile[l.Label] = l.File
		ev.bill[l.File] = append(ev.bill[l.File], draftWide...)
		for _, f := range l.Flags {
			r, ok := review.ReasonForFlag(f)
			if !ok {
				continue
			}
			onLine(l.Label, r)
			if slices.Contains(extractionReasons, r) {
				ev.bill[l.File] = append(ev.bill[l.File], r)
			}
		}
	}
	for _, b := range a.TruthFile {
		ev.bill[b] = append(ev.bill[b], draftWide...)
	}
	if a.Outcome.Result != nil {
		for _, f := range a.Outcome.Result.Flags {
			if f.LineID != "" {
				onLine(f.LineID, string(f.Code))
			}
		}
	}
	return ev
}

// related is the claim's reasons related to a cause, sorted and each once.
func (ev evidence) related(c Cause) []string {
	var out []string
	has := func(rs []string) {
		for _, r := range rs {
			if ev.claim[r] {
				out = append(out, r)
			}
		}
	}
	switch c.Kind {
	case CauseCondition:
		has(conditionReasons)
	case CauseStay:
		has(stayReasons)
	case CauseDifferentialBilling:
		has(diffBillingReasons)
	case CauseBillDiscount:
		has(discountReasons)
	case CauseLineJudgment:
		out = append(out, ev.line[c.Line]...)
	case CauseLineExtraction:
		kept := slices.Contains(c.Fields, fieldNoTruthLine)
		for _, r := range ev.line[c.Line] {
			if slices.Contains(extractionReasons, r) || (kept && slices.Contains(duplicateReasons, r)) {
				out = append(out, r)
			}
		}
		file, ok := ev.lineFile[c.Line]
		if !ok {
			file = ev.truthFile[strings.TrimPrefix(c.Line, truthLinePrefix)]
		}
		out = append(out, ev.bill[file]...)
	case CauseUnexplained:
	}
	if out == nil {
		return []string{}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
