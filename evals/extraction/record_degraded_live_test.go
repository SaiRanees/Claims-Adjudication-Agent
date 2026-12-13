//go:build live

// The degraded set's record run calls Gemini with GEMINI_API_KEY. It builds only with -tags live,
// never runs in CI, and runs through `go run ./cmd/dev record-degraded`, which refuses a dirty
// tree and a running worker.

package extraction

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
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
	logSecondPasses(t, run.Result)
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

// secondPassOutput reads the recorded answer of one request of a job, or "" when there is no
// cassette (a request that stopped short of one).
func secondPassOutput(t *testing.T, job, hash string) (string, bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(DegradedCassetteDir, job, hash+".json"))
	if err != nil {
		return "", false
	}
	var c llm.Cassette
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatalf("%s/%s: %v", job, hash, err)
	}
	return c.Output, true
}

// logSecondPasses says, for every bill and discharge summary that was read twice, what the second
// pass found (field names only) and whether the two raw answers were byte for byte the same. ADR
// 0028 needs both: two answers can differ in their bytes and agree as the code reads them, and
// whether two passes of one request can differ at all is what the first live packet is for.
func logSecondPasses(t *testing.T, res Result) {
	t.Helper()
	pairs, identical, agreed, differ := 0, 0, 0, 0
	report := func(job, what string, attempts []jobs.Attempt, sp *jobs.SecondPass) {
		if sp == nil {
			return
		}
		for _, r := range sp.Ranges {
			switch {
			case r.Unconfirmed != "":
				differ++
				t.Logf("second pass %s pages %d-%d: UNCONFIRMED (%s)", what, r.First, r.Last, r.Unconfirmed)
			case len(r.Differences) > 0:
				differ++
				t.Logf("second pass %s pages %d-%d: DIFFERS in %v", what, r.First, r.Last, r.Differences)
			default:
				agreed++
				t.Logf("second pass %s pages %d-%d: agrees as the code reads it", what, r.First, r.Last)
			}
		}
		for _, second := range attempts {
			if second.Sample != jobs.SecondSample || second.Outcome != "ok" {
				continue
			}
			i := slices.IndexFunc(attempts, func(a jobs.Attempt) bool {
				return a.Sample == 0 && a.Kind == second.Kind && a.First == second.First && a.Last == second.Last && a.Outcome == "ok"
			})
			if i < 0 {
				continue
			}
			a, okA := secondPassOutput(t, job, attempts[i].Hash)
			b, okB := secondPassOutput(t, job, second.Hash)
			if !okA || !okB {
				continue
			}
			pairs++
			same := a == b
			if same {
				identical++
			}
			t.Logf("second pass %s pages %d-%d: the two raw answers are byte-identical: %v", what, second.First, second.Last, same)
		}
	}
	for _, r := range res.Runs[:min(1, len(res.Runs))] {
		for _, b := range r.Results {
			report(jobs.JobLineItems, b.Bill.String(), b.Got.Attempts, b.Got.SecondPass)
		}
	}
	for _, f := range res.FactsRun.Results {
		report(jobs.JobClaimFacts, f.Item.Packet+" summary", f.Got.Attempts, f.Got.SecondPass)
	}
	t.Logf("second pass: %d ranges agree, %d differ or are unconfirmed; %d pairs of answers compared, %d byte-identical", agreed, differ, pairs, identical)
}
