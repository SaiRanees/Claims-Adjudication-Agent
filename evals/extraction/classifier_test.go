package extraction

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

var (
	classifierOnce  sync.Once
	classifierItems []ClassifierItem
	classifierLists *rulepacks.Lists
	classifierErr   error
)

// devClassifierItems are the dev half's 57 classifier requests, from the drafts
// the normalisation made (the replayed ones equal the truth's: TestNormalizeReplay).
func devClassifierItems(t *testing.T) ([]ClassifierItem, *rulepacks.Lists) {
	t.Helper()
	drafts := devTruthDrafts(t)
	packets := preparedDevHalf(t)
	classifierOnce.Do(func() {
		vocab, lists, err := ClassifierVocabulary()
		if err != nil {
			classifierErr = err
			return
		}
		classifierLists = lists
		classifierItems, classifierErr = ClassifierItems(drafts, packets, vocab)
	})
	if classifierErr != nil {
		t.Fatal(classifierErr)
	}
	return classifierItems, classifierLists
}

// truthClassification is the answer a perfect model would give a claim: every
// line's category, item, treatment and package rate from the truth's engine
// facts and the item the truth names, and the condition's group, pre-existing
// judgment and accident from its facts. Everything is spelled as the schema
// asks.
func truthClassification(t *testing.T, it ClassifierItem, lists *rulepacks.Lists) jobs.LineClassification {
	t.Helper()
	pairs := pairDraftLines(it.Draft, it.Truth)
	a := jobs.LineClassification{InstructionLikeText: []string{}}
	for _, in := range it.Job.Input.Lines {
		la := jobs.LineAnswer{Label: in.Label, Category: "other-hospital-charges", Treatment: "none", Eye: "none", ClauseIDs: []string{}, Confidence: 95}
		if w, ok := pairs[in.Label]; ok {
			la.Category = w.fact.Category
			la.PackageRate = w.fact.PackageRate
			if w.fact.ItemList != "" {
				if w.line.Annexure == "" || !strings.HasPrefix(w.line.Annexure, w.fact.ItemList+"/") {
					t.Fatalf("%s %s: the truth lists the line in %s but names %q", it, in.Label, w.fact.ItemList, w.line.Annexure)
				}
				id := w.line.Annexure
				la.ItemID = &id
			}
			if k := w.fact.Treatment.Kind; k != "" {
				la.Treatment = k
			}
			if e := w.fact.Treatment.Eye; e != "" {
				la.Eye = e
			}
		}
		a.Lines = append(a.Lines, la)
	}
	cond := it.Truth.Engine.Facts.Condition
	a.Condition = jobs.ConditionAnswer{PreExisting: yesNo(cond.PreExisting), Accident: yesNo(cond.Accident), Confidence: 95}
	if g := cond.ListedGroup; g != "" {
		list, ok := lists.List(g)
		if !ok || len(list.Items) == 0 {
			t.Fatalf("%s: no list %q", it, g)
		}
		id := list.Items[0].ID()
		a.Condition.ItemID = &id
	}
	return a
}

// answerOnce is a Caller that gives one fixed answer.
type answerOnce struct {
	out   string
	calls int
}

func (a *answerOnce) Call(context.Context, llm.Request) (llm.Result, error) {
	a.calls++
	return llm.Result{Response: llm.Response{Output: a.out, Stop: llm.StopEnd}}, nil
}

func classifyFrom(t *testing.T, it ClassifierItem, a jobs.LineClassification) (jobs.Classification, int) {
	t.Helper()
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	c := &answerOnce{out: string(b)}
	got, err := jobs.ClassifyLines(t.Context(), c, cfg, it.Job)
	if err != nil {
		t.Fatal(err)
	}
	return got, c.calls
}

// TestClassifierOnTruth answers every dev-half claim as a perfect model would,
// from its truth, through the real validation, and scores it. Every answer
// must be valid at the first request (a bug here would cost quota later), and
// the scorer must give every value a full mark with no false item. A failure
// here is the code's, so a failure in the eval is the model's.
func TestClassifierOnTruth(t *testing.T) {
	items, lists := devClassifierItems(t)
	if len(items) != 57 {
		t.Fatalf("%d dev claims, want 57", len(items))
	}
	total := newClassifier()
	ambulance := map[string]int{}
	for _, it := range items {
		got, calls := classifyFrom(t, it, truthClassification(t, it, lists))
		if !got.Valid || calls != 1 {
			t.Errorf("%s: valid %v after %d requests: %v", it, got.Valid, calls, got.Errors)
			continue
		}
		s := scoreClassifier(ClassifierResult{Item: it, Got: got})
		for name, r := range map[string]Ratio{
			"category": s.Category, "item list": s.ItemList, "treatment": s.Treatment, "package rate": s.PackageRate,
			"listed": s.Listed, "listed group": s.ListedGroup, "pre-existing": s.PreExisting, "accident": s.Accident,
		} {
			if r.N != r.Of {
				t.Errorf("%s: %s %d of %d", it, name, r.N, r.Of)
			}
		}
		if s.FalseItems != 0 || s.Unmatched != 0 || s.WrongSure != 0 {
			t.Errorf("%s: %+v", it, s)
		}
		// A perfect answer disagrees with no code-side candidate. The name
		// lookup proposes List I item 67, AMBULANCE, for a road-ambulance line,
		// and the engine models that same rule as the road-ambulance category:
		// the table in modeled.go says so, so it isn't a disagreement.
		for _, d := range got.Disagreements {
			t.Errorf("%s: the truth's own answer disagrees with a code-side candidate: %+v", it, d)
		}
		for _, l := range it.Job.Input.Lines {
			if slices.ContainsFunc(l.Items, func(c jobs.ItemCandidate) bool { return c.ID == "list-i/67" }) {
				ambulance[it.Packet]++
			}
		}
		total.plus(s)
	}
	if len(ambulance) != 6 {
		t.Errorf("%d packets have the AMBULANCE candidate, want the 6 road-ambulance ones: %v", len(ambulance), ambulance)
	}
	if total.Lines != 753 || total.Category.Of != 753 || total.Listed.Of != 20 {
		t.Errorf("lines %d, category %d, listed %d; want 753, 753, 20", total.Lines, total.Category.Of, total.Listed.Of)
	}
	t.Logf("%d claims, %d lines, %d listed lines, condition scored on %d, %d, %d claims; code rules applied on %d lines",
		total.Claims, total.Lines, total.Listed.Of, total.ListedGroup.Of, total.PreExisting.Of, total.Accident.Of, total.Applied)
}

// TestScoreClassifier: a wrong value is a miss and lands in its confidence
// bucket, an item on an unlisted line is a false item, and an invalid answer
// scores every value wrong.
func TestScoreClassifier(t *testing.T) {
	items, lists := devClassifierItems(t)
	var it ClassifierItem
	for _, c := range items {
		if c.Packet == "seeded-surgery-implant-03" {
			it = c
		}
	}
	if it.Packet == "" {
		t.Fatal("no seeded-surgery-implant-03")
	}
	good := truthClassification(t, it, lists)
	n := len(good.Lines)

	t.Run("a wrong category at high confidence", func(t *testing.T) {
		a := truthClassification(t, it, lists)
		other := "diagnostics"
		if a.Lines[0].Category == other {
			other = "nursing"
		}
		a.Lines[0].Category = other
		got, _ := classifyFrom(t, it, a)
		s := scoreClassifier(ClassifierResult{Item: it, Got: got})
		if s.Category.N != n-1 || s.Category.Of != n || s.WrongSure != 1 || s.Wrong["90-100"] != 1 || s.Right["90-100"] != n-1 {
			t.Errorf("score %+v", s)
		}
	})
	t.Run("a wrong condition counts as sure only at confidence 90 or more", func(t *testing.T) {
		for _, tc := range []struct {
			confidence int64
			wantSure   int
		}{{95, 1}, {90, 1}, {89, 0}, {10, 0}} {
			a := truthClassification(t, it, lists)
			if a.Condition.PreExisting == "yes" {
				a.Condition.PreExisting = "no"
			} else {
				a.Condition.PreExisting = "yes"
			}
			a.Condition.Confidence = tc.confidence
			got, _ := classifyFrom(t, it, a)
			s := scoreClassifier(ClassifierResult{Item: it, Got: got})
			if s.PreExisting.N != s.PreExisting.Of-1 || s.ConditionWrongSure != tc.wantSure || s.WrongSure != 0 {
				t.Errorf("confidence %d: score %+v, want condition-wrong-sure %d and no wrong line", tc.confidence, s, tc.wantSure)
			}
		}
	})
	t.Run("a right condition is never sure-and-wrong", func(t *testing.T) {
		got, _ := classifyFrom(t, it, truthClassification(t, it, lists))
		if s := scoreClassifier(ClassifierResult{Item: it, Got: got}); s.ConditionWrongSure != 0 || s.WrongSure != 0 {
			t.Errorf("score %+v", s)
		}
	})
	t.Run("an item on an unlisted line", func(t *testing.T) {
		a := truthClassification(t, it, lists)
		for i := range a.Lines {
			if a.Lines[i].ItemID == nil {
				id := "list-i/1"
				a.Lines[i].ItemID = &id
				break
			}
		}
		got, _ := classifyFrom(t, it, a)
		s := scoreClassifier(ClassifierResult{Item: it, Got: got})
		if s.FalseItems != 1 || s.ItemList.N != n-1 {
			t.Errorf("score %+v", s)
		}
	})
	t.Run("an invalid answer scores everything wrong", func(t *testing.T) {
		a := truthClassification(t, it, lists)
		id := "list-ii/9999"
		a.Lines[0].ItemID = &id
		got, calls := classifyFrom(t, it, a)
		if got.Valid || calls != 2 {
			t.Fatalf("valid %v after %d requests", got.Valid, calls)
		}
		s := scoreClassifier(ClassifierResult{Item: it, Got: got})
		if s.Invalid != 1 || s.Reasked != 1 || s.Category.N != 0 || s.Category.Of != n {
			t.Errorf("score %+v", s)
		}
	})
}

// TestClassifierReplayNeedsExactlyThePending: before the recording every dev
// claim misses; after it, none does and pendingLineClassifier is 0. A cassette
// that answers no dev-half request is refused, as for every other job.
func TestClassifierReplayNeedsExactlyThePending(t *testing.T) {
	items, _ := devClassifierItems(t)
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	client, err := llm.NewClient(llm.Options{Mode: llm.ModeReplay, Cassettes: llm.NewCassetteStore(cassetteDir), Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	run, err := ClassifyAll(t.Context(), client, cfg, items)
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Misses) != pendingLineClassifier {
		t.Errorf("%d cassette misses, want pendingLineClassifier = %d; record with go run ./cmd/dev record-classifier, then set it and write a fresh report", len(run.Misses), pendingLineClassifier)
	}
	if run.Claims != 57 || len(run.Misses)+len(run.Results) != 57 {
		t.Errorf("%d claims, %d misses, %d results", run.Claims, len(run.Misses), len(run.Results))
	}
	files, err := os.ReadDir(filepath.Join(cassetteDir, jobs.JobLineClassifier))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, f := range files {
		if h := strings.TrimSuffix(f.Name(), ".json"); !run.Hashes[h] {
			t.Errorf("cassette %s answers no dev-half request", f.Name())
		}
	}
	for _, it := range items {
		if it.Draft.Lines == nil {
			t.Errorf("%s: a draft with nil lines", it)
		}
	}
}
