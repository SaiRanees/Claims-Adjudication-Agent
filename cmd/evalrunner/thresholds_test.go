package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
)

// writeTestReport commits a small dev report to dir, as a run on commit would.
func writeTestReport(t *testing.T, dir, startedAt, commit string, dirty bool, bills int) {
	t.Helper()
	rep := extraction.Report{
		Format: extraction.ReportFormat,
		Run:    extraction.RunInfo{StartedAt: startedAt, Commit: commit, Dirty: dirty, Mode: "replay", Latency: []extraction.Latency{}},
		Setup:  extraction.Setup{Half: extraction.HalfDev, Jobs: []extraction.JobSetup{{Job: "line_items", Model: "m"}}},
		Metrics: extraction.Metrics{
			Packets: map[string]int{extraction.GroupAll: 3},
			Lines: map[string]extraction.Lines{extraction.GroupAll: {
				Bills: bills, Recall: extraction.Ratio{N: bills * 5, Of: bills * 5},
			}},
			Misses: []extraction.Miss{},
		},
	}
	js, err := rep.JSON()
	if err != nil {
		t.Fatal(err)
	}
	name, err := rep.Name()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".json"), js, 0o600); err != nil {
		t.Fatal(err)
	}
}

func runThresholds(t *testing.T, reports, file string, extra ...string) (ok bool, out string, err error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	ok, err = thresholdsCommand(append([]string{"--reports", reports, "--file", file}, extra...), &stdout, &stderr)
	return ok, stdout.String(), err
}

// TestThresholdsCommand: the file is made from the latest clean report, left
// alone when it is already what that report makes, and never rewritten to hold
// a run to less. There is no flag that lets it.
func TestThresholdsCommand(t *testing.T) {
	reports, file := t.TempDir(), filepath.Join(t.TempDir(), "thresholds.yaml")

	t.Run("no report", func(t *testing.T) {
		if _, _, err := runThresholds(t, reports, file); !errors.Is(err, extraction.ErrNoReport) {
			t.Errorf("no report: %v", err)
		}
	})
	t.Run("a dirty report is no baseline", func(t *testing.T) {
		writeTestReport(t, reports, "2026-12-01T09:00:00Z", "aaaaaaaaaaaaaaaa", true, 2)
		if _, _, err := runThresholds(t, reports, file); !errors.Is(err, extraction.ErrDirtyBaseline) {
			t.Errorf("a dirty report: %v", err)
		}
		if _, err := os.Stat(file); err == nil {
			t.Error("a thresholds file was written from a dirty report")
		}
	})

	writeTestReport(t, reports, "2026-12-01T10:00:00Z", "bbbbbbbbbbbbbbbb", false, 2)
	t.Run("writes the file from the latest clean report", func(t *testing.T) {
		if _, _, err := runThresholds(t, reports, file, "--check"); err == nil {
			t.Error("--check with no file succeeded")
		}
		ok, out, err := runThresholds(t, reports, file)
		if err != nil || !ok || !strings.Contains(out, "wrote ") {
			t.Fatalf("%v %v %q", ok, err, out)
		}
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"/metrics/lines/all/bills: 2", "/metrics/lines/all/recall/n: 10", "max_worker_job_misses: 0", "Never edit by hand"} {
			if !strings.Contains(string(b), want) {
				t.Errorf("the file lacks %q:\n%s", want, b)
			}
		}
		if ok, out, err := runThresholds(t, reports, file, "--check"); err != nil || !ok {
			t.Errorf("--check: %v %v %q", ok, err, out)
		}
		if ok, out, err := runThresholds(t, reports, file); err != nil || !ok || !strings.Contains(out, "already") {
			t.Errorf("a second run: %v %v %q", ok, err, out)
		}
	})
	t.Run("a worse report is refused, and the file stays as it was", func(t *testing.T) {
		before, _ := os.ReadFile(file)
		writeTestReport(t, reports, "2026-12-01T12:00:00Z", "dddddddddddddddd", false, 1) // a bill dropped
		ok, out, err := runThresholds(t, reports, file)
		if !errors.Is(err, errLowered) || ok {
			t.Fatalf("a worse report: %v %v", ok, err)
		}
		if !strings.Contains(out, "a pinned denominator changed") || !strings.Contains(out, "the floor would fall") {
			t.Errorf("the refusal doesn't say why:\n%s", out)
		}
		if after, _ := os.ReadFile(file); !bytes.Equal(before, after) {
			t.Error("the thresholds file changed")
		}
		// And the file no longer matches what the latest report makes.
		if ok, _, err := runThresholds(t, reports, file, "--check"); err != nil || ok {
			t.Errorf("--check against a worse latest report: %v %v", ok, err)
		}
	})
}
