package extraction

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// classifierReport is syntheticReport with a line-classifier section, as a
// report written after the recording has: 57 claims, 753 lines, and scores.
func classifierReport() Report {
	r := syntheticReport()
	c := newClassifier()
	c.Claims, c.Lines = 57, 753
	c.Category, c.ItemList, c.Treatment, c.PackageRate = Ratio{750, 753}, Ratio{751, 753}, Ratio{753, 753}, Ratio{752, 753}
	c.Listed = Ratio{19, 20}
	c.ListedGroup, c.PreExisting, c.Accident = Ratio{34, 35}, Ratio{33, 35}, Ratio{35, 35}
	c.Invalid, c.Reasked, c.Unmatched, c.FalseItems, c.WrongSure, c.Applied = 1, 4, 0, 2, 3, 6
	c.ConditionWrongSure = 1
	c.Disagreements["item_missed_lookup"] = 6
	c.Right["90-100"], c.Wrong["90-100"] = 700, 3
	r.Metrics.LineClassifier = map[string]Classifier{GroupAll: c}
	return r
}

func TestThresholdsHoldTheLineClassifier(t *testing.T) {
	th, err := GenerateThresholds(classifierReport())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		set  map[string]int64
		name string
		path string
		want int64
	}{
		{th.Pinned, "pinned", "/metrics/line_classifier/all/claims", 57},
		{th.Pinned, "pinned", "/metrics/line_classifier/all/lines", 753},
		{th.Pinned, "pinned", "/metrics/line_classifier/all/category/of", 753},
		{th.Pinned, "pinned", "/metrics/line_classifier/all/listed_lines/of", 20},
		{th.Pinned, "pinned", "/metrics/line_classifier/all/listed_group/of", 35},
		{th.Floors, "floors", "/metrics/line_classifier/all/category/n", 750},
		{th.Floors, "floors", "/metrics/line_classifier/all/listed_lines/n", 19},
		{th.Floors, "floors", "/metrics/line_classifier/all/pre_existing/n", 33},
		{th.Ceilings, "ceilings", "/metrics/line_classifier/all/invalid", 1},
		{th.Ceilings, "ceilings", "/metrics/line_classifier/all/false_items", 2},
		{th.Ceilings, "ceilings", "/metrics/line_classifier/all/wrong_at_90_or_more", 3},
		{th.Ceilings, "ceilings", "/metrics/line_classifier/all/condition_wrong_at_90_or_more", 1},
		{th.Ceilings, "ceilings", "/metrics/line_classifier/all/unmatched", 0},
	} {
		if got, ok := tc.set[tc.path]; !ok || got != tc.want {
			t.Errorf("%s %s = %d (present %v), want %d", tc.name, tc.path, got, ok, tc.want)
		}
	}
	// What describes the run isn't held: re-asks, the code rules applied, the
	// disagreements and the confidence buckets.
	for _, set := range []map[string]int64{th.Pinned, th.Floors, th.Ceilings} {
		for path := range set {
			for _, banned := range []string{"/reasked", "/applied", "/disagreements/", "_by_confidence"} {
				if strings.HasPrefix(path, "/metrics/line_classifier/") && strings.Contains(path, banned) {
					t.Errorf("%s is held", path)
				}
			}
		}
	}
}

// TestAReportWithoutTheClassifierHoldsNoneOfIt: the committed reports have no
// line-classifier section, and their thresholds gain no key from this change.
func TestAReportWithoutTheClassifierHoldsNoneOfIt(t *testing.T) {
	th, err := GenerateThresholds(syntheticReport())
	if err != nil {
		t.Fatal(err)
	}
	for _, set := range []map[string]int64{th.Pinned, th.Floors, th.Ceilings} {
		for path := range set {
			if strings.Contains(path, "line_classifier") {
				t.Errorf("%s is held for a report with no classifier", path)
			}
		}
	}
	b, err := json.Marshal(syntheticReport().Metrics)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "line_classifier") {
		t.Error("a report with no classifier encodes a line_classifier key, which would move every committed report")
	}
}

// TestTheWriterAcceptsTheClassifierAsAnAddition: thresholds made from the old
// report, then from one with the classifier, only gain keys; and a later
// report that drops the section, shrinks a denominator or lowers a score is
// refused.
func TestTheWriterAcceptsTheClassifierAsAnAddition(t *testing.T) {
	prev, err := GenerateThresholds(syntheticReport())
	if err != nil {
		t.Fatal(err)
	}
	next, err := GenerateThresholds(classifierReport())
	if err != nil {
		t.Fatal(err)
	}
	if problems := NotLowered(prev, next); len(problems) != 0 {
		t.Errorf("adding the classifier is refused: %q", problems)
	}
	if len(next.Pinned) <= len(prev.Pinned) || len(next.Floors) <= len(prev.Floors) {
		t.Errorf("the classifier added no keys: %d to %d pinned, %d to %d floors", len(prev.Pinned), len(next.Pinned), len(prev.Floors), len(next.Floors))
	}

	for name, edit := range map[string]func(r *Report){
		"the section dropped": func(r *Report) { r.Metrics.LineClassifier = nil },
		"a denominator shrunk": func(r *Report) {
			c := r.Metrics.LineClassifier[GroupAll]
			c.Category = Ratio{700, 700}
			r.Metrics.LineClassifier[GroupAll] = c
		},
		"a floor lowered": func(r *Report) {
			c := r.Metrics.LineClassifier[GroupAll]
			c.Category.N = 700
			r.Metrics.LineClassifier[GroupAll] = c
		},
		"a ceiling raised": func(r *Report) {
			c := r.Metrics.LineClassifier[GroupAll]
			c.WrongSure = 9
			r.Metrics.LineClassifier[GroupAll] = c
		},
	} {
		t.Run(name, func(t *testing.T) {
			worse := classifierReport()
			worse.Metrics.LineClassifier = map[string]Classifier{GroupAll: worse.Metrics.LineClassifier[GroupAll]}
			edit(&worse)
			worseTh, err := GenerateThresholds(worse)
			if err != nil {
				t.Fatal(err)
			}
			if problems := NotLowered(next, worseTh); len(problems) == 0 {
				t.Error("the writer would accept it")
			}
			fails, err := next.Check(worse)
			if err != nil {
				t.Fatal(err)
			}
			if len(fails) == 0 {
				t.Error("the thresholds don't reject the worse report")
			}
		})
	}
	if _, err := next.Check(classifierReport()); err != nil {
		t.Fatal(err)
	}
	if fails, _ := next.Check(classifierReport()); !slices.Equal(fails, nil) && len(fails) != 0 {
		t.Errorf("the report the thresholds came from fails them: %q", fails)
	}
}
