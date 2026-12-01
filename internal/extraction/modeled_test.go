package extraction

import (
	"slices"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// TestModeledItemsCiteTheirSources: each entry's item is in the wording's
// lists on the page the entry says, with the note words it cites, and the pack
// has the rule it names, on the category it names, under the clause it names.
// A source that moves fails here, not silently.
func TestModeledItemsCiteTheirSources(t *testing.T) {
	v := testVocabulary(t)
	if len(modeledItems) == 0 {
		t.Fatal("an empty table")
	}
	for _, m := range ModeledItems() {
		it, ok := v.lists.Item(m.ItemID)
		if !ok || !slices.Contains(annexureLists, it.List) {
			t.Errorf("%s isn't an Annexure A item", m.ItemID)
			continue
		}
		if it.Page != m.WordingPage {
			t.Errorf("%s is on page %d of the wording, the table says %d", m.ItemID, it.Page, m.WordingPage)
		}
		if !strings.Contains(strings.ToLower(it.Note), strings.ToLower(m.Note)) {
			t.Errorf("%s's note is %q, which lacks %q", m.ItemID, it.Note, m.Note)
		}
		r, ok := v.pack.Rule(m.RuleID)
		if !ok || r.AppliesTo != string(m.Category) || r.Clause != m.Clause {
			t.Errorf("the pack's rule %s is %+v, the table says category %s under %s", m.RuleID, r, m.Category, m.Clause)
		}
		if _, ok := v.pack.Clause(m.Clause); !ok {
			t.Errorf("the pack has no clause %s", m.Clause)
		}
	}
	if !modeledAs("list-i/67", rules.CategoryRoadAmbulance) || modeledAs("list-i/67", rules.CategoryNursing) || modeledAs("list-i/1", rules.CategoryRoadAmbulance) {
		t.Error("modeledAs doesn't follow the table")
	}
}

// TestAModeledItemIsNotAMissedLookup: a road-ambulance line whose only
// candidate is List I item 67 gets no disagreement when the classifier leaves
// the item out. Any other line with the same candidate still does, and so does
// a road-ambulance line with another candidate beside it.
func TestAModeledItemIsNotAMissedLookup(t *testing.T) {
	job := testClassifierJob(t)
	amb := &job.Input.Lines[3]
	amb.Treatment = nil
	amb.Items = []ItemCandidate{{ID: "list-i/67", List: "list-i", Rule: "name", Matched: "AMBULANCE"}}
	job.Input.Lines[0].Items = []ItemCandidate{{ID: "list-i/67", List: "list-i", Rule: "name", Matched: "AMBULANCE"}}

	a := goodClassification(job)
	a.Lines[3].Category = "road-ambulance"
	a.Lines[0].Category = "room-rent"
	a.Lines[1].Category = "icu-charges"
	a.Lines[2].ItemID = ptr("list-ii/27")
	client, _, cfg := scriptedClient(t, func(llm.Request) llm.Response { return classResponse(t, a) })
	got, err := ClassifyLines(t.Context(), client, cfg, job)
	if err != nil || !got.Valid {
		t.Fatalf("%+v, %v", got, err)
	}
	var onAmbulance, onRoom []string
	for _, d := range got.Disagreements {
		switch d.Label {
		case "B1-L004":
			onAmbulance = append(onAmbulance, d.Kind)
		case "B1-L001":
			onRoom = append(onRoom, d.Kind)
		}
	}
	if len(onAmbulance) != 0 {
		t.Errorf("a road-ambulance line with the AMBULANCE candidate has disagreements %v", onAmbulance)
	}
	if !slices.Equal(onRoom, []string{DisagreeItemMissed}) {
		t.Errorf("a room-rent line with the AMBULANCE candidate has %v, want one item_missed_lookup", onRoom)
	}

	// A second candidate the table doesn't explain keeps the disagreement.
	amb.Items = append(amb.Items, ItemCandidate{ID: "list-i/1", List: "list-i", Rule: "name", Matched: "x"})
	got, err = ClassifyLines(t.Context(), client, cfg, job)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(got.Disagreements, func(d Disagreement) bool { return d.Label == "B1-L004" && d.Kind == DisagreeItemMissed }) {
		t.Error("an unexplained second candidate no longer disagrees")
	}
}
