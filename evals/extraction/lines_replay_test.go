package extraction

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// compareBills is how many dev-half bills, the first in devBills order,
// each compare variant in models.yaml is recorded on.
const compareBills = 10

// pendingLineItems is how many dev-half bills have no complete recording
// yet for each model, because the free tier's daily limit stopped the
// record run: the job's own model on every dev-half bill, each compare
// variant on the first compareBills. The replay test needs exactly these
// misses: more means a request's hash moved, fewer that this is out of
// date. Each reaches 0 when its recording is complete (go run ./cmd/dev
// record-lines).
var pendingLineItems = map[string]int{
	"gemini-3.5-flash-lite": 0,
	// 2 failed on 28 November: unavailable, with 503 "high demand" logged.
	"gemini-4-hydrogen": 2,
}

// devBill is one dev-half bill to extract, as the pipeline finds it.
type devBill struct {
	packet string
	in     jobs.BillInput
	// truth is the bill as printed; found is false when grouping made a
	// part the truth has no bill for.
	truth datagen.TruthBill
	found bool
}

func (b devBill) String() string {
	return fmt.Sprintf("%s %s pages %d to %d", b.packet, b.in.Part.File, b.in.Part.FirstPage, b.in.Part.LastPage)
}

var (
	billsOnce sync.Once
	billsList []devBill
	billsErr  error
)

// devBills finds every dev-half bill the way the pipeline will: each
// page's classification replayed, the pages grouped into parts, and the
// parts typed as bills taken in claim order. It needs every dev-half page
// classified (pendingClassification is 0).
func devBills(t *testing.T) []devBill {
	t.Helper()
	// Prepared outside the Once: its t.Fatal must not leave the Once done
	// with an empty list and no error.
	packets := preparedDevHalf(t)
	billsOnce.Do(func() { billsList, billsErr = findDevBills(t, packets) })
	if billsErr != nil {
		t.Fatal(billsErr)
	}
	return billsList
}

func findDevBills(t *testing.T, packets []devPacket) ([]devBill, error) {
	cfg, err := llm.DefaultConfig()
	if err != nil {
		return nil, err
	}
	client, err := llm.NewClient(llm.Options{Mode: llm.ModeReplay, Cassettes: llm.NewCassetteStore(cassetteDir), Config: cfg})
	if err != nil {
		return nil, err
	}
	var out []devBill
	for _, pk := range packets {
		var classified []jobs.ClassifiedPage
		for _, in := range pk.pages {
			c, err := jobs.Classify(t.Context(), client, cfg, in)
			if err != nil {
				return nil, fmt.Errorf("%s %s: %w", pk.id, in.ID, err)
			}
			classified = append(classified, c)
		}
		parts, err := jobs.Group(classified)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", pk.id, err)
		}
		ins, err := billInputs(pk, parts)
		if err != nil {
			return nil, err
		}
		for _, in := range ins {
			tb, found := truthBill(pk.truth, in.Part)
			out = append(out, devBill{packet: pk.id, in: in, truth: tb, found: found})
		}
	}
	return out, nil
}

// lineRun is what extracting a set of bills through one model gave.
type lineRun struct {
	model    string
	bills    int
	missed   int // bills stopped by a cassette miss
	failed   int // bills whose step failed (ErrExtractionFailed)
	hashes   map[string]bool
	answered map[string]bool // hashes with an answer, from a cassette or the model
	results  []billResult
}

type billResult struct {
	bill devBill
	got  jobs.ExtractedBill
}

// stopErr is a client error that ends a run rather than a bill: in record
// mode, the day's limit or a 429.
func stopErr(err error) bool {
	return errors.Is(err, llm.ErrDailyLimit) || errors.Is(err, llm.ErrRateLimited)
}

// extractBills extracts each bill through client with cfg. A cassette miss
// counts the bill as missed and moves on; an unavailable provider too, in
// record mode, for the next run. A daily limit or a 429 stops the run and
// is returned.
func extractBills(t *testing.T, client *llm.Client, cfg llm.Config, bills []devBill) (lineRun, error) {
	t.Helper()
	run := lineRun{model: cfg.Jobs[jobs.JobLineItems].Model, hashes: map[string]bool{}, answered: map[string]bool{}}
	for _, b := range bills {
		got, err := jobs.ExtractBill(t.Context(), client, cfg, b.in)
		for _, a := range got.Attempts {
			run.hashes[a.Hash] = true
			if a.Outcome != "error" {
				run.answered[a.Hash] = true
			}
		}
		run.bills++
		switch {
		case err == nil:
		case errors.Is(err, llm.ErrCassetteMiss):
			run.missed++
			continue
		case errors.Is(err, llm.ErrUnavailable):
			run.missed++
			t.Logf("%s on %s: %v; left for the next run", b, run.model, err)
			continue
		case errors.Is(err, jobs.ErrExtractionFailed):
			run.failed++
			t.Logf("%s on %s: %v", b, run.model, err)
		case stopErr(err):
			run.bills--
			return run, err
		default:
			t.Fatalf("%s on %s: %v", b, run.model, err)
		}
		run.results = append(run.results, billResult{bill: b, got: got})
	}
	return run, nil
}

// logRun logs a first look at a run, against the truth: session 8 reports
// these as metrics, and week 4 sets the baseline.
func logRun(t *testing.T, run lineRun) {
	t.Helper()
	var truthLines, gotLines, amountMatched, clean, grossOK, reasks, reextract, splits int
	failedChecks := map[jobs.CheckName]int{}
	for _, r := range run.results {
		if len(r.got.Failed()) == 0 {
			clean++
		}
		for _, c := range r.got.Checks {
			if c.Outcome == jobs.Fail {
				failedChecks[c.Name]++
			}
			if c.Name == jobs.CheckGross && c.Outcome == jobs.Pass {
				grossOK++
			}
		}
		for _, a := range r.got.Attempts {
			switch {
			case a.Kind == jobs.AttemptSchemaReask:
				reasks++
			case a.Kind == jobs.AttemptReextraction && a.First == r.got.Part.FirstPage:
				reextract++
			}
			if a.Outcome == "max_tokens" {
				splits++
			}
		}
		gotLines += len(r.got.Lines)
		if !r.bill.found {
			continue
		}
		truthLines += len(r.bill.truth.Lines)
		used := make([]bool, len(r.got.Lines))
		for _, tl := range r.bill.truth.Lines {
			for i, l := range r.got.Lines {
				if !used[i] && l.Page == tl.Page && l.Amount != nil && l.Amount.Paise == tl.Amount.Paise {
					used[i] = true
					amountMatched++
					break
				}
			}
		}
	}
	scored := len(run.results)
	t.Logf("%s: %d bills, %d extracted (%d failed), %d missed; %d with every check passing, %d adding up to the gross; "+
		"lines %d extracted, %d printed, %d matched by page and amount; %d schema re-asks, %d totals re-extractions, %d range splits",
		run.model, run.bills, scored, run.failed, run.missed, clean, grossOK, gotLines, truthLines, amountMatched, reasks, reextract, splits)
	for _, name := range slices.Sorted(maps.Keys(failedChecks)) {
		t.Logf("%s: %d failed %s", run.model, failedChecks[name], name)
	}
}

// replayRuns replays line-item extraction on the dev half: the job's own
// model on every bill, each compare variant on the first compareBills.
func replayRuns(t *testing.T) []lineRun {
	t.Helper()
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	client, err := llm.NewClient(llm.Options{Mode: llm.ModeReplay, Cassettes: llm.NewCassetteStore(cassetteDir), Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	bills := devBills(t)
	if len(bills) < compareBills {
		t.Fatalf("%d dev-half bills", len(bills))
	}
	main, err := extractBills(t, client, cfg, bills)
	if err != nil {
		t.Fatal(err)
	}
	runs := []lineRun{main}
	for _, v := range cfg.Compare[jobs.JobLineItems] {
		vc, err := cfg.WithVariant(jobs.JobLineItems, v.Model)
		if err != nil {
			t.Fatal(err)
		}
		run, err := extractBills(t, client, vc, bills[:compareBills])
		if err != nil {
			t.Fatal(err)
		}
		runs = append(runs, run)
	}
	return runs
}

// TestLineItemsReplay replays line-item extraction and its checks on every
// recorded dev-half bill with no key. It fails on any miss beyond
// pendingLineItems, and on a cassette that answers no dev-half request.
func TestLineItemsReplay(t *testing.T) {
	runs := replayRuns(t)
	answered := map[string]bool{}
	for _, run := range runs {
		logRun(t, run)
		want, ok := pendingLineItems[run.model]
		if !ok {
			t.Errorf("no pendingLineItems entry for %s", run.model)
		}
		if run.missed != want {
			t.Errorf("%s: %d dev-half bills miss a cassette, want %d: a prompt, schema, config or packet byte moved, "+
				"or pendingLineItems is out of date; record with go run ./cmd/dev record-lines", run.model, run.missed, want)
		}
		maps.Copy(answered, run.answered)
	}
	if len(pendingLineItems) != len(runs) {
		t.Errorf("pendingLineItems names %d models, %d run", len(pendingLineItems), len(runs))
	}
	files, err := os.ReadDir(filepath.Join(cassetteDir, jobs.JobLineItems))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for _, f := range files {
		if h := strings.TrimSuffix(f.Name(), ".json"); !answered[h] {
			t.Errorf("cassette %s answers no dev-half request: stale, or from the test half", f.Name())
		}
	}
	if len(files) != len(answered) {
		t.Errorf("%d line-item cassettes, %d dev-half requests answered", len(files), len(answered))
	}
}

// TestDevBillsMatchTruth: grouping finds every dev-half bill the truth
// has, so the compare slice and the recording cover the same bills as the
// truth, in a pinned order.
func TestDevBillsMatchTruth(t *testing.T) {
	bills := devBills(t)
	n := 0
	for _, pk := range preparedDevHalf(t) {
		n += len(pk.truth.Bills)
	}
	for _, b := range bills {
		if !b.found {
			t.Errorf("%s: grouping made a bill the truth hasn't", b)
		}
	}
	if len(bills) != n || n != 84 {
		t.Errorf("%d bills found, the truth has %d, want 84", len(bills), n)
	}
	// The compare slice, pinned: changing it means re-recording.
	var first []string
	for _, b := range bills[:compareBills] {
		first = append(first, b.String())
	}
	want := pinnedCompareBills
	if !slices.Equal(first, want) {
		t.Errorf("the first %d dev-half bills are\n%s\nwant\n%s", compareBills, strings.Join(first, "\n"), strings.Join(want, "\n"))
	}
}

// pinnedCompareBills are the bills each compare variant is recorded on.
var pinnedCompareBills = []string{
	"golden-02-room-cap-two-percent-binds hospital-bill.pdf pages 1 to 2",
	"golden-07-cover-exceeded claim-documents.pdf pages 1 to 1",
	"golden-07-cover-exceeded claim-documents.pdf pages 2 to 2",
	"golden-10-co-payment-rounds-once claim-documents.pdf pages 1 to 2",
	"golden-11-room-just-under-cap hospital-bill.pdf pages 1 to 1",
	"golden-11-room-just-under-cap pharmacy-bill.pdf pages 1 to 1",
	"golden-12-lump-sum-room-line hospital-bill.pdf pages 1 to 1",
	"golden-13-more-days-billed-than-segment claim-documents.pdf pages 1 to 1",
	"golden-13-more-days-billed-than-segment claim-documents.pdf pages 2 to 2",
	"golden-15-no-room-charge hospital-bill.pdf pages 1 to 1",
}
