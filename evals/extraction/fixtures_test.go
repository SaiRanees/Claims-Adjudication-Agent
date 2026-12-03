package extraction

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/agent"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

func fixtureSpec(t *testing.T, id string) datagen.Spec {
	t.Helper()
	specs, err := Fixtures()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range specs {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("no fixture %s", id)
	return datagen.Spec{}
}

var (
	fixtureMu      sync.Mutex
	fixturePackets = map[string]Packet{}
)

// preparedFixture is a fixture's packet as PrepareSpec makes it, prepared once per test binary
// and shared. Rendering it and reading every page with PDFium is most of a fixture test's time,
// and the fixture tests ask for the same two packets nine times between them. Every caller
// only reads the packet; a test that checks rendering itself (TestWrappedFixture,
// TestInstructionFixture) still renders and self-checks its own copy.
func preparedFixture(t *testing.T, id string) Packet {
	t.Helper()
	fixtureMu.Lock()
	defer fixtureMu.Unlock()
	if pk, ok := fixturePackets[id]; ok {
		return pk
	}
	pdfium, err := documents.NewPDFium(documents.DefaultPDFiumConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pdfium.Close() }()
	pk, err := PrepareSpec(t.Context(), pdfium, fixtureSpec(t, id), GroupFixture)
	if err != nil {
		t.Fatal(err)
	}
	fixturePackets[id] = pk
	return pk
}

// TestFixturesAreOutsideTheSplit: a fixture is not a scenario. The scenarios
// are the 112 the thresholds pin, the split lists none of the fixtures, and
// Specs doesn't return them.
func TestFixturesAreOutsideTheSplit(t *testing.T) {
	scenarios, err := Specs()
	if err != nil {
		t.Fatal(err)
	}
	if len(scenarios) != 112 {
		t.Errorf("%d scenarios, want 112", len(scenarios))
	}
	fixtures, err := Fixtures()
	if err != nil {
		t.Fatal(err)
	}
	if len(fixtures) == 0 {
		t.Fatal("no fixtures")
	}
	listed := map[string]bool{}
	for _, s := range scenarios {
		listed[s.ID] = true
	}
	for _, f := range fixtures {
		if !strings.HasPrefix(f.ID, "fixture-") {
			t.Errorf("fixture %s isn't named fixture-…", f.ID)
		}
		if listed[f.ID] {
			t.Errorf("%s is a scenario too", f.ID)
		}
		for _, half := range []string{HalfDev, HalfTest} {
			in, err := HalfScenarios(half, true)
			if err != nil {
				t.Fatal(err)
			}
			if in[f.ID] {
				t.Errorf("%s is in the %s half of the split", f.ID, half)
			}
		}
	}
}

// TestWrappedFixture: the fixture prints two of its eight lines over two rows,
// renders and self-checks, adjudicates, and a perfect model's copy of it passes
// every check, row grounding included, with every amount exact. Swapping two
// of its wrapped lines' amounts fails row grounding on both.
func TestWrappedFixture(t *testing.T) {
	s := fixtureSpec(t, wrappedFixture)
	pdfium, err := documents.NewPDFium(documents.DefaultPDFiumConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pdfium.Close() }()

	p, err := datagen.Render(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := datagen.SelfCheck(t.Context(), pdfium, p); err != nil {
		t.Fatal(err)
	}
	if len(p.Truth.Bills) != 1 || len(p.Truth.Bills[0].Lines) != 8 {
		t.Fatalf("want one bill of 8 lines, got %+v", p.Truth.Bills)
	}
	wrapped := map[string][]string{}
	for _, l := range p.Truth.Bills[0].Lines {
		if l.DescriptionRows != nil {
			wrapped[l.Line] = l.DescriptionRows
		}
	}
	want := map[string][]string{
		"L03": {"Consultant Physician Review and", "Specialist Visiting Charges"},
		"L05": {"Tab. Paracetamol Extended Release", "650 mg"},
	}
	if len(wrapped) != 2 || !slices.Equal(wrapped["L03"], want["L03"]) || !slices.Equal(wrapped["L05"], want["L05"]) {
		t.Errorf("wrapped lines %v, want %v", wrapped, want)
	}

	reg, err := rulepacks.Registry()
	if err != nil {
		t.Fatal(err)
	}
	e := p.Truth.Engine
	period, cover, facts, err := datagen.EngineInput(e.Policy, e.Cover, e.Facts)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckSeeded(reg, period, cover, facts); err != nil {
		t.Errorf("the fixture doesn't adjudicate: %v", err)
	}

	pk := preparedFixture(t, s.ID)
	ins, err := BillInputs(pk, TruthParts(pk.Truth))
	if err != nil {
		t.Fatal(err)
	}
	if len(ins) != 1 {
		t.Fatalf("%d bills", len(ins))
	}
	tb, ok := TruthBill(pk.Truth, ins[0].Part)
	if !ok {
		t.Fatal("no truth bill")
	}
	b := jobs.Assemble(ins[0], truthAnswers(ins[0], tb))
	for _, c := range b.Checks {
		if c.Outcome != jobs.Pass {
			t.Errorf("a perfect copy fails %+v", c)
		}
	}
	for i, l := range b.Lines {
		if l.Amount == nil || l.Amount.Paise != tb.Lines[i].Amount.Paise {
			t.Errorf("line %d: amount %+v, truth %d", i, l.Amount, tb.Lines[i].Amount.Paise)
		}
	}

	// The same copy with L03's and L05's amounts swapped: each amount is a
	// number on the page, but on the other line's rows.
	answers := truthAnswers(ins[0], tb)
	lines := answers[0].Items.Lines
	i3, i5 := 2, 4
	if lines[i3].Description != tb.Lines[i3].Description || lines[i5].Description != tb.Lines[i5].Description {
		t.Fatal("the lines aren't where the test expects")
	}
	lines[i3].Amount, lines[i5].Amount = lines[i5].Amount, lines[i3].Amount
	sw := jobs.Assemble(ins[0], answers)
	for _, i := range []int{i3, i5} {
		var grounded, onRow jobs.Outcome
		for _, c := range sw.Checks {
			if c.Line != i {
				continue
			}
			if c.Name == jobs.CheckAmountGrounded {
				grounded = c.Outcome
			}
			if c.Name == jobs.CheckAmountOnRow {
				onRow = c.Outcome
			}
		}
		if grounded != jobs.Pass {
			t.Errorf("line %d: page grounding of the swapped amount is %s, want pass (that's why row grounding exists)", i, grounded)
		}
		if onRow != jobs.Fail {
			t.Errorf("line %d: row grounding of the swapped amount is %s, want fail", i, onRow)
		}
	}
}

// TestWrappedFixtureReplay replays the wrapped fixture's recorded calls with no
// key: its page, its bill and its lines' classification. TestWrappedFixture
// shows a perfect copy passes; this shows the recorded model's own extraction
// does: every check passes (row grounding included), every amount is exact and
// no line carries a flag. A line that fails here is a finding to report, never
// a reason to change the fixture, a cassette or the row rule. The classifier's
// answer must be valid and cover every line; its scores are logged, not gated.
func TestWrappedFixtureReplay(t *testing.T) {
	s := fixtureSpec(t, wrappedFixture)
	specs, err := Fixtures()
	if err != nil {
		t.Fatal(err)
	}
	register, err := RegisterOf(specs)
	if err != nil {
		t.Fatal(err)
	}
	pk := preparedFixture(t, s.ID)
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	log := &CallLog{}
	client, err := llm.NewClient(llm.Options{Mode: llm.ModeReplay, Cassettes: llm.NewCassetteStore(FixtureCassetteDir), Config: cfg, Observe: log.Observe})
	if err != nil {
		t.Fatal(err)
	}
	run, err := RunFixture(t.Context(), client, cfg, pk, register)
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Misses) > 0 {
		t.Fatalf("%d cassette misses, first %+v; record them with go run ./cmd/dev record-fixtures", len(run.Misses), run.Misses[0])
	}

	// Each recorded call was asked once. That every cassette in the folder
	// answers a request is TestFixtureCassettesAreAllAsked's, over every fixture.
	asked := map[string]bool{}
	for _, c := range log.Calls() {
		if asked[c.Hash] {
			t.Errorf("request %s was asked twice", c.Hash)
		}
		asked[c.Hash] = true
	}
	if len(asked) != 3 {
		t.Errorf("%d requests, want the page, the bill and the classifier", len(asked))
	}

	// The bill: one, answered, every check passing, every line matched with its
	// amount, unit price on its row and no silent error.
	if len(run.Bills.Results) != 1 {
		t.Fatalf("%d bills answered", len(run.Bills.Results))
	}
	br := run.Bills.Results[0]
	if br.Failed {
		t.Fatalf("the bill failed: %+v", br.Got.Failed())
	}
	for _, c := range br.Got.Failed() {
		t.Errorf("a check fails: line %d %s %s: %s", c.Line, c.Name, c.Field, c.Detail)
	}
	l := scoreBill(br)
	for name, r := range map[string]Ratio{
		"recall": l.Recall, "precision": l.Precision, "amount": l.Amount, "amount on its row": l.AmountsOnRow, "amount grounded": l.Grounded,
	} {
		if r.N != r.Of || r.Of != 8 {
			t.Errorf("%s is %d of %d, want 8 of 8", name, r.N, r.Of)
		}
	}
	if l.SilentErrors != 0 || l.RowOnlyFailures != 0 || l.AddUp.N != l.AddUp.Of {
		t.Errorf("silent errors %d, amounts grounded off their row %d, adding up %d of %d", l.SilentErrors, l.RowOnlyFailures, l.AddUp.N, l.AddUp.Of)
	}

	// The draft carries each amount exactly as the truth prints it, with no
	// flag on any line.
	if run.Draft == nil {
		t.Fatal("no draft was made")
	}
	pairs := pairDraftLines(run.Draft.Draft, pk.Truth)
	if len(run.Draft.Draft.Lines) != 8 || len(pairs) != 8 {
		t.Fatalf("%d draft lines, %d paired with the truth, want 8", len(run.Draft.Draft.Lines), len(pairs))
	}
	for _, dl := range run.Draft.Draft.Lines {
		if len(dl.Flags) > 0 {
			t.Errorf("%s %q carries flags %v", dl.Label, dl.Description.Text, dl.Flags)
		}
		w := pairs[dl.Label]
		if dl.Amount == nil || *dl.Amount != w.line.Amount.Paise {
			t.Errorf("%s %q: draft amount %v, truth %d", dl.Label, dl.Description.Text, dl.Amount, w.line.Amount.Paise)
		}
	}

	// The classifier answered once, validly, for every line.
	if len(run.Classifier.Results) != 1 {
		t.Fatalf("%d classifier answers", len(run.Classifier.Results))
	}
	cr := run.Classifier.Results[0]
	if !cr.Got.Valid || len(cr.Got.Lines) != 8 {
		t.Errorf("classifier valid %v with %d lines (errors %v)", cr.Got.Valid, len(cr.Got.Lines), cr.Got.Errors)
	}
	s2 := scoreClassifier(cr)
	t.Logf("classifier on the wrapped fixture: category %d of %d, item list %d of %d, treatment %d of %d, package rate %d of %d; draft flags %v",
		s2.Category.N, s2.Category.Of, s2.ItemList.N, s2.ItemList.Of, s2.Treatment.N, s2.Treatment.Of, s2.PackageRate.N, s2.PackageRate.Of, run.Draft.Draft.Flags)

	// The agent loop on the same claim (week 6, session 2): it replays with no miss and submits a
	// valid answer for every line. Whether its payable is the truth's is the end-to-end report's
	// fixture line, beside the single call's.
	loop := replayWrappedLoop(t)
	if loop.End != agent.LoopSubmitted || !loop.Classification.Valid || len(loop.Classification.Lines) != 8 {
		t.Errorf("the loop ended %q, valid %v, with %d lines (errors %v)", loop.End, loop.Classification.Valid,
			len(loop.Classification.Lines), loop.Classification.Errors)
	}
	s3 := scoreClassifier(ClassifierResult{Item: cr.Item, Got: loop.Classification})
	t.Logf("the loop on the wrapped fixture, %d turns: category %d of %d, item list %d of %d, treatment %d of %d, package rate %d of %d",
		len(loop.Hashes), s3.Category.N, s3.Category.Of, s3.ItemList.N, s3.ItemList.Of, s3.Treatment.N, s3.Treatment.Of, s3.PackageRate.N, s3.PackageRate.Of)
}

// replayWrappedLoop replays the agent loop on the wrapped fixture's replayed claim, failing on
// a miss.
func replayWrappedLoop(t *testing.T) agent.LoopRun {
	t.Helper()
	specs, err := Fixtures()
	if err != nil {
		t.Fatal(err)
	}
	register, err := RegisterOf(specs)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	client, err := llm.NewClient(llm.Options{Mode: llm.ModeReplay, Cassettes: llm.NewCassetteStore(FixtureCassetteDir), Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	run, err := RunFixture(t.Context(), client, cfg, preparedFixture(t, wrappedFixture), register)
	if err != nil || len(run.Misses) > 0 {
		t.Fatalf("the wrapped fixture's pipeline: %v, %d misses", err, len(run.Misses))
	}
	it, err := PipelineLoopItem(run)
	if err != nil {
		t.Fatal(err)
	}
	loop, err := agent.RunLoop(t.Context(), client, cfg, it.Loop, agent.DefaultLimits)
	if err != nil {
		t.Fatalf("the loop on the wrapped fixture: %v; record it with go run ./cmd/dev record-fixtures", err)
	}
	return loop
}
