//go:build live

// The classifier's record and live runs call Gemini with GEMINI_API_KEY. They
// build only with -tags live, never run in CI, and run through
// `go run ./cmd/dev record-classifier`, which passes the key from .env without
// printing it and refuses while the app's worker runs.

package extraction

import (
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// TestRecordLineClassifier records the line classifier on the dev half's 57
// claims, calling Gemini only for requests without a cassette. The client's
// limiter keeps it under the free tier's limits from models.yaml and counts
// the day in out/llm-usage.json; the run stops at the day's limit and the next
// run continues where it stopped. A recording is followed by a change to
// pendingLineClassifier and a fresh report, never the other way round.
func TestRecordLineClassifier(t *testing.T) {
	client, cfg := liveClient(t, llm.ModeRecord)
	items, _ := devClassifierItems(t)
	start := time.Now()
	run, err := ClassifyAll(t.Context(), client, cfg, items)
	logClassifierRun(t, run)
	remain := len(items) - run.Claims + len(run.Misses)
	if err != nil {
		t.Logf("stopped after %d of %d claims: %v", run.Claims, len(items), err)
	}
	t.Logf("%d of %d claims remain to record, %s; run go run ./cmd/dev record-classifier again after the quota resets at midnight Pacific",
		remain, len(items), time.Since(start).Round(time.Second))
}

// TestLiveLineClassifier classifies the first CLASSIFIER_CLAIMS dev-half claims
// (5 by default) live, writing nothing, and logs every wrong value: the loop
// for iterating on the prompt before a recording. A prompt edit after the
// recording re-records all 57 claims, so this comes first.
func TestLiveLineClassifier(t *testing.T) {
	client, cfg := liveClient(t, llm.ModeLive)
	items, _ := devClassifierItems(t)
	n := 5
	if v := os.Getenv("CLASSIFIER_CLAIMS"); v != "" {
		var err error
		if n, err = strconv.Atoi(v); err != nil || n < 1 {
			t.Fatalf("CLASSIFIER_CLAIMS=%q isn't a positive number", v)
		}
	}
	items = items[:min(n, len(items))]
	run, err := ClassifyAll(t.Context(), client, cfg, items)
	logClassifierRun(t, run)
	if err != nil {
		t.Fatal(err)
	}
}

// logClassifierRun logs a run's scores against the truth, as the eval reports
// them, and each wrong line with the confidence it carried.
func logClassifierRun(t *testing.T, run ClassifierRun) {
	t.Helper()
	total := newClassifier()
	for _, r := range run.Results {
		s := scoreClassifier(r)
		total.plus(s)
		if !r.Got.Valid {
			t.Logf("%s: invalid after %d requests: %v", r.Item, len(r.Got.Attempts), r.Got.Errors)
			continue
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
	}
	t.Logf("%s: %d claims answered (%d invalid), %d missed; category %d of %d, item list %d of %d, treatment %d of %d, package rate %d of %d; "+
		"listed group %d of %d, pre-existing %d of %d, accident %d of %d; %d false items, %d wrong at 90 or more, %d re-asks; disagreements %v",
		run.Model, total.Claims, total.Invalid, len(run.Misses),
		total.Category.N, total.Category.Of, total.ItemList.N, total.ItemList.Of, total.Treatment.N, total.Treatment.Of, total.PackageRate.N, total.PackageRate.Of,
		total.ListedGroup.N, total.ListedGroup.Of, total.PreExisting.N, total.PreExisting.Of, total.Accident.N, total.Accident.Of,
		total.FalseItems, total.WrongSure, total.Reasked, total.Disagreements)
}
