package extraction

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// FlagPassesDisagree marks a line, a bill or a draft whose second reading of
// a page with no text layer differs from the first, or couldn't be made
// (ADR 0028). The first reading's values are kept; a person decides.
const FlagPassesDisagree = "passes_disagree"

// SecondSample is the Sample index of the second pass's requests. It joins
// the request's hash and is never sent to the model (ADR 0014).
const SecondSample = 1

// SecondPass records a second reading of the parts of a bill or a
// discharge summary that include a page with no text layer, and how it
// compared with the first. It records field names and line positions, never
// the values themselves.
type SecondPass struct {
	Ranges []RangeComparison `json:"ranges"`
}

// RangeComparison is one range's comparison. A discharge summary has one,
// with First and Last its pages.
type RangeComparison struct {
	First int `json:"first_page"`
	Last  int `json:"last_page"`
	// Unconfirmed says why the second pass gave nothing to compare: it failed
	// its schema after its re-ask, stopped, or ran out of output tokens. The
	// range then counts as a disagreement.
	Unconfirmed string `json:"unconfirmed,omitempty"`
	// Differences name what differed: "bill_number", "line 3 amount".
	Differences []string `json:"differences,omitempty"`
}

// Disagrees reports whether the second pass differed anywhere, or couldn't
// confirm a range.
func (s *SecondPass) Disagrees() bool {
	if s == nil {
		return false
	}
	for _, r := range s.Ranges {
		if r.Unconfirmed != "" || len(r.Differences) > 0 {
			return true
		}
	}
	return false
}

// diff collects differences by name.
type diff struct{ names []string }

func (d *diff) add(format string, args ...any) {
	d.names = append(d.names, fmt.Sprintf(format, args...))
}

func sameText(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return foldSpace(*a) == foldSpace(*b)
}

// sameAmount compares two printed amounts as parsed (1,200.00 is 1200.00),
// and as text when either doesn't parse.
func sameAmount(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	pa, ea := ParseAmount(*a)
	pb, eb := ParseAmount(*b)
	if ea == nil && eb == nil {
		return pa == pb
	}
	return foldSpace(*a) == foldSpace(*b)
}

// sameQuantity compares two printed quantities as parsed (3 is 3.0).
func sameQuantity(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	qa, ea := ParseQuantity(*a)
	qb, eb := ParseQuantity(*b)
	if ea != nil || eb != nil {
		return foldSpace(*a) == foldSpace(*b)
	}
	trim := func(q Quantity) Quantity {
		for q.Scale > 0 && q.Units%10 == 0 {
			q.Units, q.Scale = q.Units/10, q.Scale-1
		}
		return q
	}
	qa, qb = trim(qa), trim(qb)
	return qa.Units == qb.Units && qa.Scale == qb.Scale
}

// sameDate compares two printed dates as parsed against the claim's
// admission, and as text when either doesn't parse.
func sameDate(a, b *string, admission rules.Date) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	da, ea := ParseDate(*a, admission)
	db, eb := ParseDate(*b, admission)
	if ea == nil && eb == nil {
		return da == db
	}
	return foldSpace(*a) == foldSpace(*b)
}

// rangeLines are the lines of the answers inside one range, each with the
// file page it prints on (-1 when the page isn't a number) and its index
// among the bill's lines in its pass.
type rangeLine struct {
	line  Line
	page  int
	index int
}

// rangeView is what one pass says about one range of a bill: the header's
// first printed value for each field, the totals' last, and the lines.
type rangeView struct {
	header BillHeader
	lines  []rangeLine
}

// viewOf gathers the answers inside first..last. start is the index of the
// first line of answers[0] among the bill's lines, which is how a flag finds
// its line (Assemble appends lines in answer order).
func viewOf(answers []RangeAnswer, first, last int) rangeView {
	var v rangeView
	n := 0
	for _, a := range answers {
		inside := a.First >= first && a.Last <= last
		for _, l := range a.Items.Lines {
			if inside {
				page := -1
				if k, err := strconv.Atoi(l.Page); err == nil {
					page = a.First + k - 1
				}
				v.lines = append(v.lines, rangeLine{line: l, page: page, index: n})
			}
			n++
		}
		if !inside {
			continue
		}
		h := a.Items.Bill
		v.header.BillNumber = firstSet(v.header.BillNumber, h.BillNumber)
		v.header.BillDate = firstSet(v.header.BillDate, h.BillDate)
		v.header.PatientName = firstSet(v.header.PatientName, h.PatientName)
		v.header.HospitalName = firstSet(v.header.HospitalName, h.HospitalName)
		for _, t := range []struct {
			dst **string
			src *string
		}{{&v.header.GrossTotal, h.GrossTotal}, {&v.header.Discount, h.Discount}, {&v.header.NetTotal, h.NetTotal}} {
			if t.src != nil {
				*t.dst = t.src
			}
		}
	}
	return v
}

// compareRange compares two passes' views of one range, and says which of
// the first pass's lines (by index among the bill's lines) to flag. When the
// passes returned different numbers of lines no pairing can resolve, so every
// line of the range is flagged.
func compareRange(first, second rangeView, admission rules.Date) (differences []string, flagged []int) {
	var d diff
	h1, h2 := first.header, second.header
	if !sameText(h1.BillNumber, h2.BillNumber) {
		d.add("bill_number")
	}
	if !sameDate(h1.BillDate, h2.BillDate, admission) {
		d.add("bill_date")
	}
	if !sameText(h1.PatientName, h2.PatientName) {
		d.add("patient_name")
	}
	if !sameText(h1.HospitalName, h2.HospitalName) {
		d.add("hospital_name")
	}
	if !sameAmount(h1.GrossTotal, h2.GrossTotal) {
		d.add("gross_total")
	}
	if !sameAmount(h1.Discount, h2.Discount) {
		d.add("discount")
	}
	if !sameAmount(h1.NetTotal, h2.NetTotal) {
		d.add("net_total")
	}
	if len(first.lines) != len(second.lines) {
		d.add("line_count")
		for _, l := range first.lines {
			flagged = append(flagged, l.index)
		}
		return d.names, flagged
	}
	for i, a := range first.lines {
		b := second.lines[i]
		var fields []string
		if a.page != b.page || (a.page < 0 && a.line.Page != b.line.Page) {
			fields = append(fields, "page")
		}
		if NormalizeDescription(a.line.Description).Text != NormalizeDescription(b.line.Description).Text {
			fields = append(fields, "description")
		}
		if !sameDate(a.line.ServiceDate, b.line.ServiceDate, admission) {
			fields = append(fields, "service_date")
		}
		if !sameQuantity(a.line.Quantity, b.line.Quantity) {
			fields = append(fields, "quantity")
		}
		if !sameAmount(a.line.UnitPrice, b.line.UnitPrice) {
			fields = append(fields, "unit_price")
		}
		if !sameAmount(a.line.Amount, b.line.Amount) {
			fields = append(fields, "amount")
		}
		if len(fields) > 0 {
			d.add("line %d %s", i+1, strings.Join(fields, ", "))
			flagged = append(flagged, a.index)
		}
	}
	return d.names, flagged
}

// compareFacts names the fields of a discharge summary that two readings
// copy differently.
func compareFacts(a, b ClaimFacts, admission rules.Date) []string {
	var d diff
	for _, f := range []struct {
		name string
		a, b *string
	}{
		{"document_number", a.DocumentNumber, b.DocumentNumber},
		{"patient_name", a.PatientName, b.PatientName},
		{"hospital_registration", a.HospitalRegistration, b.HospitalRegistration},
		{"diagnosis", a.Diagnosis, b.Diagnosis},
		{"procedure", a.Procedure, b.Procedure},
		{"treating_doctor", a.TreatingDoctor, b.TreatingDoctor},
		{"history", a.History, b.History},
	} {
		if !sameText(f.a, f.b) {
			d.add("%s", f.name)
		}
	}
	for _, f := range []struct {
		name string
		a, b *string
	}{
		{"admission_date", a.AdmissionDate, b.AdmissionDate},
		{"discharge_date", a.DischargeDate, b.DischargeDate},
		{"onset_date", a.OnsetDate, b.OnsetDate},
		{"surgery_date", a.SurgeryDate, b.SurgeryDate},
	} {
		if !sameDate(f.a, f.b, admission) {
			d.add("%s", f.name)
		}
	}
	if !sameAccident(a.Accident, b.Accident) {
		d.add("accident")
	}
	if len(a.Stay) != len(b.Stay) {
		d.add("stay_rows")
		return d.names
	}
	for i := range a.Stay {
		ra, rb := a.Stay[i], b.Stay[i]
		if foldSpace(ra.Label) != foldSpace(rb.Label) || !sameDate(ra.From, rb.From, admission) || !sameDate(ra.To, rb.To, admission) {
			d.add("stay row %d", i+1)
		}
	}
	return d.names
}

func sameAccident(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	ya, ea := ParseAccident(*a)
	yb, eb := ParseAccident(*b)
	if ea == nil && eb == nil {
		return ya == yb
	}
	return foldSpace(*a) == foldSpace(*b)
}
