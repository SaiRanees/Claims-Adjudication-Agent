package extraction

import (
	"fmt"
	"strings"
	"testing"
)

// TestPrintedFacts lists, for every dev-half packet, which truth facts it
// prints and which of the facts job's fields its discharge summary prints,
// and pins the counts. This is the report week 4's session 1 starts from:
// a fact no page prints is never scored (printed.go).
func TestPrintedFacts(t *testing.T) {
	packets := preparedDevHalf(t)
	type tally struct {
		packets, summaries int
		fields             map[FactField]int
		truth              map[TruthFact]map[Where]int
	}
	by := map[string]*tally{}
	for _, g := range []string{GroupGolden, GroupSeeded, GroupAll} {
		by[g] = &tally{fields: map[FactField]int{}, truth: map[TruthFact]map[Where]int{}}
	}
	for _, pk := range packets {
		p := PrintedFacts(pk.Truth, pk.Spec)
		if p.Summaries > 1 {
			t.Errorf("%s: %d discharge summaries; the facts job scores one", pk.ID, p.Summaries)
		}
		if p.Summaries == 0 && len(p.Fields) != 0 {
			t.Errorf("%s: no discharge summary, but it prints %v", pk.ID, p.Fields)
		}
		var printed []string
		for _, f := range FactFields() {
			if p.Fields[f] {
				printed = append(printed, string(f))
			}
		}
		t.Logf("%s: %d discharge summary; prints %s", pk.ID, p.Summaries, strings.Join(printed, ", "))
		for _, g := range []string{pk.Group, GroupAll} {
			ty := by[g]
			ty.packets++
			ty.summaries += p.Summaries
			for f := range p.Fields {
				ty.fields[f]++
			}
			for fact, w := range p.Truth {
				if ty.truth[fact] == nil {
					ty.truth[fact] = map[Where]int{}
				}
				ty.truth[fact][w]++
			}
		}
	}
	for _, g := range []string{GroupGolden, GroupSeeded, GroupAll} {
		ty := by[g]
		var fields, facts []string
		for _, f := range FactFields() {
			fields = append(fields, fmt.Sprintf("%s %d", f, ty.fields[f]))
		}
		for _, f := range TruthFacts() {
			w := ty.truth[f]
			facts = append(facts, fmt.Sprintf("%s: summary %d, elsewhere %d, nowhere %d, absent %d",
				f, w[OnSummary], w[Elsewhere], w[Nowhere], w[Absent]))
		}
		t.Logf("%s: %d packets, %d with a discharge summary\n  fields printed by a discharge summary: %s\n  truth facts:\n    %s",
			g, ty.packets, ty.summaries, strings.Join(fields, ", "), strings.Join(facts, "\n    "))
	}
	all := by[GroupAll]
	if all.packets != 51 || all.summaries != 29 {
		t.Errorf("%d packets with %d discharge summaries, want 51 with 29", all.packets, all.summaries)
	}
	// The 22 golden packets print bills only, so none of the claim's facts is
	// printed on any page of theirs; the 29 seeded packets all have a
	// discharge summary, and 14 of them print a procedure and its date.
	if g, s := by[GroupGolden], by[GroupSeeded]; g.summaries != 0 || s.summaries != 29 || s.packets != 29 {
		t.Errorf("golden: %d discharge summaries, seeded: %d of %d packets, want 0 and 29 of 29", g.summaries, s.summaries, s.packets)
	}
	for f, want := range map[FactField]int{FactProcedure: 14, FactSurgeryDate: 14, FactOnset: 29, FactHistory: 29} {
		if all.fields[f] != want {
			t.Errorf("%s is printed by %d discharge summaries, want %d", f, all.fields[f], want)
		}
	}
	// No page prints a pre-existing status or a listed group (ADR 0019).
	for _, f := range []TruthFact{TruthPreExisting, TruthListedGroup} {
		if n := all.truth[f][OnSummary] + all.truth[f][Elsewhere]; n != 0 {
			t.Errorf("%s is printed on %d packets, but no page prints it", f, n)
		}
	}
	// A discharge summary always prints its number, patient and registration
	// number, the stay, the dates, the diagnosis, the doctor and the accident
	// answer.
	for _, f := range []FactField{FactDocumentNumber, FactPatient, FactRegistration, FactAdmission, FactDischarge,
		FactDiagnosis, FactDoctor, FactAccident, FactStay} {
		if all.fields[f] != all.summaries {
			t.Errorf("%s is printed by %d of %d discharge summaries", f, all.fields[f], all.summaries)
		}
	}
}
