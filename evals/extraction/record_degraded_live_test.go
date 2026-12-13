//go:build live

// The degraded set's record run calls Gemini with GEMINI_API_KEY. It builds only with -tags live,
// never runs in CI, and runs through `go run ./cmd/dev record-degraded`, which refuses a dirty
// tree and a running worker.

package extraction

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// DegradedPacketsVar names the dev-half packets to record, comma separated: the first live
// packet before the whole set. Unset, the whole dev half is recorded.
const DegradedPacketsVar = "DEGRADED_PACKETS"

// TestRecordDegraded records the set's dev packets in both agent modes into DegradedCassetteDir,
// calling only for requests without a cassette. It runs RunDegraded, as the scorer does, so it
// asks for exactly what a replay will. The day's limit, or a 429, stops it cleanly; the next run
// replays what is recorded and asks for the rest. No test-half packet is prepared, so none
// reaches a model.
func TestRecordDegraded(t *testing.T) {
	entries, err := DegradedDev()
	if err != nil {
		t.Fatal(err)
	}
	if named := os.Getenv(DegradedPacketsVar); named != "" {
		want := strings.Split(named, ",")
		for _, w := range want {
			if !slices.ContainsFunc(entries, func(e DegradedEntry) bool { return e.Scenario == w }) {
				t.Fatalf("%s isn't in the degraded set's dev half", w)
			}
		}
		entries = slices.DeleteFunc(entries, func(e DegradedEntry) bool { return !slices.Contains(want, e.Scenario) })
	}
	tally := &callTally{t: t}
	log := &CallLog{}
	client, cfg := liveClientFor(t, llm.ModeRecord, DegradedCassetteDir, func(r llm.CallRecord) {
		tally.observe(r)
		log.Observe(r)
	})
	tally.cfg = &cfg
	pdfium, err := documents.NewPDFium(documents.DefaultPDFiumConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pdfium.Close() }()
	packets, err := PrepareDegraded(t.Context(), pdfium, entries)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	run, err := RunDegraded(t.Context(), client, cfg, log, packets)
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
		t.Logf("stopped: %v; commit the cassettes, then run go run ./cmd/dev record-degraded again after the quota resets at midnight Pacific", err)
	default:
		t.Fatal(err)
	}
}
