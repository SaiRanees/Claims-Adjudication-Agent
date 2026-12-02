//go:build live

// The record run calls Gemini with GEMINI_API_KEY. It builds only with
// -tags live, never runs in CI, and runs through
// `go run ./cmd/dev record-pages`, which passes the key from .env without
// printing it.

package extraction

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm/gemini"
)

// unavailableRetries is how many times a page is asked again after a 503,
// with a growing wait, before the run moves on and leaves it for next time.
const unavailableRetries = 3

// TestRecordClassification records page classification on the dev half,
// calling Gemini only for pages without a cassette. The client's limiter
// keeps it under the free tier's limits from models.yaml and counts the
// day's requests in out/llm-usage.json. At the day's limit, or a 429, it
// stops cleanly and reports how many pages remain; every cassette written
// stays, and the next run continues from there. Only dev-half packets are
// ever prepared, so no test-half page reaches the model.
func TestRecordClassification(t *testing.T) {
	key := os.Getenv("GEMINI_API_KEY")
	if key == "" {
		t.Fatal("GEMINI_API_KEY isn't set; run go run ./cmd/dev record-pages")
	}
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	lim, err := llm.NewLimiter(cfg.Limits(), filepath.Join("..", "..", "out", "llm-usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := gemini.New(context.Background(), key, gemini.Options{})
	if err != nil {
		t.Fatal(err)
	}
	client, err := llm.NewClient(llm.Options{
		Mode: llm.ModeRecord, Provider: p, Limiter: lim, Config: cfg,
		Cassettes: llm.NewCassetteStore(cassetteDir),
	})
	if err != nil {
		t.Fatal(err)
	}
	packets := preparedDevHalf(t)
	total := 0
	for _, pk := range packets {
		total += len(pk.Pages)
	}
	answered, failed, skipped := 0, 0, 0
	start := time.Now()
	for _, pk := range packets {
		for _, in := range pk.Pages {
			for attempt := 0; ; attempt++ {
				_, err := jobs.Classify(t.Context(), client, cfg, in)
				switch {
				case err == nil:
					answered++
				case errors.Is(err, llm.ErrDailyLimit), errors.Is(err, llm.ErrRateLimited):
					t.Logf("stopped at %s %s: %v", pk.ID, in.ID, err)
					t.Logf("%d of %d dev-half pages answered (%d of them failed answers), %d left after 503s; "+
						"%d remain: run go run ./cmd/dev record-pages again after the quota resets at midnight Pacific",
						answered, total, failed, skipped, total-answered)
					return
				case errors.Is(err, llm.ErrUnavailable) && attempt < unavailableRetries:
					wait := time.Duration(attempt+1) * 20 * time.Second
					t.Logf("%s %s: %v; asking again in %s", pk.ID, in.ID, err, wait)
					select {
					case <-time.After(wait):
					case <-t.Context().Done():
						t.Fatal(t.Context().Err())
					}
					continue
				case errors.Is(err, llm.ErrUnavailable):
					skipped++
					t.Logf("%s %s: still unavailable; left for the next run", pk.ID, in.ID)
				default:
					// A stop or output that doesn't fit the schema: the
					// cassette is written, and the answer counts as failed,
					// as the replay will count it.
					answered++
					failed++
					t.Logf("%s %s: %v", pk.ID, in.ID, err)
				}
				break
			}
		}
		t.Logf("%s done: %d of %d pages answered, %s", pk.ID, answered, total, time.Since(start).Round(time.Second))
	}
	t.Logf("%d of %d dev-half pages answered (%d of them failed answers); %d remain", answered, total, failed, total-answered)
}

// liveClient is a client in a live or record mode, sharing the day's
// count in out/llm-usage.json with every other run on this machine.
func liveClient(t *testing.T, mode llm.Mode) (*llm.Client, llm.Config) {
	t.Helper()
	return liveClientFor(t, mode, cassetteDir, nil)
}

// liveClientFor is liveClient with its cassette directory (used in record
// mode only) and an observer of every answered call.
func liveClientFor(t *testing.T, mode llm.Mode, dir string, observe func(llm.CallRecord)) (*llm.Client, llm.Config) {
	t.Helper()
	key := os.Getenv("GEMINI_API_KEY")
	if key == "" {
		t.Fatal("GEMINI_API_KEY isn't set; run go run ./cmd/dev record-lines")
	}
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	lim, err := llm.NewLimiter(cfg.Limits(), filepath.Join("..", "..", "out", "llm-usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := gemini.New(context.Background(), key, gemini.Options{})
	if err != nil {
		t.Fatal(err)
	}
	o := llm.Options{Mode: mode, Provider: p, Limiter: lim, Config: cfg, Observe: observe}
	if mode == llm.ModeRecord {
		o.Cassettes = llm.NewCassetteStore(dir)
	}
	client, err := llm.NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	return client, cfg
}

// TestLiveLineItems extracts the bills of the first LINE_ITEMS_PACKETS
// dev-half packets (5 by default) live, writing nothing, and logs every
// failed check: the loop for iterating on the prompt before a recording.
// LINE_ITEMS_MODEL runs one of the job's compare variants instead.
func TestLiveLineItems(t *testing.T) {
	client, cfg := liveClient(t, llm.ModeLive)
	if m := os.Getenv("LINE_ITEMS_MODEL"); m != "" {
		var err error
		if cfg, err = cfg.WithVariant(jobs.JobLineItems, m); err != nil {
			t.Fatal(err)
		}
	}
	n := 5
	if s := os.Getenv("LINE_ITEMS_PACKETS"); s != "" {
		var err error
		if n, err = strconv.Atoi(s); err != nil {
			t.Fatal(err)
		}
	}
	var bills []Bill
	seen := map[string]bool{}
	for _, b := range devBills(t) {
		if !seen[b.Packet] && len(seen) == n {
			break
		}
		seen[b.Packet] = true
		bills = append(bills, b)
	}
	run, err := ExtractBills(t.Context(), client, cfg, bills)
	if err != nil {
		t.Fatal(err)
	}
	logRun(t, run)
	for _, r := range run.Results {
		for _, c := range r.Got.Failed() {
			t.Logf("%s: line %d %s %s: %s", r.Bill, c.Line, c.Name, c.Field, c.Detail)
		}
	}
}

// TestRecordLineItems records line-item extraction on the dev half: the
// job's own model on every bill, then each compare variant on the first
// CompareBills, calling Gemini only for requests without a cassette. A
// model's daily limit, or a 429, ends that model's part of the run and
// reports how many of its bills remain; the next run continues. Only
// dev-half packets are prepared, so no test-half page reaches a model.
func TestRecordLineItems(t *testing.T) {
	client, cfg := liveClient(t, llm.ModeRecord)
	bills := devBills(t)
	record := func(cfg llm.Config, bills []Bill) {
		model := cfg.Jobs[jobs.JobLineItems].Model
		start := time.Now()
		run, err := ExtractBills(t.Context(), client, cfg, bills)
		logRun(t, run)
		remain := len(bills) - run.Bills + len(run.Misses)
		if err != nil {
			t.Logf("%s stopped after %d of %d bills: %v", model, run.Bills, len(bills), err)
		}
		t.Logf("%s: %d of %d bills remain to record, %s; run go run ./cmd/dev record-lines again after the quota resets at midnight Pacific",
			model, remain, len(bills), time.Since(start).Round(time.Second))
	}
	record(cfg, bills)
	for _, v := range cfg.Compare[jobs.JobLineItems] {
		vc, err := cfg.WithVariant(jobs.JobLineItems, v.Model)
		if err != nil {
			t.Fatal(err)
		}
		record(vc, bills[:CompareBills])
	}
}

// TestLiveClaimFacts reads the discharge summaries of the first
// FACTS_PACKETS dev-half packets that have one (5 by default) live, writing
// nothing, and logs each wrong field and every failed check: the loop for
// iterating on the prompt before a recording.
func TestLiveClaimFacts(t *testing.T) {
	client, cfg := liveClient(t, llm.ModeLive)
	n := 5
	if s := os.Getenv("FACTS_PACKETS"); s != "" {
		var err error
		if n, err = strconv.Atoi(s); err != nil {
			t.Fatal(err)
		}
	}
	items := devFactsItems(t)
	run, err := ExtractAllFacts(t.Context(), client, cfg, items[:min(n, len(items))])
	if err != nil {
		t.Logf("stopped: %v", err)
	}
	logFactsRun(t, run)
}

// TestRecordClaimFacts records the claim-facts job on the dev half, calling
// Gemini only for requests without a cassette. The day's limit, or a 429,
// stops it cleanly and reports how many discharge summaries remain; the next
// run continues. Only dev-half packets are prepared, so no test-half page
// reaches the model.
func TestRecordClaimFacts(t *testing.T) {
	client, cfg := liveClient(t, llm.ModeRecord)
	items := devFactsItems(t)
	start := time.Now()
	run, err := ExtractAllFacts(t.Context(), client, cfg, items)
	logFactsRun(t, run)
	remain := len(items) - run.Summaries + len(run.Misses)
	if err != nil {
		t.Logf("stopped after %d of %d discharge summaries: %v", run.Summaries, len(items), err)
	}
	t.Logf("%d of %d discharge summaries remain to record, %s; run go run ./cmd/dev record-facts again after the quota resets at midnight Pacific",
		remain, len(items), time.Since(start).Round(time.Second))
}

// logFactsRun logs a run's scores against the truth, as the eval reports them.
func logFactsRun(t *testing.T, run FactsRun) {
	t.Helper()
	total := newFacts()
	for _, r := range run.Results {
		s := scoreFacts(r)
		total.plus(s)
		for f, rt := range s.Fields {
			if rt.N != rt.Of {
				t.Logf("%s: %s is wrong", r.Item, f)
			}
		}
		for _, c := range r.Got.Failed() {
			t.Logf("%s: row %d %s %s: %s", r.Item, c.Line, c.Name, c.Field, c.Detail)
		}
	}
	exact, printed := 0, 0
	for _, r := range total.Fields {
		exact += r.N
		printed += r.Of
	}
	t.Logf("%s: %d discharge summaries answered (%d failed), %d missed; fields exact %d of %d, %d silent errors; %d re-asks",
		run.Model, total.Summaries, total.Failed, len(run.Misses), exact, printed, total.SilentErrors, total.SchemaReasks)
}

// logRun logs a run's scores against the truth, as the eval reports them.
func logRun(t *testing.T, run LineRun) {
	t.Helper()
	var l Lines
	for _, r := range run.Results {
		l.plus(scoreBill(r))
	}
	t.Logf("%s: %d bills answered (%d failed), %d missed; recall %s, precision %s, adding up %s; %d re-asks, %d re-extractions, %d splits",
		run.Model, l.Bills, l.Failed, len(run.Misses), pct(l.Recall), pct(l.Precision), pct(l.AddUp),
		l.SchemaReasks, l.Reextractions, l.RangeSplits)
}
