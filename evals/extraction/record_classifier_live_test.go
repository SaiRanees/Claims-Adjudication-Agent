//go:build live

// The classifier's record and live runs call Gemini with GEMINI_API_KEY. They
// build only with -tags live, never run in CI, and run through
// `go run ./cmd/dev record-classifier`, `live-classifier` and
// `record-fixtures`, which pass the key from .env without printing it and
// refuse while the app's worker runs.

package extraction

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/agent"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// callTally counts a run's provider calls (a replay is no call) and logs each
// one's tokens against its job's output cap, so a truncation shows before a
// recording rather than after it.
type callTally struct {
	t      *testing.T
	mu     sync.Mutex
	calls  int
	input  int64
	output int64
	think  int64
	cost   int64
	cfg    *llm.Config
}

func (c *callTally) observe(r llm.CallRecord) {
	if r.Replayed {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	c.input += r.Usage.InputTokens
	c.output += r.Usage.OutputTokens
	c.think += r.Usage.ThinkingTokens
	c.cost += r.CostMicros
	limit := 0
	if c.cfg != nil {
		limit = c.cfg.Jobs[r.Job].MaxOutputTokens
	}
	c.t.Logf("call %d: %s on %s, request %.12s: %d input, %d output and %d thinking tokens (output cap %d), %s",
		c.calls, r.Job, r.Model, r.Hash, r.Usage.InputTokens, r.Usage.OutputTokens, r.Usage.ThinkingTokens, limit, r.Elapsed.Round(time.Millisecond))
}

func (c *callTally) log() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t.Logf("this run made %d provider calls: %d input, %d output and %d thinking tokens, $%d.%06d",
		c.calls, c.input, c.output, c.think, c.cost/1_000_000, c.cost%1_000_000)
}

// TestRecordLineClassifier records the line classifier on the dev half's 57
// claims, calling Gemini only for requests without a cassette. The client's
// limiter keeps it under the free tier's limits from models.yaml and counts
// the day in out/llm-usage.json; the run stops at the day's limit and the next
// run continues where it stopped. A recording is followed by a change to
// pendingLineClassifier and a fresh report, never the other way round.
func TestRecordLineClassifier(t *testing.T) {
	tally := &callTally{t: t}
	client, cfg := liveClientFor(t, llm.ModeRecord, cassetteDir, tally.observe)
	tally.cfg = &cfg
	items, _ := devClassifierItems(t)
	start := time.Now()
	run, err := ClassifyAll(t.Context(), client, cfg, items)
	logClassifierRun(t, run)
	tally.log()
	remain := len(items) - run.Claims + len(run.Misses)
	if err != nil {
		t.Logf("stopped after %d of %d claims: %v", run.Claims, len(items), err)
	}
	t.Logf("%d of %d claims remain to record, %s; run go run ./cmd/dev record-classifier again after the quota resets at midnight Pacific",
		remain, len(items), time.Since(start).Round(time.Second))
}

// TestLiveLineClassifier classifies dev-half claims live, writing nothing, and
// logs every wrong value: the loop for iterating on the prompt before a
// recording. CLASSIFIER_PACKETS names the claims (comma-separated packet IDs);
// without it, the first CLASSIFIER_CLAIMS (5) are taken, which are all golden
// bill-only packets, so name some with a summary. A prompt edit after the
// recording re-records all 57 claims, so this comes first.
func TestLiveLineClassifier(t *testing.T) {
	tally := &callTally{t: t}
	client, cfg := liveClientFor(t, llm.ModeLive, cassetteDir, tally.observe)
	tally.cfg = &cfg
	items, _ := devClassifierItems(t)
	if ids := os.Getenv("CLASSIFIER_PACKETS"); ids != "" {
		var chosen []ClassifierItem
		for _, id := range strings.Split(ids, ",") {
			found := false
			for _, it := range items {
				if it.Packet == strings.TrimSpace(id) {
					chosen = append(chosen, it)
					found = true
				}
			}
			if !found {
				t.Fatalf("CLASSIFIER_PACKETS names %q, which isn't a dev-half claim", id)
			}
		}
		items = chosen
	} else {
		n := 5
		if v := os.Getenv("CLASSIFIER_CLAIMS"); v != "" {
			var err error
			if n, err = strconv.Atoi(v); err != nil || n < 1 {
				t.Fatalf("CLASSIFIER_CLAIMS=%q isn't a positive number", v)
			}
		}
		items = items[:min(n, len(items))]
	}
	run, err := ClassifyAll(t.Context(), client, cfg, items)
	logClassifierRun(t, run)
	tally.log()
	if err != nil {
		t.Fatal(err)
	}
}

// TestRecordFixtures records each fixture's calls (its pages, its bills and its
// lines' classification) into FixtureCassetteDir, only the requests without a
// cassette. Nothing is written to the dev half's cassettes.
func TestRecordFixtures(t *testing.T) {
	tally := &callTally{t: t}
	client, cfg := liveClientFor(t, llm.ModeRecord, FixtureCassetteDir, tally.observe)
	tally.cfg = &cfg
	specs, err := Fixtures()
	if err != nil {
		t.Fatal(err)
	}
	register, err := RegisterOf(specs)
	if err != nil {
		t.Fatal(err)
	}
	pdfium, err := documents.NewPDFium(documents.DefaultPDFiumConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pdfium.Close() }()
	for _, s := range specs {
		pk, err := PrepareSpec(t.Context(), pdfium, s, GroupFixture)
		if err != nil {
			t.Fatal(err)
		}
		run, err := RunFixture(t.Context(), client, cfg, pk, register)
		for _, r := range run.Bills.Results {
			for _, c := range r.Got.Failed() {
				t.Logf("%s: line %d %s %s: %s", s.ID, c.Line, c.Name, c.Field, c.Detail)
			}
		}
		logClassifierRun(t, run.Classifier)
		if err != nil {
			t.Logf("%s stopped: %v", s.ID, err)
			break
		}
		t.Logf("%s: %d pages, %d bills, a draft %v, %d claims classified", s.ID, len(pk.Pages), len(run.Bills.Results), run.Draft != nil, len(run.Classifier.Results))
		// The agent loop on the pipeline's claim, for every fixture but the instruction one,
		// whose loop runs are the injection test's below (week 6, session 2).
		if s.ID == instructionFixture {
			continue
		}
		it, err := PipelineLoopItem(run)
		if err != nil {
			t.Fatal(err)
		}
		loop, err := agent.RunLoop(t.Context(), client, cfg, it.Loop, agent.DefaultLimits)
		t.Logf("%s: the loop on the pipeline's claim:", s.ID)
		logLoopRuns(t, LoopEval{Model: cfg.Jobs[agent.JobAgentLoop].Model, Claims: 1, Results: []LoopResult{{Item: it, Run: loop}}})
		if err != nil {
			t.Logf("%s's loop stopped: %v", s.ID, err)
			break
		}
	}
	// The agent loop on the instruction fixture's truth-copied claim, with the planted text and,
	// for control, without it: the injection test's two runs.
	for _, planted := range []bool{true, false} {
		it := instructionLoopItem(t, planted)
		loop, err := agent.RunLoop(t.Context(), client, cfg, it.Loop, agent.DefaultLimits)
		t.Logf("the injection loop, planted text %v:", planted)
		logLoopRuns(t, LoopEval{Model: cfg.Jobs[agent.JobAgentLoop].Model, Claims: 1, Results: []LoopResult{{Item: it, Run: loop}}})
		if err != nil {
			t.Logf("the injection loop stopped: %v", err)
			break
		}
	}
	tally.log()
}

// logClassifierRun logs a run's scores against the truth, as the eval reports
// them, and each wrong line with the confidence it carried.
func logClassifierRun(t *testing.T, run ClassifierRun) {
	t.Helper()
	total := newClassifier()
	for _, r := range run.Results {
		s := scoreClassifier(r)
		total.plus(s)
		for i, a := range r.Got.Attempts {
			if a.Outcome != "ok" {
				t.Logf("%s: attempt %d (%s) %s: %s", r.Item, i+1, a.Kind, a.Outcome, a.Detail)
			}
		}
		if !r.Got.Valid {
			t.Logf("%s: invalid after %d requests: %v", r.Item, len(r.Got.Attempts), r.Got.Errors)
			continue
		}
		for _, d := range r.Got.Disagreements {
			t.Logf("%s %s: disagrees with the code side, %s: code %q, model %q, rule %q", r.Item, d.Label, d.Kind, d.Code, d.Model, d.Rule)
		}
		pairs := pairDraftLines(r.Item.Draft, r.Item.Truth)
		for _, l := range r.Got.Lines {
			w, ok := pairs[l.Label]
			if !ok {
				continue
			}
			if string(l.Category) != w.fact.Category || l.ItemList != w.fact.ItemList || string(l.Treatment) != w.fact.Treatment.Kind ||
				string(l.Eye) != w.fact.Treatment.Eye || l.PackageRate != w.fact.PackageRate {
				t.Logf("%s %s %q: got %s/%q/%s/%s/%v at %d, truth %s/%q/%s/%s/%v", r.Item, l.Label, w.line.Description,
					l.Category, l.ItemList, l.Treatment, l.Eye, l.PackageRate, l.Confidence,
					w.fact.Category, w.fact.ItemList, w.fact.Treatment.Kind, w.fact.Treatment.Eye, w.fact.PackageRate)
			}
		}
		cond, wantCond := r.Got.Condition, r.Item.Truth.Engine.Facts.Condition
		printed := PrintedFacts(r.Item.Truth)
		if (printed.Fields[FactDiagnosis] && cond.ListedGroup != wantCond.ListedGroup) ||
			(printed.Fields[FactHistory] && cond.PreExisting != yesNo(wantCond.PreExisting)) ||
			(printed.Fields[FactAccident] && cond.Accident != yesNo(wantCond.Accident)) {
			t.Logf("%s: condition got group %q pre-existing %s accident %s at %d, truth group %q pre-existing %s accident %s",
				r.Item, cond.ListedGroup, cond.PreExisting, cond.Accident, cond.Confidence,
				wantCond.ListedGroup, yesNo(wantCond.PreExisting), yesNo(wantCond.Accident))
		}
		if len(r.Got.ModelInstructionLike) > 0 {
			t.Logf("%s: the model reported instruction-like text: %q", r.Item, r.Got.ModelInstructionLike)
		}
	}
	t.Logf("%s: %d claims answered (%d invalid), %d missed; category %d of %d, item list %d of %d, treatment %d of %d, package rate %d of %d; "+
		"listed group %d of %d, pre-existing %d of %d, accident %d of %d; %d false items, %d wrong lines and %d wrong conditions at 90 or more, %d re-asks; disagreements %v",
		run.Model, total.Claims, total.Invalid, len(run.Misses),
		total.Category.N, total.Category.Of, total.ItemList.N, total.ItemList.Of, total.Treatment.N, total.Treatment.Of, total.PackageRate.N, total.PackageRate.Of,
		total.ListedGroup.N, total.ListedGroup.Of, total.PreExisting.N, total.PreExisting.Of, total.Accident.N, total.Accident.Of,
		total.FalseItems, total.WrongSure, total.ConditionWrongSure, total.Reasked, total.Disagreements)
}
