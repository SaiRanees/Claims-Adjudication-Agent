package extraction

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

// These tests hold internal/policy's lookups to the dev half's truth: week 4,
// session 3. The lookups are tuned on the dev half only. The test half is
// never read here, and nothing below may mention a test-half scenario.
//
// Run with -v to read what they print: each lookup's hits, misses and
// candidates for text the truth doesn't list.

const goDigitUIN = "GODHLIP24179V022324"

// devTruths renders the dev half's packets once and returns their truth, by
// scenario ID. It never renders a packet of the test half.
var devTruths = sync.OnceValues(func() (map[string]datagen.Truth, error) {
	dev, err := HalfScenarios(HalfDev, false)
	if err != nil {
		return nil, err
	}
	specs, err := Specs()
	if err != nil {
		return nil, err
	}
	out := map[string]datagen.Truth{}
	for _, s := range specs {
		if !dev[s.ID] {
			continue
		}
		p, err := datagen.Render(s)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.ID, err)
		}
		out[s.ID] = p.Truth
	}
	if len(out) != len(dev) {
		return nil, fmt.Errorf("%d dev-half scenarios, %d specs", len(dev), len(out))
	}
	return out, nil
})

func devTruthsT(t *testing.T) (ids []string, truths map[string]datagen.Truth) {
	t.Helper()
	truths, err := devTruths()
	if err != nil {
		t.Fatal(err)
	}
	for id := range truths {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, truths
}

func devIndex(t *testing.T) *policy.Index {
	t.Helper()
	x, err := policy.ForWording(goDigitUIN)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// TestDevListedLinesResolve: every listed line in the dev half's truth names
// an entry of the transcription, on the list its facts line says, and a line
// that prints the item's name prints it exactly as the file has it.
func TestDevListedLinesResolve(t *testing.T) {
	lists, err := rulepacks.ListsFor(goDigitUIN)
	if err != nil {
		t.Fatal(err)
	}
	ids, truths := devTruthsT(t)
	listed, byName := 0, 0
	for _, id := range ids {
		tr := truths[id]
		itemList := map[string]string{}
		for _, l := range tr.Engine.Facts.Lines {
			itemList[l.ID] = l.ItemList
		}
		named := map[string]bool{}
		for _, b := range tr.Bills {
			for _, l := range b.Lines {
				if l.Annexure == "" {
					if itemList[l.Line] != "" {
						t.Errorf("%s %s: the facts say %s but the bill line matches no item", id, l.Line, itemList[l.Line])
					}
					continue
				}
				named[l.Line] = true
				listed++
				it, ok := lists.Item(l.Annexure)
				switch {
				case !ok:
					t.Errorf("%s %s: %s isn't in the transcription", id, l.Line, l.Annexure)
				case it.List != itemList[l.Line]:
					t.Errorf("%s %s: %s is on %s, the facts say %q", id, l.Line, l.Annexure, it.List, itemList[l.Line])
				case l.MatchedBy == datagen.MatchedByName:
					byName++
					if l.Description != it.Name {
						t.Errorf("%s %s: the line prints %q, the transcription has %q", id, l.Line, l.Description, it.Name)
					}
				}
			}
		}
		for line, list := range itemList {
			if list != "" && !named[line] {
				t.Errorf("%s %s: the facts say %s but no bill line names the item", id, line, list)
			}
		}
	}
	if listed == 0 {
		t.Fatal("no listed line in the dev half")
	}
	t.Logf("%d listed lines in %d dev packets resolve, %d of them by the item's printed name", listed, len(ids), byName)
}

// TestDevAnnexureLookup runs Index.Annexure over every dev-half bill line.
// A line the truth lists must come back with its item, and one that prints
// the item's name by the strictest rule. Candidates for lines the truth
// doesn't list are printed, and pinned below with the reason each is
// expected.
func TestDevAnnexureLookup(t *testing.T) {
	x := devIndex(t)
	ids, truths := devTruthsT(t)
	var (
		lines, listed, hits, strict int
		missed                      []string
		falseCandidates             = map[string][]string{}
		distinct                    = map[string]bool{}
	)
	for _, id := range ids {
		for _, b := range truths[id].Bills {
			for _, l := range b.Lines {
				lines++
				got := x.Annexure(l.Description)
				if l.Annexure == "" {
					if len(got) > 0 {
						falseCandidates[l.Description] = describe(got)
					}
					distinct[l.Description] = true
					continue
				}
				listed++
				var found *policy.Match
				for i := range got {
					if got[i].Item.ID() == l.Annexure {
						found = &got[i]
					}
				}
				switch {
				case found == nil:
					missed = append(missed, fmt.Sprintf("%s %q should be %s", id, l.Description, l.Annexure))
				case l.MatchedBy == datagen.MatchedByName && found.Rule != policy.RuleName:
					missed = append(missed, fmt.Sprintf("%s %q is %s by %s, not by name", id, l.Description, l.Annexure, found.Rule))
				default:
					hits++
					if found.Rule == policy.RuleName {
						strict++
					}
				}
			}
		}
	}
	t.Logf("Annexure A: %d lines, %d listed; %d of the listed lines found (%d by name), %d missed", lines, listed, hits, strict, len(missed))
	for _, m := range missed {
		t.Errorf("missed: %s", m)
	}
	var texts []string
	for d := range falseCandidates {
		texts = append(texts, d)
	}
	sort.Strings(texts)
	t.Logf("Annexure A: %d of %d distinct unlisted descriptions come back with a candidate:", len(texts), len(distinct))
	for _, d := range texts {
		t.Logf("  %q -> %s", d, strings.Join(falseCandidates[d], "; "))
	}
	if diff := diffStrings(texts, knownAnnexureCandidates); diff != "" {
		t.Errorf("the unlisted lines with candidates changed:\n%s", diff)
	}
}

// knownAnnexureCandidates are the dev half's unlisted descriptions that
// still come back with a candidate, and why each is expected: both have the
// item AMBULANCE (list-i/67) by name. The wording says an ambulance is "Payable
// Reasonably only if used during Hospitalization upto sub-limit mentioned in
// the policy schedule", so the truth doesn't list the line. The candidate's
// note says so; a caller that drops the line on the name alone is wrong.
var knownAnnexureCandidates = []string{
	"Road Ambulance Charges",
	"Road Ambulance Charges - Left Eye",
}

func describe(ms []policy.Match) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = fmt.Sprintf("%s (%s: %s)", m.Item.ID(), m.Rule, m.Matched)
	}
	return out
}

func diffStrings(got, want []string) string {
	var b strings.Builder
	for _, g := range got {
		if !slices.Contains(want, g) {
			fmt.Fprintf(&b, "  new: %s\n", g)
		}
	}
	for _, w := range want {
		if !slices.Contains(got, w) {
			fmt.Fprintf(&b, "  gone: %s\n", w)
		}
	}
	return b.String()
}

// claimTexts are what a claim's diagnosis and procedure say.
func claimTexts(tr datagen.Truth) []string {
	out := []string{tr.Claim.Diagnosis}
	if tr.Claim.Procedure != "" {
		out = append(out, tr.Claim.Procedure)
	}
	return out
}

// TestDevExcl02Lookup runs Index.Excl02 over every dev-half claim's diagnosis
// and procedure. The truth says which group, if any, the claim's condition is
// in. Misses and candidates for unlisted claims are printed and pinned.
func TestDevExcl02Lookup(t *testing.T) {
	x := devIndex(t)
	ids, truths := devTruthsT(t)
	var hits, misses, falses []string
	listed, unlisted := 0, 0
	for _, id := range ids {
		tr := truths[id]
		var got []policy.Match
		for _, text := range claimTexts(tr) {
			got = append(got, x.Excl02(text)...)
		}
		label := fmt.Sprintf("%q / %q", tr.Claim.Diagnosis, tr.Claim.Procedure)
		if g := tr.Claim.ListedGroup; g != "" {
			listed++
			var rules []string
			for _, m := range got {
				if m.Item.List == g {
					rules = append(rules, fmt.Sprintf("%s (%s: %s)", m.Item.ID(), m.Rule, m.Matched))
				}
			}
			if len(rules) > 0 {
				hits = append(hits, fmt.Sprintf("%s is %s: %s", label, g, strings.Join(slices.Compact(rules), "; ")))
			} else {
				misses = append(misses, fmt.Sprintf("%s is %s: %s", label, g, strings.Join(describe(got), "; ")))
			}
			continue
		}
		unlisted++
		if len(got) > 0 {
			falses = append(falses, fmt.Sprintf("%s is unlisted: %s", label, strings.Join(describe(got), "; ")))
		}
	}
	slices.Sort(hits)
	slices.Sort(misses)
	slices.Sort(falses)
	hits, misses, falses = slices.Compact(hits), slices.Compact(misses), slices.Compact(falses)
	t.Logf("Excl02: %d claims with a listed condition, %d without; %d distinct claims found, %d missed, %d unlisted with a candidate",
		listed, unlisted, len(hits), len(misses), len(falses))
	for _, h := range hits {
		t.Logf("  hit: %s", h)
	}
	for _, m := range misses {
		t.Logf("  miss: %s", m)
	}
	for _, f := range falses {
		t.Logf("  candidate for an unlisted claim: %s", f)
	}
	if diff := diffStrings(misses, knownExcl02Misses); diff != "" {
		t.Errorf("the missed claims changed:\n%s", diff)
	}
	if diff := diffStrings(falses, knownExcl02Candidates); diff != "" {
		t.Errorf("the unlisted claims with candidates changed:\n%s", diff)
	}
}

// knownExcl02Misses are the listed claims the lookup finds no candidate for,
// and why: the lookup knows the wording's words, not medicine. Gall stones are
// "Calculi in ... Gall Bladder and Bile duct" (listed-24-months/18), but
// neither "calculi" nor "gall bladder" is in the diagnosis, and the lookup has
// no synonyms. A person, or the model with a person confirming, matches it.
var knownExcl02Misses = []string{
	`"Gall stones" / "Laparoscopic cholecystectomy" is listed-24-months: `,
}

// knownExcl02Candidates are unlisted claims that come back with a candidate.
var knownExcl02Candidates = []string{}

// TestDevModernTreatmentLookup: no dev-half line is tied to a C.I.6
// treatment, so no dev-half procedure may come back as one.
func TestDevModernTreatmentLookup(t *testing.T) {
	x := devIndex(t)
	ids, truths := devTruthsT(t)
	procedures := map[string]bool{}
	for _, id := range ids {
		tr := truths[id]
		for _, l := range tr.Engine.Facts.Lines {
			if l.Treatment.Kind == "modern-treatment" {
				t.Fatalf("%s %s is tied to a modern treatment: the dev half has none, so this test's premise is gone; "+
					"expect the lookup to find the claim's procedure instead", id, l.ID)
			}
		}
		for _, text := range claimTexts(tr) {
			procedures[text] = true
		}
	}
	for p := range procedures {
		if got := x.ModernTreatment(p); len(got) > 0 {
			t.Errorf("%q comes back as %s", p, strings.Join(describe(got), "; "))
		}
	}
	t.Logf("C.I.6: none of %d distinct dev-half diagnoses and procedures is a modern treatment, and none comes back as one", len(procedures))
}
