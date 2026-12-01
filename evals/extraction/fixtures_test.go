package extraction

import (
	"slices"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

const wrappedFixture = "fixture-wrapped-description"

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

	pk, err := PrepareSpec(t.Context(), pdfium, s, GroupFixture)
	if err != nil {
		t.Fatal(err)
	}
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
