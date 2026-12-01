package extraction

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// replayDevHalf runs the eval on the dev half from the committed
// cassettes, with no key.
func replayDevHalf(t *testing.T) (Result, Setup) {
	t.Helper()
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	log := &CallLog{}
	client, err := llm.NewClient(llm.Options{Mode: llm.ModeReplay, Cassettes: llm.NewCassetteStore(cassetteDir),
		Config: cfg, Observe: log.Observe})
	if err != nil {
		t.Fatal(err)
	}
	res, err := Evaluate(t.Context(), client, cfg, log, preparedDevHalf(t))
	if err != nil {
		t.Fatal(err)
	}
	setup, err := NewSetup(cfg, HalfDev)
	if err != nil {
		t.Fatal(err)
	}
	return res, setup
}

// TestEvalReplay replays the extraction eval on the dev half with no key
// and needs the latest committed report's setup, metrics and misses
// exactly, as CI's Extraction eval job does. A recording that fills a miss
// is followed by a fresh report (go run ./cmd/dev eval-extraction), never
// by an edit to this test. The scan never matches the synthetic pages, and
// every cassette answers a dev-half request.
func TestEvalReplay(t *testing.T) {
	res, setup := replayDevHalf(t)
	m := res.Metrics
	want, path, err := LatestReport(filepath.Join("..", "reports", "extraction"), HalfDev)
	if err != nil {
		t.Fatal(err)
	}
	diffs, err := Differences(want, Report{Setup: setup, Metrics: m})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diffs {
		t.Errorf("differs from %s: %s", filepath.Base(path), d)
	}
	// Reproducing a report isn't enough: the replay must also hold the thresholds, which a
	// fresh report can't lower. Never lower a threshold to make this pass (CLAUDE.md, rule 9).
	th, err := LoadThresholds(filepath.Join("..", "thresholds.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	short, err := th.Check(Report{Setup: setup, Metrics: m})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range short {
		t.Errorf("falls short of the thresholds: %s", s)
	}
	if n := m.Classification[GroupAll].CodeInstructionLike; n != 0 {
		t.Errorf("the scan matched %d phrases in synthetic pages, which carry no instruction-like text", n)
	}
	for _, c := range res.Classified {
		for _, p := range c.Pages {
			for _, h := range p.CodeInstructionLike {
				t.Logf("%s %s: the scan matched %q in %q", c.Packet.ID, p.ID, h.Phrase, h.Snippet)
			}
		}
	}

	checkCassettes(t, res)
}

// checkCassettes: every cassette is the answer to a dev-half request.
func checkCassettes(t *testing.T, res Result) {
	t.Helper()
	answered := map[string]map[string]bool{jobs.JobPageClassification: {}, jobs.JobLineItems: {}, jobs.JobClaimFacts: {}}
	for h := range res.FactsRun.Answered {
		answered[jobs.JobClaimFacts][h] = true
	}
	for _, c := range res.Classified {
		for _, h := range c.Answered {
			answered[jobs.JobPageClassification][h] = true
		}
	}
	for _, run := range res.Runs {
		for h := range run.Answered {
			answered[jobs.JobLineItems][h] = true
		}
	}
	for job, hashes := range answered {
		files, err := os.ReadDir(filepath.Join(cassetteDir, job))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		for _, f := range files {
			if h := strings.TrimSuffix(f.Name(), ".json"); !hashes[h] {
				t.Errorf("cassette %s/%s answers no dev-half request: stale, or from the test half", job, f.Name())
			}
		}
		if len(files) != len(hashes) {
			t.Errorf("%d %s cassettes, %d dev-half requests answered", len(files), job, len(hashes))
		}
	}
}

func TestHalfScenarios(t *testing.T) {
	for _, tc := range []struct {
		half    string
		release bool
		want    int
		wantErr bool
	}{
		{HalfDev, false, 57, false},
		{HalfTest, false, 0, true},
		{HalfTest, true, 55, false},
		{"both", true, 0, true},
	} {
		got, err := HalfScenarios(tc.half, tc.release)
		switch {
		case (err != nil) != tc.wantErr:
			t.Errorf("%s, release %v: %v", tc.half, tc.release, err)
		case tc.half == HalfTest && !tc.release && !errors.Is(err, ErrTestHalf):
			t.Errorf("the test half without release: %v, want ErrTestHalf", err)
		case len(got) != tc.want:
			t.Errorf("%s: %d scenarios, want %d", tc.half, len(got), tc.want)
		}
	}
	// PreparePackets refuses the test half before rendering anything.
	if _, err := PreparePackets(t.Context(), HalfTest, false); !errors.Is(err, ErrTestHalf) {
		t.Errorf("PreparePackets on the test half: %v", err)
	}
	dev, _ := HalfScenarios(HalfDev, false)
	split, _ := Split()
	for _, e := range split {
		if e.Half == HalfTest && dev[e.Scenario] {
			t.Errorf("%s is in the test half and among the dev scenarios", e.Scenario)
		}
	}
}

func TestTokensAndSimilarity(t *testing.T) {
	for _, tc := range []struct {
		a, b  string
		alike bool
	}{
		{"Room Rent - General Ward", "room rent general ward", true},
		{"Inj. Ceftriaxone 1g", "Inj Ceftriaxone 1 g", false}, // 2 shared of 5
		{"Consultation, Dr. A", "Consultation Dr A", true},
		{"CT scan, head", "MRI scan, head", false}, // 2 of 4
		{"a b c d e", "a b c d e f", true},         // 5 of 6
		{"", "", false},
		{"---", "...", false},
	} {
		if s := jaccard(Tokens(tc.a), Tokens(tc.b)); s.alike() != tc.alike {
			t.Errorf("%q and %q: %+v, alike %v, want %v", tc.a, tc.b, s, s.alike(), tc.alike)
		}
	}
	// Exactly 0.8 is alike; just under isn't.
	if !(similarity{4, 5}).alike() || (similarity{3, 4}).alike() {
		t.Error("the 0.8 boundary")
	}
	if !(similarity{1, 3}).less(similarity{1, 2}) || (similarity{2, 4}).less(similarity{1, 2}) {
		t.Error("less must compare fractions exactly")
	}
}

func line(page int, desc string, paise int64) jobs.ExtractedLine {
	return jobs.ExtractedLine{Page: page, Description: jobs.Description{Text: desc}, Amount: &jobs.Amount{Paise: paise}}
}

func tline(page int, desc string, paise int64) datagen.TruthLine {
	return datagen.TruthLine{Page: page, Description: desc, Amount: datagen.PrintedAmount{Paise: paise}}
}

func TestMatchLines(t *testing.T) {
	for _, tc := range []struct {
		name  string
		got   []jobs.ExtractedLine
		truth []datagen.TruthLine
		want  []int
	}{
		{"same page and amount", []jobs.ExtractedLine{line(1, "x", 100), line(1, "y", 200)},
			[]datagen.TruthLine{tline(1, "y", 200), tline(1, "x", 100)}, []int{1, 0}},
		{"another page doesn't match by amount", []jobs.ExtractedLine{line(2, "room rent", 100)},
			[]datagen.TruthLine{tline(1, "nursing", 100)}, []int{-1}},
		{"several candidates: the most alike description", []jobs.ExtractedLine{line(1, "pharmacy drugs", 500)},
			[]datagen.TruthLine{tline(1, "nursing care", 500), tline(1, "pharmacy drugs", 500)}, []int{-1, 0}},
		{"several equally alike: the first", []jobs.ExtractedLine{line(1, "q", 500)},
			[]datagen.TruthLine{tline(1, "a", 500), tline(1, "b", 500)}, []int{0, -1}},
		{"a wrong amount matches by description", []jobs.ExtractedLine{line(1, "Room Rent General Ward", 999)},
			[]datagen.TruthLine{tline(1, "room rent general ward", 100)}, []int{0}},
		{"descriptions under 0.8 don't match", []jobs.ExtractedLine{line(1, "CT scan head", 999)},
			[]datagen.TruthLine{tline(1, "MRI scan head", 100)}, []int{-1}},
		{"best similarity first", []jobs.ExtractedLine{line(1, "a b c d e", 1), line(1, "a b c d", 2)},
			[]datagen.TruthLine{tline(1, "a b c d", 3)}, []int{1}},
		{"ties broken by position", []jobs.ExtractedLine{line(1, "room rent", 1), line(1, "room rent", 2)},
			[]datagen.TruthLine{tline(1, "room rent", 3), tline(1, "room rent", 4)}, []int{0, 1}},
		{"each true line once; leftovers invented", []jobs.ExtractedLine{line(1, "x", 100), line(1, "x", 100)},
			[]datagen.TruthLine{tline(1, "x", 100)}, []int{0}},
		{"a line with no amount matches only by description", []jobs.ExtractedLine{{Page: 1, Description: jobs.Description{Text: "x y"}}},
			[]datagen.TruthLine{tline(1, "x y", 100)}, []int{0}},
	} {
		if got := MatchLines(tc.got, tc.truth); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestReportHelpers(t *testing.T) {
	for _, tc := range []struct {
		r    Ratio
		want string
	}{
		{Ratio{341, 341}, "341/341 (100.0%)"},
		{Ratio{1, 3}, "1/3 (33.3%)"},
		{Ratio{2, 3}, "2/3 (66.7%)"},
		{Ratio{1, 8}, "1/8 (12.5%)"},
		{Ratio{0, 0}, "0/0 (n/a)"},
	} {
		if got := pct(tc.r); got != tc.want {
			t.Errorf("pct(%v) = %s, want %s", tc.r, got, tc.want)
		}
	}
	if per(10, 4) != "2.5" || per(1, 3) != "0.3" || per(5, 0) != "n/a" || usd(1_234_567) != "$1.234567" {
		t.Error("per or usd")
	}
	r := Report{Format: ReportFormat, Run: RunInfo{StartedAt: "2026-11-29T10:00:00Z", Commit: "0123456789abcdef0123", Dirty: true}}
	if n, err := r.Name(); err != nil || n != "2026-11-29-0123456789ab-dirty" {
		t.Errorf("name %q, %v", n, err)
	}
}

// TestLatestReport: the latest report is the one that started last, two
// in the same second are told apart by name, and another half's is ignored.
func TestLatestReport(t *testing.T) {
	dir := t.TempDir()
	write := func(name, at, half string) {
		r := Report{Format: ReportFormat, Run: RunInfo{StartedAt: at}, Setup: Setup{Half: half}}
		b, err := r.JSON()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := LatestReport(dir, HalfDev); !errors.Is(err, ErrNoReport) {
		t.Errorf("empty: %v", err)
	}
	write("2026-11-29-bbb.json", "2026-11-29T09:00:00Z", HalfDev)
	write("2026-11-28-zzz.json", "2026-11-28T23:00:00Z", HalfDev)
	write("2026-11-29-aaa.json", "2026-11-29T09:00:00Z", HalfDev)
	write("2026-11-30-ttt.json", "2026-11-30T00:00:00Z", HalfTest)
	if err := os.WriteFile(filepath.Join(dir, "2026-11-29-bbb.md"), []byte("#"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, path, err := LatestReport(dir, HalfDev)
	if err != nil || filepath.Base(path) != "2026-11-29-bbb.json" {
		t.Errorf("latest %s, %v", path, err)
	}
}

func TestDifferences(t *testing.T) {
	a := Report{Setup: Setup{Half: HalfDev}, Metrics: Metrics{Packets: map[string]int{"all": 51}, Misses: []Miss{}}}
	b := a
	b.Run.Commit = "other" // the run itself isn't compared
	if d, err := Differences(a, b); err != nil || len(d) != 0 {
		t.Errorf("same metrics: %v, %v", d, err)
	}
	b.Metrics = Metrics{Packets: map[string]int{"all": 50}, Misses: []Miss{{Job: "line_items"}}}
	d, err := Differences(a, b)
	if err != nil || len(d) < 2 || !slices.ContainsFunc(d, func(s string) bool {
		return strings.Contains(s, "/metrics/packets/all: 51 in the report, 50 in this run")
	}) {
		t.Errorf("differences: %v, %v", d, err)
	}
}
