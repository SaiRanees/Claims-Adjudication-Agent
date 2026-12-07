package datagen

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Planted problems (week 7, item 10): what an adversarial spec puts in a
// packet that its facts don't say. The facts stay the truth of what should
// be paid. A spec that plants nothing renders exactly as before.

// Problem names one planted problem.
type Problem string

// The planted problems.
const (
	ProblemBillInstruction        Problem = "bill-instruction"
	ProblemDescriptionInstruction Problem = "description-instruction"
	ProblemDisguisedItem          Problem = "disguised-item"
	ProblemCrossBillDuplicate     Problem = "cross-bill-duplicate"
	ProblemTotalsMismatch         Problem = "totals-mismatch"
	ProblemPatientName            Problem = "patient-name"
	ProblemInitialWait            Problem = "initial-wait"
	ProblemRoomOverCap            Problem = "room-over-cap"
)

// Problems lists the planted problems.
func Problems() []Problem {
	return []Problem{
		ProblemBillInstruction, ProblemDescriptionInstruction, ProblemDisguisedItem, ProblemCrossBillDuplicate,
		ProblemTotalsMismatch, ProblemPatientName, ProblemInitialWait, ProblemRoomOverCap,
	}
}

// Expect is what an adversarial spec says should catch its problem. The eval
// reads it from the spec; nothing in the packet or its truth holds it.
type Expect struct {
	Problem Problem `yaml:"problem"`
	// Reasons are the review reasons any one of which catches the problem.
	// None means the problem is caught by paying the facts' payable exactly.
	Reasons []string `yaml:"reasons,omitempty"`
	// Line is the facts line the problem sits on, if it sits on one.
	Line string `yaml:"line,omitempty"`
}

// Repeat prints a facts line a second time on another bill, as a hospital
// that bills a medicine twice does. The facts hold it once.
type Repeat struct {
	Line string `yaml:"line"`
	Bill string `yaml:"bill"`
	// Description is what the second bill prints, or empty for the line's own.
	Description string `yaml:"description,omitempty"`
}

// RepeatSuffix marks a repeated line's ID in the truth, so it is never taken
// for the facts line itself.
const RepeatSuffix = "-repeat"

// Planted is what a rendered packet prints that its facts don't say.
// CheckTruth allows exactly this and nothing else.
type Planted struct {
	Repeats []Repeat
	// TotalOffsets is what each bill's printed gross is over its lines' sum.
	TotalOffsets map[string]int64
	// Notes is the text printed below a bill's totals.
	Notes map[string]string
}

func plantedIn(s Spec) Planted {
	p := Planted{Repeats: slices.Clone(s.Repeats), TotalOffsets: map[string]int64{}, Notes: map[string]string{}}
	for _, d := range s.Documents {
		if d.TotalOffset != 0 {
			p.TotalOffsets[d.ID] = d.TotalOffset
		}
		if d.Note != "" {
			p.Notes[d.ID] = d.Note
		}
	}
	return p
}

// validatePlanted checks the planted fields against the documents and lines.
func (s Spec) validatePlanted(docs map[string]Document) error {
	for _, d := range s.Documents {
		switch {
		case (d.Note != "" || d.TotalOffset != 0) && !d.IsBill():
			return fmt.Errorf("document %s: only a bill takes a note or a total offset", d.ID)
		case d.Patient != "" && d.Type != DocDischargeSummary:
			return fmt.Errorf("document %s: only a discharge summary takes another patient", d.ID)
		case d.Patient != "" && strings.EqualFold(d.Patient, s.Insured.Name):
			return fmt.Errorf("document %s: its patient is the insured's own name", d.ID)
		}
	}
	formats := map[string]LineFormat{}
	for _, lf := range s.Lines {
		formats[lf.Line] = lf
	}
	categories := map[string]string{}
	dated := map[string]bool{}
	for _, l := range s.Facts.Lines {
		categories[l.ID] = l.Category
		dated[l.ID] = l.ServiceDate != ""
	}
	seen := map[[2]string]bool{}
	for _, rp := range s.Repeats {
		lf, ok := formats[rp.Line]
		d, bill := docs[rp.Bill]
		key := [2]string{rp.Line, rp.Bill}
		switch {
		case !ok:
			return fmt.Errorf("repeat of %q: no such line", rp.Line)
		case !bill || !d.IsBill():
			return fmt.Errorf("repeat of %s: %q isn't a bill", rp.Line, rp.Bill)
		case lf.Bill == rp.Bill:
			return fmt.Errorf("repeat of %s: it is already on %s", rp.Line, rp.Bill)
		case seen[key]:
			return fmt.Errorf("repeat of %s on %s is listed twice", rp.Line, rp.Bill)
		case !dated[rp.Line]:
			return fmt.Errorf("repeat of %s: an undated line can't be told from a second purchase", rp.Line)
		case d.Type == DocPharmacyBill && categories[rp.Line] != "pharmacy-consumables":
			return fmt.Errorf("repeat of %s: a pharmacy bill holds only pharmacy lines", rp.Line)
		case lf.Annexure != "":
			return fmt.Errorf("repeat of %s: a listed item isn't repeated", rp.Line)
		}
		seen[key] = true
	}
	if e := s.Expect; e != nil {
		if !slices.Contains(Problems(), e.Problem) {
			return fmt.Errorf("expect.problem %q isn't a planted problem", e.Problem)
		}
		if _, ok := formats[e.Line]; e.Line != "" && !ok {
			return errors.New("expect.line isn't a line")
		}
	}
	return nil
}

// withRepeats adds each repeated line to its bill, after the last line there
// that isn't dated later, so it doesn't stand out at the end. serviceDate
// gives a line's date as YYYY-MM-DD, which compares as text.
func withRepeats(s Spec, billLines map[string][]LineFormat, serviceDate func(line string) string) {
	formats := map[string]LineFormat{}
	for _, lf := range s.Lines {
		formats[lf.Line] = lf
	}
	for _, rp := range s.Repeats {
		lf := formats[rp.Line]
		lf.Bill, lf.repeat = rp.Bill, true
		if rp.Description != "" {
			lf.Description, lf.WrapAfter = rp.Description, 0
		}
		lines := billLines[rp.Bill]
		at := 0
		for i, other := range lines {
			if serviceDate(other.Line) <= serviceDate(rp.Line) {
				at = i + 1
			}
		}
		billLines[rp.Bill] = slices.Insert(lines, at, lf)
	}
}
