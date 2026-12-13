package endtoend

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// withDegraded is baseline with the degraded set's figures.
func withDegraded() Report {
	r := baseline()
	f := DegradedFigures{Computed: Ratio{N: 24, Of: 25}, Payable: Ratio{N: 20, Of: 25}, Routed: Ratio{N: 25, Of: 25}, SilentErrorsStrict: 1}
	mode := DegradedMode{Degraded: f, Clean: f}
	r.Metrics.Degraded = &DegradedMetrics{Claims: 25, PagesWithoutTextLayer: 100, Misses: []extraction.Miss{},
		Modes:      map[string]DegradedMode{ModeSingle: mode, ModeLoop: mode},
		SecondPass: SecondPassMetrics{Ranges: 10, Agreed: 10, Pairs: 10, ByteIdentical: 10}}
	return r
}

// TestDegradedKeysOnlyAddThresholds: the set was reported, not held, until week 8's session 4 held
// it. Adding it to a report adds keys under /metrics/degraded/ and changes no other: every key the
// dev half already held is the same, at the same value, in the same set.
func TestDegradedKeysOnlyAddThresholds(t *testing.T) {
	before, err := GenerateThresholds(baseline())
	if err != nil {
		t.Fatal(err)
	}
	after, err := GenerateThresholds(withDegraded())
	if err != nil {
		t.Fatal(err)
	}
	if refused := extraction.NotLowered(before, after); len(refused) != 0 {
		t.Errorf("holding the degraded set would be refused as a lowering: %v", refused)
	}
	strip := func(m map[string]int64) map[string]int64 {
		out := map[string]int64{}
		for k, v := range m {
			if !strings.HasPrefix(k, "/metrics/degraded/") {
				out[k] = v
			}
		}
		return out
	}
	after.Pinned, after.Floors, after.Ceilings = strip(after.Pinned), strip(after.Floors), strip(after.Ceilings)
	if !reflect.DeepEqual(before, after) {
		t.Errorf("a report with the degraded set changes other thresholds:\nbefore %+v\nafter  %+v", before, after)
	}
}

// TestReportHasADegradedSectionOnlyWithTheSet: a report from before the set has no section.
func TestReportHasADegradedSectionOnlyWithTheSet(t *testing.T) {
	md := string(withDegraded().Markdown())
	for _, want := range []string{"## Degraded set", "byte-identical", "### Claims, degraded beside clean"} {
		if !strings.Contains(md, want) {
			t.Errorf("the report doesn't say %q", want)
		}
	}
	if strings.Contains(string(baseline().Markdown()), "Degraded set") {
		t.Error("a report with no degraded set has a section for it")
	}
	js, err := json.Marshal(baseline().Metrics)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(js), "degraded") {
		t.Error("a report with no degraded set has a degraded key")
	}
}

// TestSecondPassFiguresCountByteIdenticalPairs: two raw answers are compared byte for byte from
// the cassettes, and the comparison the code made is counted apart.
func TestSecondPassFiguresCountByteIdenticalPairs(t *testing.T) {
	dir := t.TempDir()
	write := func(hash, output string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, jobs.JobLineItems), 0o755); err != nil { //nolint:gosec // G301: a test directory
			t.Fatal(err)
		}
		b, err := json.Marshal(llm.Cassette{Hash: hash, Output: output})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, jobs.JobLineItems, hash+".json"), b, 0o644); err != nil { //nolint:gosec // G306: a test file
			t.Fatal(err)
		}
	}
	write("a1", `{"x":1}`)
	write("a2", `{"x":1}`)
	write("b1", `{"x":1}`)
	write("b2", `{"x":2}`)
	attempts := func(first, second string) []jobs.Attempt {
		return []jobs.Attempt{
			{Kind: jobs.AttemptFirst, First: 1, Last: 1, Hash: first, Outcome: "ok"},
			{Kind: jobs.AttemptFirst, First: 1, Last: 1, Hash: second, Sample: jobs.SecondSample, Outcome: "ok"},
		}
	}
	res := extraction.Result{Runs: []extraction.LineRun{{Results: []extraction.BillResult{
		{Got: jobs.ExtractedBill{Attempts: attempts("a1", "a2"), SecondPass: &jobs.SecondPass{Ranges: []jobs.RangeComparison{{First: 1, Last: 1}}}}},
		{Got: jobs.ExtractedBill{Attempts: attempts("b1", "b2"), SecondPass: &jobs.SecondPass{Ranges: []jobs.RangeComparison{{First: 1, Last: 1, Differences: []string{"line 1 amount"}}}}}},
	}}}}
	got, err := secondPassFigures(res, dir)
	if err != nil {
		t.Fatal(err)
	}
	want := SecondPassMetrics{Ranges: 2, Agreed: 1, Differed: 1, Pairs: 2, ByteIdentical: 1}
	if got != want {
		t.Errorf("second pass figures = %+v, want %+v", got, want)
	}
}
