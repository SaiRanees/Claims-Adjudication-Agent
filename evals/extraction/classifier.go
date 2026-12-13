package extraction

import (
	"context"
	"fmt"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

// The line classifier's eval (week 5, session 1). Each dev-half claim's draft,
// as normalisation made it, is projected, classified, and the answer scored
// against the truth's engine facts: the category, Annexure A list, treatment
// and eye, package rate and flags of every line, and the claim's listed group,
// pre-existing judgment and accident reading where a discharge summary prints
// them. Replay is the default, and the numbers are the report's, never a
// test's.

// pendingLineClassifier is how many classifier requests have no cassette yet:
// all 57 dev claims before the recording, 0 after, as pendingClassification
// was. The replay test needs exactly this many misses, so a recording is
// followed by a change here and a fresh report, never the other way round.
// Recorded on 2 December 2026: 57 claims, one re-asked.
const pendingLineClassifier = 0

// ClassifierItem is one dev-half claim to classify.
type ClassifierItem struct {
	Packet string
	Job    jobs.ClassifierJob
	Draft  jobs.Draft
	Truth  datagen.Truth
}

func (c ClassifierItem) String() string { return c.Packet }

// ClassifierItems makes the classifier's request for each packet's draft, in
// the drafts' order.
func ClassifierItems(drafts []PacketDraft, packets []Packet, vocab *jobs.Vocabulary) ([]ClassifierItem, error) {
	byID := map[string]Packet{}
	for _, pk := range packets {
		byID[pk.ID] = pk
	}
	var out []ClassifierItem
	for _, pd := range drafts {
		pk, ok := byID[pd.Packet]
		if !ok {
			return nil, fmt.Errorf("no packet %s for its draft", pd.Packet)
		}
		out = append(out, ClassifierItem{
			Packet: pd.Packet, Draft: pd.Draft, Truth: pk.Truth,
			Job: jobs.ClassifierJob{Input: jobs.ClassifierInputOf(pd.Draft), Vocab: vocab},
		})
	}
	return out, nil
}

// ClassifierRun is what classifying a set of claims gave.
type ClassifierRun struct {
	Model  string
	Claims int // tried, misses included
	Misses []Miss
	// Results are the claims answered, invalid ones included.
	Results []ClassifierResult
	// Hashes are every request's hash; Answered those with an answer.
	Hashes, Answered map[string]bool
}

// ClassifierResult is one claim's classification.
type ClassifierResult struct {
	Item ClassifierItem
	Got  jobs.Classification
}

// ClassifyAll classifies each claim through client with cfg. A miss moves on to
// the next; a stop error ends the run and is returned with what was done.
func ClassifyAll(ctx context.Context, client jobs.Caller, cfg llm.Config, items []ClassifierItem) (ClassifierRun, error) {
	run := ClassifierRun{Model: cfg.Jobs[jobs.JobLineClassifier].Model, Hashes: map[string]bool{}, Answered: map[string]bool{}}
	for _, it := range items {
		got, err := jobs.ClassifyLines(ctx, client, cfg, it.Job)
		for _, a := range got.Attempts {
			run.Hashes[a.Hash] = true
			if a.Outcome != "error" {
				run.Answered[a.Hash] = true
			}
		}
		switch {
		case err == nil:
		case StopErr(err):
			return run, err
		case missErr(err):
			var h string
			if n := len(got.Attempts); n > 0 {
				h = got.Attempts[n-1].Hash
			}
			run.Claims++
			run.Misses = append(run.Misses, Miss{Job: jobs.JobLineClassifier, Model: run.Model, Packet: it.Packet, What: "the claim's lines", Hash: h})
			continue
		default:
			return run, fmt.Errorf("%s on %s: %w", it, run.Model, err)
		}
		run.Claims++
		run.Results = append(run.Results, ClassifierResult{Item: it, Got: got})
	}
	return run, nil
}

// Confidence buckets a wrong or right value is counted in.
var confidenceBuckets = []string{"0-49", "50-79", "80-89", "90-100"}

func confidenceBucket(c int64) string {
	switch {
	case c >= 90:
		return "90-100"
	case c >= 80:
		return "80-89"
	case c >= 50:
		return "50-79"
	}
	return "0-49"
}

// Classifier is the classifier's score over a group of claims. Each Ratio is n
// of N; an invalid answer scores every value of its claim wrong.
type Classifier struct {
	Claims  int `json:"claims"`
	Invalid int `json:"invalid"`
	Reasked int `json:"reasked"`
	// Lines the answer covered, and those the truth has no line for.
	Lines     int `json:"lines"`
	Unmatched int `json:"unmatched"`

	Category    Ratio `json:"category"`
	ItemList    Ratio `json:"item_list"`
	Treatment   Ratio `json:"treatment_and_eye"`
	PackageRate Ratio `json:"package_rate"`
	// Listed is the lines the truth lists, scored on finding their list;
	// FalseItems the lines it doesn't list that got a list.
	Listed     Ratio `json:"listed_lines"`
	FalseItems int   `json:"false_items"`

	ListedGroup Ratio `json:"listed_group"`
	PreExisting Ratio `json:"pre_existing"`
	Accident    Ratio `json:"accident"`

	// Disagreements counts the model's differences from a code-side candidate
	// by kind, and Applied the lines where a code rule set the value.
	Disagreements map[string]int `json:"disagreements"`
	Applied       int            `json:"applied"`
	// Right and Wrong count line values by the confidence the line carried: a
	// line is wrong if any of its category, list, treatment or package rate is.
	Right map[string]int `json:"right_by_confidence"`
	Wrong map[string]int `json:"wrong_by_confidence"`
	// WrongSure counts wrong lines at confidence 90 or more: the values a
	// floor on confidence would let through. ConditionWrongSure counts the
	// claims whose condition has a wrong scored field (listed group,
	// pre-existing or accident) at a condition confidence of 90 or more.
	WrongSure          int `json:"wrong_at_90_or_more"`
	ConditionWrongSure int `json:"condition_wrong_at_90_or_more"`
}

func newClassifier() Classifier {
	c := Classifier{Disagreements: map[string]int{}, Right: map[string]int{}, Wrong: map[string]int{}}
	for _, b := range confidenceBuckets {
		c.Right[b], c.Wrong[b] = 0, 0
	}
	return c
}

func (c *Classifier) plus(o Classifier) {
	c.Claims += o.Claims
	c.Invalid += o.Invalid
	c.Reasked += o.Reasked
	c.Lines += o.Lines
	c.Unmatched += o.Unmatched
	for _, p := range []struct{ d, s *Ratio }{
		{&c.Category, &o.Category}, {&c.ItemList, &o.ItemList}, {&c.Treatment, &o.Treatment}, {&c.PackageRate, &o.PackageRate},
		{&c.Listed, &o.Listed}, {&c.ListedGroup, &o.ListedGroup}, {&c.PreExisting, &o.PreExisting}, {&c.Accident, &o.Accident},
	} {
		p.d.plus(*p.s)
	}
	c.FalseItems += o.FalseItems
	c.Applied += o.Applied
	c.WrongSure += o.WrongSure
	c.ConditionWrongSure += o.ConditionWrongSure
	for k, v := range o.Disagreements {
		c.Disagreements[k] += v
	}
	for _, b := range confidenceBuckets {
		c.Right[b] += o.Right[b]
		c.Wrong[b] += o.Wrong[b]
	}
}

// pairDraftLines matches each draft line to the truth line and engine fact that
// print it, by file, page and order on the page, as scoreNormalization does. A
// draft line the truth has no line for is absent from the map.
func pairDraftLines(d jobs.Draft, tr datagen.Truth) map[string]truthLinePair {
	byPage := map[string][]jobs.DraftLine{}
	for _, l := range d.Lines {
		k := pageKey(l.File, l.Page)
		byPage[k] = append(byPage[k], l)
	}
	out := map[string]truthLinePair{}
	for k, want := range pairTruthLines(tr) {
		for i, w := range want {
			if got := byPage[k]; i < len(got) {
				out[got[i].Label] = w
			}
		}
	}
	return out
}

// yesNo is the answer's spelling of a truth bool.
func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// scoreClassifier scores one claim's classification against its truth.
func scoreClassifier(r ClassifierResult) Classifier {
	s := newClassifier()
	s.Claims = 1
	tr := r.Item.Truth
	pairs := pairDraftLines(r.Item.Draft, tr)
	printed := PrintedFacts(tr)
	cond := tr.Engine.Facts.Condition

	if !r.Got.Valid {
		s.Invalid = 1
	}
	if len(r.Got.Attempts) > 1 {
		s.Reasked = 1
	}
	got := map[string]jobs.ClassifiedLine{}
	for _, l := range r.Got.Lines {
		got[l.Label] = l
	}
	for _, in := range r.Item.Job.Input.Lines {
		w, ok := pairs[in.Label]
		if !ok {
			s.Unmatched++
			continue
		}
		s.Lines++
		l, answered := got[in.Label]
		listed := w.fact.ItemList != ""
		rightCategory := answered && string(l.Category) == w.fact.Category
		rightList := answered && l.ItemList == w.fact.ItemList
		rightTreatment := answered && string(l.Treatment) == w.fact.Treatment.Kind && string(l.Eye) == w.fact.Treatment.Eye
		rightPackage := answered && l.PackageRate == w.fact.PackageRate
		s.Category.add(rightCategory)
		s.ItemList.add(rightList)
		s.Treatment.add(rightTreatment)
		s.PackageRate.add(rightPackage)
		if listed {
			s.Listed.add(rightList)
		} else if answered && l.ItemList != "" {
			s.FalseItems++
		}
		if !answered {
			continue
		}
		bucket := confidenceBucket(l.Confidence)
		if rightCategory && rightList && rightTreatment && rightPackage {
			s.Right[bucket]++
		} else {
			s.Wrong[bucket]++
			if l.Confidence >= 90 {
				s.WrongSure++
			}
		}
		if l.Applied != "" {
			s.Applied++
		}
	}
	for _, d := range r.Got.Disagreements {
		s.Disagreements[d.Kind]++
	}
	c := r.Got.Condition
	wrongCondition := false
	if printed.Fields[FactDiagnosis] {
		ok := r.Got.Valid && c.ListedGroup == cond.ListedGroup
		s.ListedGroup.add(ok)
		wrongCondition = wrongCondition || (r.Got.Valid && !ok)
	}
	if printed.Fields[FactHistory] {
		ok := r.Got.Valid && c.PreExisting == yesNo(cond.PreExisting)
		s.PreExisting.add(ok)
		wrongCondition = wrongCondition || (r.Got.Valid && !ok)
	}
	if printed.Fields[FactAccident] {
		ok := r.Got.Valid && c.Accident == yesNo(cond.Accident)
		s.Accident.add(ok)
		wrongCondition = wrongCondition || (r.Got.Valid && !ok)
	}
	// An invalid answer has no confidence to be sure with, so it isn't counted.
	if wrongCondition && c.Confidence >= 90 {
		s.ConditionWrongSure = 1
	}
	return s
}

// ClassifierVocabulary is the reference the classifier's request carries and
// its answers are checked against: the first rule pack's categories and
// clauses, and the lists of its wording.
func ClassifierVocabulary() (*jobs.Vocabulary, *rulepacks.Lists, error) {
	reg, err := rulepacks.Registry()
	if err != nil {
		return nil, nil, err
	}
	pack := reg.Packs()[0]
	ix, err := policy.ForWording(pack.Wording.UIN)
	if err != nil {
		return nil, nil, err
	}
	// The worker's own constructor, so the eval's requests are the workflow's.
	vocab, err := jobs.VocabularyFor(pack)
	if err != nil {
		return nil, nil, err
	}
	return vocab, ix.Lists(), nil
}

// classifyDrafts classifies each draft's claim and scores the answers per
// group (golden, seeded and all). Every group is present, so a group with no
// claim reads 0 of 0.
func classifyDrafts(ctx context.Context, client jobs.Caller, cfg llm.Config, drafts []PacketDraft, packets []Packet) (ClassifierRun, map[string]Classifier, error) {
	vocab, _, err := ClassifierVocabulary()
	if err != nil {
		return ClassifierRun{}, nil, err
	}
	items, err := ClassifierItems(drafts, packets, vocab)
	if err != nil {
		return ClassifierRun{}, nil, err
	}
	run, err := ClassifyAll(ctx, client, cfg, items)
	return run, ScoreClassifierRun(run, drafts), err
}

// ScoreClassifierRun scores a run's answers per group (golden, seeded and all), whoever made them:
// the single call's, or the agent loop's through LoopEval.Classifier. Every group is present, so a
// group with no claim reads 0 of 0.
func ScoreClassifierRun(run ClassifierRun, drafts []PacketDraft) map[string]Classifier {
	groups := map[string]string{}
	for _, d := range drafts {
		groups[d.Packet] = d.Group
	}
	out := map[string]Classifier{}
	for _, g := range []string{GroupGolden, GroupSeeded, GroupAll} {
		out[g] = newClassifier()
	}
	for _, r := range run.Results {
		s := scoreClassifier(r)
		for _, g := range []string{groups[r.Item.Packet], GroupAll} {
			// A set outside the dev half, such as the adversarial one, has a group of its own.
			cur, ok := out[g]
			if !ok {
				cur = newClassifier()
			}
			cur.plus(s)
			out[g] = cur
		}
	}
	return out
}
