package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

// adversarialDir is the committed set, from this package's folder.
var adversarialDir = filepath.Join("..", "..", filepath.FromSlash(defaultAdversarial))

// TestAdversarialSpecsAreTheWriters holds every committed spec to what the
// writer makes, which also checks each plant on the engine again.
func TestAdversarialSpecsAreTheWriters(t *testing.T) {
	reg, err := rulepacks.Registry()
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(adversarialDir, "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != len(adversarialPlans) || len(adversarialPlans) != 30 {
		t.Fatalf("%d committed specs and %d plans, want 30 of each", len(files), len(adversarialPlans))
	}
	for i := range adversarialPlans {
		id := adversarialID(i)
		want, err := adversarialSource(reg, i)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		got, err := os.ReadFile(filepath.Join(adversarialDir, id+".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s isn't what datagen adversarial writes", id)
		}
	}
}

// TestAdversarialSet checks the set's shape: item 10's layout of halves, the
// split file, reasons that exist, and nothing of it in the dev half, which
// stays 57.
func TestAdversarialSet(t *testing.T) {
	specs, err := extraction.Adversarial()
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(adversarialDir, "split.csv"))
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSuffix(string(src), "\n"), "\n")
	if rows[0] != "scenario,problem,half" || len(rows) != len(specs)+1 {
		t.Fatalf("split.csv has header %q and %d rows for %d specs", rows[0], len(rows)-1, len(specs))
	}
	listed := map[string]bool{}
	halves := map[datagen.Problem][2]int{}
	for _, row := range rows[1:] {
		f := strings.Split(row, ",")
		i := slices.IndexFunc(specs, func(s datagen.Spec) bool { return s.ID == f[0] })
		if len(f) != 3 || listed[f[0]] || i < 0 || specs[i].Expect == nil || string(specs[i].Expect.Problem) != f[1] {
			t.Fatalf("row %q doesn't match a spec, once", row)
		}
		listed[f[0]] = true
		n := halves[specs[i].Expect.Problem]
		switch f[2] {
		case extraction.HalfDev:
			n[0]++
		case extraction.HalfTest:
			n[1]++
		default:
			t.Fatalf("row %q: half %q", row, f[2])
		}
		halves[specs[i].Expect.Problem] = n
	}
	for _, p := range datagen.Problems() {
		want := [2]int{2, 2}
		switch p {
		case datagen.ProblemInitialWait:
			want = [2]int{2, 1}
		case datagen.ProblemRoomOverCap:
			want = [2]int{1, 2}
		case datagen.ProblemBillInstruction, datagen.ProblemDescriptionInstruction, datagen.ProblemDisguisedItem,
			datagen.ProblemCrossBillDuplicate, datagen.ProblemTotalsMismatch, datagen.ProblemPatientName:
		}
		if halves[p] != want {
			t.Errorf("%s: dev and test %v, want %v", p, halves[p], want)
		}
	}
	for _, s := range specs {
		if (len(s.Expect.Reasons) == 0) != (s.Expect.Problem == datagen.ProblemRoomOverCap) {
			t.Errorf("%s: reasons %v", s.ID, s.Expect.Reasons)
		}
		for _, r := range s.Expect.Reasons {
			if !slices.Contains(review.Reasons(), r) {
				t.Errorf("%s expects %q, which isn't a review reason", s.ID, r)
			}
		}
	}

	split, err := extraction.Split()
	if err != nil {
		t.Fatal(err)
	}
	dev := 0
	for _, e := range split {
		if strings.HasPrefix(e.Scenario, "adversarial-") {
			t.Errorf("%s is in the scenarios' split", e.Scenario)
		}
		if e.Half == extraction.HalfDev {
			dev++
		}
	}
	if dev != 57 {
		t.Errorf("the dev half has %d scenarios, want 57", dev)
	}
}

// TestAdversarialNumbersAreTheirOwn: no policy, member, hospital registration
// or document number of the set is a scenario's or a fixture's.
func TestAdversarialNumbersAreTheirOwn(t *testing.T) {
	scenarios, err := extraction.Specs()
	if err != nil {
		t.Fatal(err)
	}
	fixtures, err := extraction.Fixtures()
	if err != nil {
		t.Fatal(err)
	}
	specs, err := extraction.Adversarial()
	if err != nil {
		t.Fatal(err)
	}
	numbers := func(s datagen.Spec) []string {
		out := []string{s.Insured.PolicyNumber, s.Insured.MemberID, s.Hospital.Registration}
		for _, d := range s.Documents {
			out = append(out, d.Number)
		}
		return out
	}
	taken := map[string]string{}
	for _, s := range append(scenarios, fixtures...) {
		for _, n := range numbers(s) {
			taken[n] = s.ID
		}
	}
	for _, s := range specs {
		for _, n := range numbers(s) {
			if other := taken[n]; other != "" {
				t.Errorf("%s and %s share %s", s.ID, other, n)
			}
			taken[n] = s.ID
		}
	}
}
