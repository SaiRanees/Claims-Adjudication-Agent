package extraction

import (
	"sync"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// truthFacts are the answer a perfect model would give for a discharge
// summary: every printed value copied as printed, nothing for what isn't
// printed. The registration number and the history paragraph are the spec's.
func truthFacts(d datagen.TruthDocument, sp datagen.Spec) jobs.ClaimFacts {
	c := jobs.ClaimFacts{DocumentNumber: ptr(d.Number), PatientName: ptr(d.Patient), InstructionLikeText: []string{}, Stay: []jobs.StayRow{}}
	if sp.Hospital.Registration != "" {
		c.HospitalRegistration = ptr(sp.Hospital.Registration)
	}
	if sp.Clinical.History != "" {
		c.History = ptr(sp.Clinical.History)
	}
	for _, f := range d.Fields {
		switch f.Name {
		case "admission":
			c.AdmissionDate = ptr(f.Printed)
		case "discharge":
			c.DischargeDate = ptr(f.Printed)
		case "onset":
			c.OnsetDate = ptr(f.Printed)
		case "surgery_date":
			c.SurgeryDate = ptr(f.Printed)
		case "diagnosis":
			c.Diagnosis = ptr(f.Printed)
		case "procedure":
			c.Procedure = ptr(f.Printed)
		case "treating_doctor":
			c.TreatingDoctor = ptr(f.Printed)
		case "accident":
			c.Accident = ptr(f.Printed)
		}
	}
	rows := map[string]*jobs.StayRow{}
	var order []string
	for _, f := range d.Fields {
		if f.Row == "" {
			continue
		}
		if rows[f.Row] == nil {
			rows[f.Row] = &jobs.StayRow{}
			order = append(order, f.Row)
		}
		switch f.Name {
		case "segment_kind":
			rows[f.Row].Label = f.Printed
		case "segment_from":
			rows[f.Row].From = ptr(f.Printed)
		case "segment_to":
			rows[f.Row].To = ptr(f.Printed)
		}
	}
	for _, r := range order {
		c.Stay = append(c.Stay, *rows[r])
	}
	return c
}

// devSummaries are the dev half's discharge summaries as a perfect pipeline
// finds them: the truth's own parts.
func devSummaries(t *testing.T) []FactsItem {
	t.Helper()
	var out []FactsItem
	for _, pk := range preparedDevHalf(t) {
		ins, err := FactsInputs(pk, TruthParts(pk.Truth))
		if err != nil {
			t.Fatal(err)
		}
		for _, in := range ins {
			d, ok := TruthSummary(pk.Truth, in.Part)
			if !ok {
				t.Fatalf("%s: no truth summary for %+v", pk.ID, in.Part)
			}
			out = append(out, FactsItem{Packet: pk.ID, Group: pk.Group, In: in, Truth: d, Spec: pk.Spec, Found: true})
		}
	}
	return out
}

var (
	factsOnce  sync.Once
	factsItems []FactsItem
	factsErr   error
)

// devFactsItems finds every dev-half discharge summary the way the pipeline
// will: each page's classification replayed, the pages grouped into parts,
// and the parts typed as discharge summaries taken in claim order. It needs
// every dev-half page classified.
func devFactsItems(t *testing.T) []FactsItem {
	t.Helper()
	packets := preparedDevHalf(t)
	factsOnce.Do(func() {
		cfg, err := llm.DefaultConfig()
		if err != nil {
			factsErr = err
			return
		}
		client, err := llm.NewClient(llm.Options{Mode: llm.ModeReplay, Cassettes: llm.NewCassetteStore(cassetteDir), Config: cfg})
		if err != nil {
			factsErr = err
			return
		}
		for _, pk := range packets {
			c, err := ClassifyPacket(t.Context(), client, cfg, pk)
			if err != nil {
				factsErr = err
				return
			}
			if !c.Complete() {
				factsErr = &missError{c.Misses}
				return
			}
			fs, err := FactsItems(c)
			if err != nil {
				factsErr = err
				return
			}
			factsItems = append(factsItems, fs...)
		}
	})
	if factsErr != nil {
		t.Fatal(factsErr)
	}
	return factsItems
}

// TestDevFactsItemsMatchTruth: grouping finds every discharge summary the
// truth has, so the recording covers the same ones as the truth, in claim
// order.
func TestDevFactsItemsMatchTruth(t *testing.T) {
	items := devFactsItems(t)
	truth := devSummaries(t)
	if len(items) != 29 || len(truth) != 29 {
		t.Fatalf("%d found, %d in the truth, want 29", len(items), len(truth))
	}
	for i, it := range items {
		if !it.Found {
			t.Errorf("%s: grouping made a discharge summary the truth hasn't", it)
		}
		if it.String() != truth[i].String() {
			t.Errorf("summary %d is %s, the truth's is %s", i, it, truth[i])
		}
	}
}

// TestFactsReplay replays the claim-facts job on the dev half's 29
// discharge summaries with no key: every request has its cassette, no step
// fails, and every printed field is scored. The numbers themselves are the
// report's (TestEvalReplay), never this test's.
func TestFactsReplay(t *testing.T) {
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	client, err := llm.NewClient(llm.Options{Mode: llm.ModeReplay, Cassettes: llm.NewCassetteStore(cassetteDir), Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	items := devFactsItems(t)
	run, err := ExtractAllFacts(t.Context(), client, cfg, items)
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Misses) != 0 {
		t.Fatalf("%d cassette misses, first: %+v; record them with go run ./cmd/dev record-facts", len(run.Misses), run.Misses[0])
	}
	if run.Summaries != 29 || len(run.Results) != 29 || run.Failed != 0 {
		t.Errorf("%d summaries, %d results, %d failed; want 29, 29, 0", run.Summaries, len(run.Results), run.Failed)
	}
	total := newFacts()
	for _, r := range run.Results {
		total.plus(scoreFacts(r))
	}
	for _, f := range FactFields() {
		if total.Fields[string(f)].Of == 0 {
			t.Errorf("%s was scored on no summary", f)
		}
	}
}

// TestFactsOnTruth runs the converters and checks on every dev-half
// discharge summary as a perfect model would copy it: each printed value
// must convert to the truth's own, ground in the PDFium text of the part's
// pages (the history paragraph wraps across text lines there), sit on one
// text line for the stay's rows, and tile admission to discharge by the
// engine's rule. A failure here is the code's, so a failure in the eval is
// the model's. The scorer must then give every printed field a full mark.
func TestFactsOnTruth(t *testing.T) {
	items := devSummaries(t)
	if len(items) != 29 {
		t.Fatalf("%d dev-half discharge summaries, want 29", len(items))
	}
	var total Facts
	total = newFacts()
	for _, it := range items {
		got := jobs.AssembleFacts(it.In, truthFacts(it.Truth, it.Spec))
		for _, c := range got.Checks {
			if c.Outcome != jobs.Pass {
				t.Errorf("%s: %+v", it, c)
			}
		}
		if len(got.Flags) != 0 {
			t.Errorf("%s: flags %v", it, got.Flags)
		}
		s := scoreFacts(FactsResult{Item: it, Got: got})
		for f, r := range s.Fields {
			if r.N != r.Of {
				t.Errorf("%s: %s %d of %d", it, f, r.N, r.Of)
			}
		}
		for f, n := range s.Invented {
			if n != 0 {
				t.Errorf("%s: %s invented", it, f)
			}
		}
		if s.SilentErrors != 0 || s.ChecksFailed != 0 {
			t.Errorf("%s: %+v", it, s)
		}
		total.plus(s)
	}
	// Every printed field is scored on exactly the packets that print it.
	want := map[FactField]int{
		FactDocumentNumber: 29, FactPatient: 29, FactRegistration: 29, FactAdmission: 29, FactDischarge: 29, FactOnset: 29,
		FactSurgeryDate: 14, FactDiagnosis: 29, FactProcedure: 14, FactDoctor: 29, FactAccident: 29, FactStay: 29, FactHistory: 29,
	}
	for f, n := range want {
		if r := total.Fields[string(f)]; r.Of != n || r.N != n {
			t.Errorf("%s: %d of %d, want %d of %d", f, r.N, r.Of, n, n)
		}
	}
	t.Logf("%d dev-half discharge summaries assembled from their truth", len(items))
}

// TestScoreFacts: a wrong value is a miss, and it is silent only when no
// check or flag says so; a value for a field the summary doesn't print is
// invented; a failed step misses every printed field.
func TestScoreFacts(t *testing.T) {
	var it FactsItem
	for _, x := range devSummaries(t) {
		if x.Packet == "seeded-icu-step-down-03" {
			it = x
		}
	}
	if it.Packet == "" {
		t.Fatal("no seeded-icu-step-down-03")
	}
	base := truthFacts(it.Truth, it.Spec)
	score := func(c jobs.ClaimFacts) Facts {
		return scoreFacts(FactsResult{Item: it, Got: jobs.AssembleFacts(it.In, c)})
	}
	if s := score(base); s.SilentErrors != 0 || s.Fields["onset_date"].N != 1 {
		t.Fatalf("the perfect answer scored %+v", s)
	}

	// The discharge date copied into the onset field: on the page, parses,
	// and wrong. Nothing says so.
	swapped := base
	swapped.OnsetDate = base.DischargeDate
	s := score(swapped)
	if r := s.Fields["onset_date"]; r.N != 0 || r.Of != 1 || s.SilentErrors != 1 || s.ChecksFailed != 0 {
		t.Errorf("a date from the wrong field: %+v silent %d", r, s.SilentErrors)
	}

	// A diagnosis that isn't on the page: wrong, and grounding says so.
	made := base
	made.Diagnosis = ptr("Something else entirely")
	s = score(made)
	if r := s.Fields["diagnosis"]; r.N != 0 || s.SilentErrors != 0 || s.ChecksFailed != 1 || s.Flagged != 1 {
		t.Errorf("an ungrounded diagnosis: %+v silent %d failed %d flagged %d", r, s.SilentErrors, s.ChecksFailed, s.Flagged)
	}

	// A procedure for a summary that prints none is invented.
	if it.Truth.Fields != nil {
		if _, printed := fieldValue(it.Truth, "procedure"); printed {
			t.Fatal("seeded-icu-step-down-03 was expected to print no procedure")
		}
	}
	inv := base
	inv.Procedure = ptr("Appendicectomy")
	if s := score(inv); s.Invented["procedure"] != 1 || s.Fields["procedure"].Of != 0 {
		t.Errorf("an invented procedure: %+v", s)
	}

	// A failed step misses everything the summary prints.
	f := scoreFacts(FactsResult{Item: it, Failed: true})
	if f.Failed != 1 || f.Fields["diagnosis"] != (Ratio{0, 1}) || f.Fields["procedure"] != (Ratio{}) || f.SilentErrors != 0 {
		t.Errorf("a failed step: %+v", f)
	}
}
