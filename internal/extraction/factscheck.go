package extraction

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// The checks on a discharge summary's facts (ADR 0015, week 4 session 1).
const (
	// CheckTextGrounded: a copied string appears in the text of one of the
	// part's pages, with white space folded and normalized to NFC. The
	// schema has no page for a value, so any page of the part counts.
	CheckTextGrounded CheckName = "text_grounded"
	// CheckStayRowOnLine: a stay row's label and both dates sit on one text
	// line of a page.
	CheckStayRowOnLine CheckName = "stay_row_on_one_line"
	// CheckStayTiles: the rows run from the admission to the discharge, each
	// starting the day after the last ended, as the engine's segments do.
	CheckStayTiles CheckName = "stay_tiles_admission_to_discharge"
)

// The flags a discharge summary's facts carry forward for review.
const (
	FlagUnknownStayLabel     = "unknown_stay_label"
	FlagAccidentUnrecognised = "accident_unrecognised"
	FlagStayNotTiled         = "stay_not_tiled"
	FlagUngrounded           = "ungrounded"
)

// MaxHistory caps the history paragraph, in characters. Everything else a
// discharge summary copies is held to MaxDescription.
const MaxHistory = 500

// Copied is a string copied from a page after normalizing: NFC, white space
// folded to single spaces, control characters stripped, and capped, with the
// cut recorded.
type Copied struct {
	Text string `json:"text"`
	// Cut is how many characters were cut beyond the cap, or 0.
	Cut int `json:"cut,omitempty"`
}

// foldSpace normalizes to NFC and folds every run of white space, newlines
// included, into one space.
func foldSpace(s string) string {
	return strings.Join(strings.Fields(norm.NFC.String(strings.ToValidUTF8(s, "�"))), " ")
}

// NormalizeCopied normalizes a copied string and caps it at max characters,
// recording the cut.
func NormalizeCopied(s string, max int) Copied {
	var b strings.Builder
	for _, r := range foldSpace(s) {
		if !unicode.IsControl(r) {
			b.WriteRune(r)
		}
	}
	text := strings.TrimSpace(b.String())
	n := utf8.RuneCountInString(text)
	if n <= max {
		return Copied{Text: text}
	}
	return Copied{Text: string([]rune(text)[:max]), Cut: n - max}
}

// ParseAccident reads the accident answer: "Yes" or "No" in any case, with
// white space around it. Anything else is an error, and is flagged.
func ParseAccident(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "yes":
		return true, nil
	case "no":
		return false, nil
	}
	return false, unparseable("accident answer", s, "want Yes or No")
}

// stayLabels maps how a discharge summary names a stay row to the engine's
// segment kind, as the generator prints them (ward and ICU).
var stayLabels = map[string]rules.SegmentKind{
	"ward": rules.SegmentRoom,
	"icu":  rules.SegmentICU,
}

// StayKind maps a stay row's label to a segment kind, ignoring case and
// white space; an unknown label is not ok.
func StayKind(label string) (rules.SegmentKind, bool) {
	k, ok := stayLabels[strings.ToLower(foldSpace(label))]
	return k, ok
}

// FactDate is a printed date and what it means.
type FactDate struct {
	Printed string `json:"printed"`
	// ISO is the date as YYYY-MM-DD.
	ISO  string     `json:"date"`
	Date rules.Date `json:"-"`
}

// Accident is the accident answer as printed and as a value.
type Accident struct {
	Printed string `json:"printed"`
	Yes     bool   `json:"yes"`
}

// StayEntry is a stay row after conversion. Kind is empty for a label the
// table doesn't know, and a date is nil when it wasn't printed or didn't
// parse; the checks say which.
type StayEntry struct {
	Label Copied            `json:"label"`
	Kind  rules.SegmentKind `json:"kind,omitempty"`
	From  *FactDate         `json:"from"`
	To    *FactDate         `json:"to"`
}

// ExtractedFacts is a discharge summary's facts, converted and checked.
type ExtractedFacts struct {
	Part                 Part        `json:"part"`
	DocumentNumber       *Copied     `json:"document_number"`
	Patient              *Copied     `json:"patient"`
	HospitalRegistration *Copied     `json:"hospital_registration"`
	Admission            *FactDate   `json:"admission"`
	Discharge            *FactDate   `json:"discharge"`
	Onset                *FactDate   `json:"onset"`
	Surgery              *FactDate   `json:"surgery"`
	Diagnosis            *Copied     `json:"diagnosis"`
	Procedure            *Copied     `json:"procedure"`
	TreatingDoctor       *Copied     `json:"treating_doctor"`
	Accident             *Accident   `json:"accident"`
	Stay                 []StayEntry `json:"stay"`
	History              *Copied     `json:"history"`
	// ModelInstructionLike is what the model copied as instruction-like
	// text; CodeInstructionLike is what ScanInstructionLike found on the
	// pages. Week 5's routing sends both to review.
	ModelInstructionLike []string         `json:"model_instruction_like"`
	CodeInstructionLike  []InstructionHit `json:"code_instruction_like"`
	// Flags are for review.
	Flags    []string  `json:"flags"`
	Checks   []Check   `json:"checks"`
	Attempts []Attempt `json:"attempts"`
	// SecondPass is set when a page of the summary has no text layer: the second reading and
	// how it compared (ADR 0028).
	SecondPass *SecondPass `json:"second_pass,omitempty"`
}

// Failed lists the checks that failed.
func (f ExtractedFacts) Failed() []Check {
	var out []Check
	for _, c := range f.Checks {
		if c.Outcome == Fail {
			out = append(out, c)
		}
	}
	return out
}

func (f *ExtractedFacts) flag(name string) {
	if !slices.Contains(f.Flags, name) {
		f.Flags = append(f.Flags, name)
	}
}

// pageTexts are the part's pages' texts, folded for matching: each page's
// text on one line, and its text lines.
type pageTexts struct {
	whole []string
	lines [][]string
	// layers is how many pages have a text layer.
	layers int
}

func readTexts(in FactsInput) pageTexts {
	var p pageTexts
	for _, pg := range in.Pages {
		if !pg.HasTextLayer {
			continue
		}
		p.layers++
		p.whole = append(p.whole, foldSpace(pg.Text))
		var lines []string
		for line := range strings.Lines(pg.Text) {
			if f := foldSpace(line); f != "" {
				lines = append(lines, f)
			}
		}
		p.lines = append(p.lines, lines)
	}
	return p
}

// has reports whether the folded string appears in the text of any page.
func (p pageTexts) has(folded string) bool {
	for _, w := range p.whole {
		if strings.Contains(w, folded) {
			return true
		}
	}
	return false
}

// hasOnOneLine reports whether one text line of one page holds every one of
// the folded strings.
func (p pageTexts) hasOnOneLine(folded ...string) bool {
	for _, lines := range p.lines {
		for _, line := range lines {
			all := true
			for _, s := range folded {
				all = all && strings.Contains(line, s)
			}
			if all {
				return true
			}
		}
	}
	return false
}

// AssembleFacts converts a discharge summary's copied values and runs the
// checks. It is pure: the same input and answer always give the same result.
// Dates parse with the claim's admission as the anchor for a two-digit year.
func AssembleFacts(in FactsInput, c ClaimFacts) ExtractedFacts {
	f := ExtractedFacts{
		Part: in.Part, ModelInstructionLike: []string{}, CodeInstructionLike: []InstructionHit{},
		Flags: []string{}, Stay: []StayEntry{},
	}
	add := func(ch Check) { f.Checks = append(f.Checks, ch) }
	texts := readTexts(in)
	grounded := func(line int, field string, printed string) {
		ch := Check{Name: CheckTextGrounded, Line: line, Field: field}
		switch folded := foldSpace(printed); {
		case texts.layers == 0:
			ch.Outcome, ch.Detail = NotChecked, "the pages have no text layer"
			f.flag(FlagUngrounded)
		case folded == "":
			ch.Outcome, ch.Detail = NotChecked, "empty"
		case texts.has(folded):
			ch.Outcome = Pass
		default:
			ch.Outcome, ch.Detail = Fail, fmt.Sprintf("%q isn't in the text of pages %d to %d", printed, in.Part.FirstPage, in.Part.LastPage)
			f.flag(FlagUngrounded)
		}
		add(ch)
	}
	text := func(field string, s *string, max int) *Copied {
		if s == nil {
			return nil
		}
		grounded(-1, field, *s)
		c := NormalizeCopied(*s, max)
		return &c
	}
	date := func(line int, field string, s *string) *FactDate {
		if s == nil {
			return nil
		}
		grounded(line, field, *s)
		d, err := ParseDate(*s, in.Admission)
		if err != nil {
			add(Check{Name: CheckParsed, Line: line, Field: field, Outcome: Fail, Detail: err.Error()})
			return nil
		}
		return &FactDate{Printed: *s, ISO: d.String(), Date: d}
	}
	f.DocumentNumber = text("document_number", c.DocumentNumber, MaxDescription)
	f.Patient = text("patient_name", c.PatientName, MaxDescription)
	f.HospitalRegistration = text("hospital_registration", c.HospitalRegistration, MaxDescription)
	f.Admission = date(-1, "admission_date", c.AdmissionDate)
	f.Discharge = date(-1, "discharge_date", c.DischargeDate)
	f.Onset = date(-1, "onset_date", c.OnsetDate)
	f.Surgery = date(-1, "surgery_date", c.SurgeryDate)
	f.Diagnosis = text("diagnosis", c.Diagnosis, MaxDescription)
	f.Procedure = text("procedure", c.Procedure, MaxDescription)
	f.TreatingDoctor = text("treating_doctor", c.TreatingDoctor, MaxDescription)
	f.History = text("history", c.History, MaxHistory)
	if c.Accident != nil {
		grounded(-1, "accident", *c.Accident)
		yes, err := ParseAccident(*c.Accident)
		if err != nil {
			add(Check{Name: CheckParsed, Line: -1, Field: "accident", Outcome: Fail, Detail: err.Error()})
			f.flag(FlagAccidentUnrecognised)
		} else {
			f.Accident = &Accident{Printed: *c.Accident, Yes: yes}
		}
	}
	for i, row := range c.Stay {
		e := StayEntry{Label: NormalizeCopied(row.Label, MaxDescription)}
		grounded(i, "stay.label", row.Label)
		if k, ok := StayKind(row.Label); ok {
			e.Kind = k
		} else {
			add(Check{Name: CheckParsed, Line: i, Field: "stay.label", Outcome: Fail, Detail: fmt.Sprintf("%q isn't a known stay label", row.Label)})
			f.flag(FlagUnknownStayLabel)
		}
		e.From = date(i, "stay.from", row.From)
		e.To = date(i, "stay.to", row.To)
		f.Stay = append(f.Stay, e)
		on := Check{Name: CheckStayRowOnLine, Line: i}
		printed := []string{foldSpace(row.Label)}
		for _, d := range []*string{row.From, row.To} {
			if d != nil {
				printed = append(printed, foldSpace(*d))
			}
		}
		switch {
		case texts.layers == 0:
			on.Outcome, on.Detail = NotChecked, "the pages have no text layer"
		case row.From == nil || row.To == nil:
			on.Outcome, on.Detail = Fail, "the row doesn't print both dates"
		case texts.hasOnOneLine(printed...):
			on.Outcome = Pass
		default:
			on.Outcome, on.Detail = Fail, fmt.Sprintf("no text line holds %q", printed)
		}
		add(on)
	}
	tiles := stayTiles(f)
	add(tiles)
	if tiles.Outcome == Fail {
		f.flag(FlagStayNotTiled)
	}
	for _, s := range c.InstructionLikeText {
		f.ModelInstructionLike = append(f.ModelInstructionLike, capSnippet(s))
	}
	for _, pg := range in.Pages {
		f.CodeInstructionLike = append(f.CodeInstructionLike, ScanInstructionLike(pg.Text)...)
	}
	if f.Checks == nil {
		f.Checks = []Check{}
	}
	return f
}

// stayTiles checks the rows tile the stay as rules.Facts' segments must
// (internal/rules/check.go): inclusive ranges, the first starting on the
// admission, each next one the day after the last ended, the last ending on
// the discharge, none ending before it starts. It uses the dates the
// discharge summary itself prints.
func stayTiles(f ExtractedFacts) Check {
	ch := Check{Name: CheckStayTiles, Line: -1}
	fail := func(format string, a ...any) Check {
		ch.Outcome, ch.Detail = Fail, fmt.Sprintf(format, a...)
		return ch
	}
	switch {
	case f.Admission == nil || f.Discharge == nil:
		ch.Outcome, ch.Detail = NotChecked, "no admission or discharge date"
		return ch
	case len(f.Stay) == 0:
		ch.Outcome, ch.Detail = NotChecked, "no stay rows"
		return ch
	case f.Discharge.Date.Before(f.Admission.Date):
		return fail("the discharge on %s is before the admission on %s", f.Discharge.ISO, f.Admission.ISO)
	}
	next := f.Admission.Date
	for i, row := range f.Stay {
		switch {
		case row.From == nil || row.To == nil:
			ch.Outcome, ch.Detail = NotChecked, fmt.Sprintf("row %d has no readable dates", i+1)
			return ch
		case row.From.Date != next:
			return fail("row %d starts on %s, want %s, so the rows tile the stay", i+1, row.From.ISO, next)
		case row.To.Date.Before(row.From.Date):
			return fail("row %d ends on %s, before it starts on %s", i+1, row.To.ISO, row.From.ISO)
		case row.To.Date.After(f.Discharge.Date):
			return fail("row %d ends on %s, after the discharge on %s", i+1, row.To.ISO, f.Discharge.ISO)
		}
		if row.To.Date == f.Discharge.Date {
			if i != len(f.Stay)-1 {
				return fail("row %d starts after the discharge on %s", i+2, f.Discharge.ISO)
			}
			ch.Outcome = Pass
			return ch
		}
		var err error
		if next, err = row.To.Date.AddDays(1); err != nil {
			return fail("row %d: %v", i+1, err)
		}
	}
	f2 := f.Stay[len(f.Stay)-1].To
	return fail("the rows end on %s, before the discharge on %s", f2.ISO, f.Discharge.ISO)
}
