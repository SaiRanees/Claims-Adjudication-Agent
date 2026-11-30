package extraction

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// The claim-facts job on the dev half (week 4, session 1): every
// discharge-summary part grouping made is read once, and each field is scored
// against what that packet's discharge summary prints, as n of N over the
// packets that print it. A fact no page prints is never scored (printed.go);
// a field the summary doesn't print is checked the other way, as invented if
// the model returned a value for it.

// FactsItem is one discharge summary to read, as the pipeline found it.
type FactsItem struct {
	Packet string
	Group  string
	In     jobs.FactsInput
	// Truth is the discharge summary as printed, and Spec the scenario's:
	// the registration number and the history paragraph are in the spec
	// only. Found is false when grouping made a discharge-summary part the
	// truth has no document for.
	Truth datagen.TruthDocument
	Spec  datagen.Spec
	Found bool
}

func (f FactsItem) String() string {
	return fmt.Sprintf("%s %s pages %d to %d", f.Packet, f.In.Part.File, f.In.Part.FirstPage, f.In.Part.LastPage)
}

// TruthSummary finds the truth's discharge summary for a part.
func TruthSummary(tr datagen.Truth, p jobs.Part) (datagen.TruthDocument, bool) {
	for _, d := range tr.Other {
		if d.Type == datagen.DocDischargeSummary && d.File == p.File && d.FirstPage == p.FirstPage && d.LastPage == p.LastPage {
			return d, true
		}
	}
	return datagen.TruthDocument{}, false
}

// FactsInputs builds the discharge summaries to read from a packet's parts:
// every part typed as a discharge summary, with its prepared pages, in claim
// order.
func FactsInputs(pk Packet, parts []jobs.Part) ([]jobs.FactsInput, error) {
	adm, err := rules.ParseDate(pk.Truth.Claim.Admission)
	if err != nil {
		return nil, fmt.Errorf("%s: admission: %w", pk.ID, err)
	}
	var out []jobs.FactsInput
	for _, p := range parts {
		if p.Type != jobs.PageDischargeSummary {
			continue
		}
		in := jobs.FactsInput{Part: p, Admission: adm}
		for _, pg := range pk.Pages {
			if pg.ID.File == p.File && pg.ID.Page >= p.FirstPage && pg.ID.Page <= p.LastPage {
				in.FileSHA256 = pg.FileSHA256
				in.Pages = append(in.Pages, pg.Page)
			}
		}
		out = append(out, in)
	}
	return out, nil
}

// FactsItems are a classified packet's discharge summaries, in claim order,
// each with the truth's document for its part.
func FactsItems(c ClassifiedPacket) ([]FactsItem, error) {
	ins, err := FactsInputs(c.Packet, c.Parts)
	if err != nil {
		return nil, err
	}
	var out []FactsItem
	for _, in := range ins {
		d, found := TruthSummary(c.Packet.Truth, in.Part)
		out = append(out, FactsItem{Packet: c.Packet.ID, Group: c.Packet.Group, In: in, Truth: d, Spec: c.Packet.Spec, Found: found})
	}
	return out, nil
}

// FactsRun is what reading a set of discharge summaries gave.
type FactsRun struct {
	Model     string
	Summaries int // tried, misses included
	Failed    int // whose step failed (ErrExtractionFailed)
	Misses    []Miss
	// Results are the summaries answered, failed ones included.
	Results []FactsResult
	// Hashes are every request's hash; Answered those with an answer.
	Hashes, Answered map[string]bool
}

// FactsResult is one discharge summary's extraction. A failed one has its
// attempts and no values.
type FactsResult struct {
	Item   FactsItem
	Got    jobs.ExtractedFacts
	Failed bool
}

// ExtractAllFacts reads each discharge summary through client with cfg. A
// miss moves on to the next; a stop error ends the run and is returned with
// what was done.
func ExtractAllFacts(ctx context.Context, client *llm.Client, cfg llm.Config, items []FactsItem) (FactsRun, error) {
	run := FactsRun{Model: cfg.Jobs[jobs.JobClaimFacts].Model, Hashes: map[string]bool{}, Answered: map[string]bool{}}
	for _, it := range items {
		got, err := jobs.ExtractFacts(ctx, client, cfg, it.In)
		for _, a := range got.Attempts {
			run.Hashes[a.Hash] = true
			if a.Outcome != "error" {
				run.Answered[a.Hash] = true
			}
		}
		res := FactsResult{Item: it, Got: got}
		switch {
		case err == nil:
		case StopErr(err):
			return run, err
		case missErr(err):
			var h string
			if n := len(got.Attempts); n > 0 {
				h = got.Attempts[n-1].Hash
			}
			run.Summaries++
			run.Misses = append(run.Misses, Miss{Job: jobs.JobClaimFacts, Model: run.Model, Packet: it.Packet,
				What: fmt.Sprintf("%s pages %d to %d", it.In.Part.File, it.In.Part.FirstPage, it.In.Part.LastPage), Hash: h})
			continue
		case errors.Is(err, jobs.ErrExtractionFailed):
			run.Failed++
			res.Failed = true
		default:
			return run, fmt.Errorf("%s on %s: %w", it, run.Model, err)
		}
		run.Summaries++
		run.Results = append(run.Results, res)
	}
	return run, nil
}

// FactsPrinted counts, over a group of packets, what they print: how many
// have a discharge summary, how many discharge summaries print each field,
// and where each truth fact is printed.
type FactsPrinted struct {
	Packets    int                       `json:"packets"`
	Summaries  int                       `json:"discharge_summaries"`
	NoSummary  int                       `json:"packets_without_a_discharge_summary"`
	Fields     map[string]int            `json:"fields_printed"`
	TruthFacts map[string]map[string]int `json:"truth_facts"`
}

func newFactsPrinted() FactsPrinted {
	return FactsPrinted{Fields: map[string]int{}, TruthFacts: map[string]map[string]int{}}
}

func (fp *FactsPrinted) add(p Printed) {
	fp.Packets++
	fp.Summaries += p.Summaries
	if p.Summaries == 0 {
		fp.NoSummary++
	}
	for _, f := range FactFields() {
		// Every field is listed, so a field no packet prints reads 0.
		fp.Fields[string(f)] += boolInt(p.Fields[f])
	}
	for _, t := range TruthFacts() {
		if fp.TruthFacts[string(t)] == nil {
			fp.TruthFacts[string(t)] = map[string]int{}
		}
		fp.TruthFacts[string(t)][string(p.Truth[t])]++
	}
}

// Facts scores the claim-facts job on a set of discharge summaries.
type Facts struct {
	// Summaries are those answered, failed ones included.
	Summaries int `json:"summaries"`
	Failed    int `json:"summaries_failed"`
	// WithoutTruth are discharge-summary parts grouping made that the truth
	// hasn't, whose every value is invented; NotFound are the truth's
	// discharge summaries grouping didn't make, whose every printed field is
	// missed.
	WithoutTruth int `json:"summaries_without_truth"`
	NotFound     int `json:"summaries_not_found"`
	// Fields scores each field a discharge summary prints: N copied exactly
	// of Of printed. Registration and history come from the spec, not the
	// truth (FactField.InTruth).
	Fields map[string]Ratio `json:"fields"`
	// Invented counts, per field, summaries that don't print it where the
	// model returned a value.
	Invented map[string]int `json:"invented"`
	// Grounded are copied strings found in their part's text: passes of
	// passes and fails.
	Grounded Ratio `json:"strings_grounded"`
	// Flagged are summaries carrying a flag; ChecksFailed those with a
	// failed check.
	Flagged      int `json:"summaries_flagged"`
	ChecksFailed int `json:"summaries_with_a_failed_check"`
	// SilentErrors are summaries with a wrong printed field and no failed
	// check or flag to say so.
	SilentErrors   int `json:"silent_errors"`
	SchemaFailures int `json:"schema_failures"`
	SchemaReasks   int `json:"schema_reasks"`
}

// newFacts is an empty score with every field listed, so a field no summary
// prints reads 0 of 0 rather than being absent.
func newFacts() Facts {
	f := Facts{Fields: map[string]Ratio{}, Invented: map[string]int{}}
	for _, name := range FactFields() {
		f.Fields[string(name)] = Ratio{}
		f.Invented[string(name)] = 0
	}
	return f
}

func (f *Facts) plus(o Facts) {
	f.Summaries += o.Summaries
	f.Failed += o.Failed
	f.WithoutTruth += o.WithoutTruth
	f.NotFound += o.NotFound
	if f.Fields == nil {
		f.Fields = map[string]Ratio{}
	}
	if f.Invented == nil {
		f.Invented = map[string]int{}
	}
	for k, r := range o.Fields {
		cur := f.Fields[k]
		cur.plus(r)
		f.Fields[k] = cur
	}
	for k, n := range o.Invented {
		f.Invented[k] += n
	}
	f.Grounded.plus(o.Grounded)
	f.Flagged += o.Flagged
	f.ChecksFailed += o.ChecksFailed
	f.SilentErrors += o.SilentErrors
	f.SchemaFailures += o.SchemaFailures
	f.SchemaReasks += o.SchemaReasks
}

// factsExpected are the values a discharge summary prints, as scored: the
// fields it prints, and their values as the code should read them.
type factsExpected struct {
	printed map[FactField]bool
	text    map[FactField]jobs.Copied
	date    map[FactField]string // ISO
	accide  string               // "true" or "false"
	stay    []expectedRow
}

type expectedRow struct{ kind, from, to string }

func fieldValue(d datagen.TruthDocument, name string) (datagen.TruthField, bool) {
	for _, f := range d.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return datagen.TruthField{}, false
}

// expectedFacts reads what a discharge summary prints from its truth, and
// from the spec for the registration number and the history paragraph. The
// text it expects is what the code's own normalization makes of the printed
// string.
func expectedFacts(d datagen.TruthDocument, sp datagen.Spec) factsExpected {
	e := factsExpected{printed: map[FactField]bool{}, text: map[FactField]jobs.Copied{}, date: map[FactField]string{}}
	text := func(f FactField, s string, max int) {
		e.printed[f] = true
		e.text[f] = jobs.NormalizeCopied(s, max)
	}
	if d.Number != "" {
		text(FactDocumentNumber, d.Number, jobs.MaxDescription)
	}
	if d.Patient != "" {
		text(FactPatient, d.Patient, jobs.MaxDescription)
	}
	if sp.Hospital.Registration != "" {
		text(FactRegistration, sp.Hospital.Registration, jobs.MaxDescription)
	}
	if sp.Clinical.History != "" {
		text(FactHistory, sp.Clinical.History, jobs.MaxHistory)
	}
	for f, name := range map[FactField]string{FactDiagnosis: "diagnosis", FactProcedure: "procedure", FactDoctor: "treating_doctor"} {
		if tf, ok := fieldValue(d, name); ok {
			text(f, tf.Printed, jobs.MaxDescription)
		}
	}
	for f, name := range map[FactField]string{FactAdmission: "admission", FactDischarge: "discharge", FactOnset: "onset", FactSurgeryDate: "surgery_date"} {
		if tf, ok := fieldValue(d, name); ok {
			e.printed[f] = true
			e.date[f] = tf.Value
		}
	}
	if tf, ok := fieldValue(d, "accident"); ok {
		e.printed[FactAccident] = true
		e.accide = tf.Value
	}
	rows := map[string]*expectedRow{}
	var order []string
	for _, tf := range d.Fields {
		if tf.Row == "" || !strings.HasPrefix(tf.Row, "segment-") {
			continue
		}
		if rows[tf.Row] == nil {
			rows[tf.Row] = &expectedRow{}
			order = append(order, tf.Row)
		}
		switch tf.Name {
		case "segment_kind":
			rows[tf.Row].kind = tf.Value
		case "segment_from":
			rows[tf.Row].from = tf.Value
		case "segment_to":
			rows[tf.Row].to = tf.Value
		}
	}
	for _, r := range order {
		e.stay = append(e.stay, *rows[r])
	}
	if len(e.stay) > 0 {
		e.printed[FactStay] = true
	}
	return e
}

// scoreFacts scores one answered discharge summary against what it prints.
func scoreFacts(r FactsResult) Facts {
	s := newFacts()
	s.Summaries = 1
	for _, a := range r.Got.Attempts {
		if a.Outcome == "schema_failure" {
			s.SchemaFailures++
		}
		if a.Kind == jobs.AttemptSchemaReask {
			s.SchemaReasks++
		}
	}
	if r.Failed {
		s.Failed = 1
	}
	var e factsExpected
	if r.Item.Found {
		e = expectedFacts(r.Item.Truth, r.Item.Spec)
	} else {
		s.WithoutTruth = 1
	}
	got := r.Got
	if !r.Failed {
		for _, c := range got.Checks {
			if c.Name == jobs.CheckTextGrounded && c.Outcome != jobs.NotChecked {
				s.Grounded.add(c.Outcome == jobs.Pass)
			}
		}
		if len(got.Flags) > 0 {
			s.Flagged = 1
		}
		if len(got.Failed()) > 0 {
			s.ChecksFailed = 1
		}
	}
	wrong := false
	score := func(f FactField, set, ok bool) {
		switch {
		case e.printed[f]:
			rt := s.Fields[string(f)]
			rt.add(!r.Failed && set && ok)
			s.Fields[string(f)] = rt
			wrong = wrong || !(set && ok)
		case set && !r.Failed:
			s.Invented[string(f)]++
		}
	}
	text := func(f FactField, c *jobs.Copied) { score(f, c != nil, c != nil && *c == e.text[f]) }
	date := func(f FactField, d *jobs.FactDate) { score(f, d != nil, d != nil && d.ISO == e.date[f]) }
	text(FactDocumentNumber, got.DocumentNumber)
	text(FactPatient, got.Patient)
	text(FactRegistration, got.HospitalRegistration)
	text(FactDiagnosis, got.Diagnosis)
	text(FactProcedure, got.Procedure)
	text(FactDoctor, got.TreatingDoctor)
	text(FactHistory, got.History)
	date(FactAdmission, got.Admission)
	date(FactDischarge, got.Discharge)
	date(FactOnset, got.Onset)
	date(FactSurgeryDate, got.Surgery)
	score(FactAccident, got.Accident != nil, got.Accident != nil && strings.EqualFold(fmt.Sprint(got.Accident.Yes), e.accide))
	stayOK := len(got.Stay) == len(e.stay)
	for i := 0; stayOK && i < len(e.stay); i++ {
		g := got.Stay[i]
		stayOK = string(g.Kind) == e.stay[i].kind && g.From != nil && g.From.ISO == e.stay[i].from && g.To != nil && g.To.ISO == e.stay[i].to
	}
	score(FactStay, len(got.Stay) > 0, stayOK)
	if wrong && !r.Failed && s.ChecksFailed == 0 && s.Flagged == 0 {
		s.SilentErrors = 1
	}
	// Every field is listed, so a field no summary prints reads 0 of 0.
	for _, f := range FactFields() {
		if _, ok := s.Fields[string(f)]; !ok {
			s.Fields[string(f)] = Ratio{}
		}
	}
	return s
}

// notFoundFacts scores a truth discharge summary grouping didn't make:
// every printed field missed.
func notFoundFacts(d datagen.TruthDocument, sp datagen.Spec) Facts {
	s := newFacts()
	s.NotFound = 1
	e := expectedFacts(d, sp)
	for _, f := range FactFields() {
		s.Fields[string(f)] = Ratio{Of: boolInt(e.printed[f])}
	}
	return s
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
