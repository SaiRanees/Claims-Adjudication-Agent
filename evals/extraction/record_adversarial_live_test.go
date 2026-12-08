//go:build live

// The adversarial set's record run calls Gemini with GEMINI_API_KEY. It builds
// only with -tags live, never runs in CI, and runs through
// `go run ./cmd/dev record-adversarial`, which refuses a dirty tree and a
// running worker.

package extraction

import (
	"testing"
	"time"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// TestRecordAdversarial records the set's 15 dev packets in both agent modes
// into AdversarialCassetteDir, calling only for requests without a cassette.
// It runs RunAdversarial, as the scorer does, so it asks for exactly what a
// replay will. The day's limit, or a 429, stops it cleanly; the next run
// replays what is recorded and asks for the rest. Nothing is tuned on this
// set, and no test-half packet is prepared, so none reaches a model.
func TestRecordAdversarial(t *testing.T) {
	tally := &callTally{t: t}
	log := &CallLog{}
	client, cfg := liveClientFor(t, llm.ModeRecord, AdversarialCassetteDir, func(r llm.CallRecord) {
		tally.observe(r)
		log.Observe(r)
	})
	tally.cfg = &cfg
	pdfium, err := documents.NewPDFium(documents.DefaultPDFiumConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pdfium.Close() }()
	packets, err := PrepareAdversarial(t.Context(), pdfium)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	run, err := RunAdversarial(t.Context(), client, cfg, log, packets)
	logClassifierRun(t, run.Result.ClassifierRun)
	logLoopRuns(t, run.Loops)
	for _, m := range run.Result.Metrics.Misses {
		t.Logf("%s: missed at %s (%.12s)", m.Packet, m.What, m.Hash)
	}
	tally.log()
	t.Logf("%d of %d claims have a draft, %d a single call, %d a loop; %s",
		len(run.Result.Drafts), len(packets), len(run.Result.ClassifierRun.Results), len(run.Loops.Results), time.Since(start).Round(time.Second))
	switch {
	case err == nil:
	case StopErr(err):
		t.Logf("stopped: %v; commit the cassettes, then run go run ./cmd/dev record-adversarial again after the quota resets at midnight Pacific", err)
	default:
		t.Fatal(err)
	}
}
