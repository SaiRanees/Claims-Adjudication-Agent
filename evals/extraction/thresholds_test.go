package extraction

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// syntheticReport is a small report with every kind of metric the thresholds
// hold: a denominator, a score, a count that must not rise, and a miss.
func syntheticReport() Report {
	return Report{
		Format: ReportFormat,
		Run:    RunInfo{StartedAt: "2026-12-01T10:00:00Z", Commit: "0123456789abcdef0123", Mode: "replay"},
		Setup: Setup{
			Half:    HalfDev,
			Jobs:    []JobSetup{{Job: "line_items", Model: "flash-lite"}, {Job: "claim_facts", Model: "flash-lite"}},
			Compare: []JobSetup{{Job: "line_items", Model: "hydrogen"}},
		},
		Metrics: Metrics{
			Packets: map[string]int{GroupAll: 3},
			Classification: map[string]Classification{GroupAll: {
				Packets: 3, Pages: 10, Types: Ratio{10, 10}, Parts: Ratio{6, 6}, Checklist: Ratio{8, 9}, FailedAnswers: 0,
				Confusion: map[string]map[string]int{"bill": {"bill": 4}},
			}},
			Lines: map[string]Lines{GroupAll: {
				Bills: 2, Recall: Ratio{5, 5}, Precision: Ratio{5, 5}, Amount: Ratio{5, 5}, AmountsOnRow: Ratio{5, 5},
				Grounded: Ratio{5, 5}, SilentErrors: 0, SchemaFailures: 1,
			}},
			Facts: map[string]Facts{GroupAll: {
				Summaries: 1, Fields: map[string]Ratio{"diagnosis": {1, 1}}, Invented: map[string]int{"diagnosis": 0},
			}},
			Normalization: map[string]Normalization{GroupAll: {Packets: 3, Lines: Ratio{5, 5}, Flags: []FlagCount{{Flag: "no_stay", Packets: 2}}}},
			Usage:         []Usage{{Job: "line_items", Model: "flash-lite", Calls: 7}},
			Misses:        []Miss{{Job: "line_items", Model: "hydrogen", Packet: "p", What: "bill 1"}}, // a compare variant's
		},
	}
}

func TestGenerateThresholds(t *testing.T) {
	th, err := GenerateThresholds(syntheticReport())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		set  map[string]int64
		name string
		path string
		want int64
	}{
		{th.Pinned, "pinned", "/metrics/packets/all", 3},
		{th.Pinned, "pinned", "/metrics/classification/all/pages", 10},
		{th.Pinned, "pinned", "/metrics/classification/all/checklist/of", 9},
		{th.Pinned, "pinned", "/metrics/lines/all/bills", 2},
		{th.Pinned, "pinned", "/metrics/lines/all/recall/of", 5},
		{th.Pinned, "pinned", "/metrics/facts/all/summaries", 1},
		{th.Pinned, "pinned", "/metrics/facts/all/fields/diagnosis/of", 1},
		{th.Floors, "floors", "/metrics/classification/all/checklist/n", 8}, // 8 of 9: the weakness is the floor
		{th.Floors, "floors", "/metrics/classification/all/page_types/n", 10},
		{th.Floors, "floors", "/metrics/lines/all/amounts_on_row/n", 5},
		{th.Ceilings, "ceilings", "/metrics/lines/all/silent_errors", 0},
		{th.Ceilings, "ceilings", "/metrics/lines/all/schema_failures", 1},
		{th.Ceilings, "ceilings", "/metrics/classification/all/failed_answers", 0},
		{th.Ceilings, "ceilings", "/metrics/facts/all/invented/diagnosis", 0},
	} {
		got, ok := tc.set[tc.path]
		if !ok || got != tc.want {
			t.Errorf("%s %s = %d (present %v), want %d", tc.name, tc.path, got, ok, tc.want)
		}
	}
	// What describes a run rather than judging it isn't held.
	for path := range th.Pinned {
		if strings.Contains(path, "/confusion/") || strings.Contains(path, "/flags/") || strings.Contains(path, "/usage/") {
			t.Errorf("%s is pinned", path)
		}
	}
	if th.MaxWorkerJobMisses != 0 || th.Half != HalfDev || th.Report != "2026-12-01-0123456789ab.json" {
		t.Errorf("thresholds %+v", th)
	}
	if issues, err := th.Check(syntheticReport()); err != nil || len(issues) != 0 {
		t.Errorf("the report its own thresholds came from falls short: %v, %v", issues, err)
	}

	t.Run("a dirty tree is no baseline", func(t *testing.T) {
		r := syntheticReport()
		r.Run.Dirty = true
		if _, err := GenerateThresholds(r); !errors.Is(err, ErrDirtyBaseline) {
			t.Errorf("a dirty report: %v", err)
		}
	})
	t.Run("they read back as written", func(t *testing.T) {
		b, err := th.YAML()
		if err != nil {
			t.Fatal(err)
		}
		back, err := ParseThresholds(b)
		if err != nil {
			t.Fatal(err)
		}
		if d := SameThresholds(th, back); len(d) != 0 {
			t.Errorf("round trip: %v", d)
		}
		again, err := th.YAML()
		if err != nil || string(again) != string(b) {
			t.Error("the same thresholds wrote different bytes")
		}
		if _, err := ParseThresholds(append(b, []byte("surprise: 1\n")...)); err == nil {
			t.Error("an unknown key was accepted")
		}
	})
}

// worse drops one bill from the all group and adds one miss for a job the
// worker runs: the report a lazy fix would commit.
func worse(r Report) Report {
	l := r.Metrics.Lines[GroupAll]
	l.Bills--
	l.Recall.Of--
	l.Recall.N--
	l.Precision.Of--
	l.Precision.N--
	lines := maps.Clone(r.Metrics.Lines)
	lines[GroupAll] = l
	r.Metrics.Lines = lines
	job := r.Setup.Jobs[0]
	r.Metrics.Misses = append(slices.Clone(r.Metrics.Misses), Miss{Job: job.Job, Model: job.Model, Packet: "p", What: "bill"})
	return r
}

// TestWorseReportIsRejected: a fresh report with one bill dropped and one more
// miss reproduces itself, so the old gate, which compares a replay with the
// latest report, accepts it. The thresholds don't.
func TestWorseReportIsRejected(t *testing.T) {
	th, err := GenerateThresholds(syntheticReport())
	if err != nil {
		t.Fatal(err)
	}
	bad := worse(syntheticReport())
	if d, err := Differences(bad, bad); err != nil || len(d) != 0 {
		t.Fatalf("a report differs from itself: %v, %v", d, err)
	}
	issues, err := th.Check(bad)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"/metrics/lines/all/bills: 1 in this run, pinned at 2",
		"/metrics/lines/all/recall/of: 4 in this run, pinned at 5",
		"/metrics/lines/all/recall/n: 4 in this run, below the floor of 5",
		"1 cassette misses for the worker's jobs, 0 allowed",
	} {
		if !slices.Contains(issues, want) {
			t.Errorf("no issue %q in %q", want, issues)
		}
	}
	// A miss for a compare variant alone is no failure.
	if issues, _ := th.Check(syntheticReport()); len(issues) != 0 {
		t.Errorf("the compare variant's miss failed the thresholds: %v", issues)
	}
	// Nor can the thresholds be regenerated from the worse report to match it.
	thBad, err := GenerateThresholds(bad)
	if err != nil {
		t.Fatal(err)
	}
	if reasons := NotLowered(th, thBad); len(reasons) < 3 {
		t.Errorf("regenerating from the worse report would be allowed: %q", reasons)
	}
}

func TestChecksSayWhatIsMissing(t *testing.T) {
	th, _ := GenerateThresholds(syntheticReport())
	r := syntheticReport()
	r.Setup.Half = HalfTest
	r.Metrics.Facts = nil
	issues, _ := th.Check(r)
	if !slices.ContainsFunc(issues, func(s string) bool { return strings.Contains(s, "the dev half") }) {
		t.Errorf("another half's run was accepted: %q", issues)
	}
	if !slices.Contains(issues, "/metrics/facts/all/summaries: not in this run, held at 1") {
		t.Errorf("a metric gone from the run was accepted: %q", issues)
	}
}

func TestNotLowered(t *testing.T) {
	base, _ := GenerateThresholds(syntheticReport())
	copyOf := func() Thresholds {
		n := base
		n.Pinned, n.Floors, n.Ceilings = maps.Clone(base.Pinned), maps.Clone(base.Floors), maps.Clone(base.Ceilings)
		return n
	}
	for _, tc := range []struct {
		name  string
		edit  func(*Thresholds)
		wants int // how many reasons
	}{
		{"the same", func(*Thresholds) {}, 0},
		{"a floor raised", func(n *Thresholds) { n.Floors["/metrics/classification/all/checklist/n"] = 9 }, 0},
		{"a ceiling lowered", func(n *Thresholds) { n.Ceilings["/metrics/lines/all/schema_failures"] = 0 }, 0},
		{"a threshold added", func(n *Thresholds) { n.Floors["/metrics/lines/all/new/n"] = 1 }, 0},
		{"a floor lowered", func(n *Thresholds) { n.Floors["/metrics/classification/all/checklist/n"] = 7 }, 1},
		{"a ceiling raised", func(n *Thresholds) { n.Ceilings["/metrics/lines/all/silent_errors"] = 1 }, 1},
		{"a denominator changed", func(n *Thresholds) { n.Pinned["/metrics/lines/all/bills"] = 1 }, 1},
		{"a denominator raised too", func(n *Thresholds) { n.Pinned["/metrics/lines/all/bills"] = 3 }, 1},
		{"a threshold dropped", func(n *Thresholds) { delete(n.Floors, "/metrics/lines/all/recall/n") }, 1},
		{"misses allowed", func(n *Thresholds) { n.MaxWorkerJobMisses = 1 }, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := copyOf()
			tc.edit(&next)
			if got := NotLowered(base, next); len(got) != tc.wants {
				t.Errorf("%d reasons %q, want %d", len(got), got, tc.wants)
			}
		})
	}
}

// TestALineClassifierMissFailsTheThresholds: the worker runs the line
// classifier from session 3, so the jobs the thresholds count misses for, the
// setup's jobs, include it, and one classifier request without a cassette
// fails the gate (week 5, session 3).
func TestALineClassifierMissFailsTheThresholds(t *testing.T) {
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSetup(cfg, HalfDev)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(s.Jobs, func(j JobSetup) bool { return j.Job == jobs.JobLineClassifier })
	if i < 0 {
		t.Fatalf("the setup's jobs %v leave out %s", s.Jobs, jobs.JobLineClassifier)
	}
	r := syntheticReport()
	r.Setup.Jobs = s.Jobs
	th, err := GenerateThresholds(r)
	if err != nil {
		t.Fatal(err)
	}
	c := s.Jobs[i]
	r.Metrics.Misses = append(slices.Clone(r.Metrics.Misses), Miss{Job: c.Job, Model: c.Model, Packet: "p", What: "the claim's lines"})
	issues, err := th.Check(r)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(issues, "1 cassette misses for the worker's jobs, 0 allowed") {
		t.Errorf("a line classifier miss passed the thresholds: %q", issues)
	}
}
