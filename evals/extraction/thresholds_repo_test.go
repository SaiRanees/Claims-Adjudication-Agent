package extraction

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The committed thresholds and the latest committed report, as the eval's
// own tests read them from the package directory.
var (
	repoThresholds = filepath.Join("..", "thresholds.yaml")
	repoReports    = filepath.Join("..", "reports", "extraction")
)

// TestThresholdsAreWhatTheLatestReportMakes: the thresholds file is exactly
// what the latest dev report on a clean tree makes, so it can neither lag a
// report that improved (a ratchet that doesn't turn) nor be edited down by
// hand, and the latest report holds its own thresholds.
func TestThresholdsAreWhatTheLatestReportMakes(t *testing.T) {
	latest, path, err := LatestReport(repoReports, HalfDev)
	if err != nil {
		t.Fatal(err)
	}
	th, err := LoadThresholds(repoThresholds)
	if err != nil {
		t.Fatal(err)
	}
	want, err := GenerateThresholds(latest)
	if err != nil {
		t.Fatalf("%s isn't a baseline: %v", filepath.Base(path), err)
	}
	for _, d := range SameThresholds(want, th) {
		t.Errorf("thresholds differ from what %s makes: %s", filepath.Base(path), d)
	}
	issues, err := th.Check(latest)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range issues {
		t.Errorf("%s falls short of the thresholds: %s", filepath.Base(path), i)
	}
	// The checklist's known weakness is in the floor, not rounded up to the whole.
	if c := latest.Metrics.Classification[GroupAll].Checklist; c.N >= c.Of {
		t.Logf("the checklist is now %d/%d: the floor %d should be raised by running go run ./cmd/evalrunner thresholds",
			c.N, c.Of, th.Floors["/metrics/classification/all/checklist/n"])
	}
}

// TestAWorseLatestReportIsRejected builds the report a lazy fix would commit,
// the latest one with a bill dropped and one more miss for a worker job, and
// shows the gate rejects it: it reproduces itself, so the comparison with the
// latest report alone would pass it, and the thresholds don't.
func TestAWorseLatestReportIsRejected(t *testing.T) {
	latest, _, err := LatestReport(repoReports, HalfDev)
	if err != nil {
		t.Fatal(err)
	}
	th, err := LoadThresholds(repoThresholds)
	if err != nil {
		t.Fatal(err)
	}
	bad := worse(latest)
	if d, err := Differences(bad, bad); err != nil || len(d) != 0 {
		t.Fatalf("the fixture differs from itself: %v, %v", d, err)
	}
	issues, err := th.Check(bad)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/metrics/lines/all/bills: ", "/metrics/lines/all/recall/of: ", "cassette misses for the worker's jobs"} {
		if !slices.ContainsFunc(issues, func(s string) bool { return strings.Contains(s, want) }) {
			t.Errorf("the worse report wasn't rejected for %q: %q", want, issues)
		}
	}
	if reasons := NotLowered(th, mustGenerate(t, bad)); len(reasons) == 0 {
		t.Error("the writer would accept thresholds made from the worse report")
	}
}

func mustGenerate(t *testing.T, r Report) Thresholds {
	t.Helper()
	th, err := GenerateThresholds(r)
	if err != nil {
		t.Fatal(err)
	}
	return th
}
