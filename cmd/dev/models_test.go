package main

import (
	"context"
	"strings"
	"testing"
)

// TestCallsModel: the eval gets the key only for a record or live run.
func TestCallsModel(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"--check"}, false},
		{[]string{"--mode", "replay"}, false},
		{[]string{"--mode", "record"}, true},
		{[]string{"-mode", "live"}, true},
		{[]string{"--mode=live"}, true},
		{[]string{"--mode=replay", "record"}, false},
		{[]string{"--half", "dev", "--mode"}, false},
		{[]string{"mode", "live"}, false},
	} {
		if got := callsModel(tc.args); got != tc.want {
			t.Errorf("callsModel(%q) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

// TestRecordAdversarialStartsOnlyWhenItMay: the adversarial cassettes are recorded from a clean
// tree (CLAUDE.md, rule 9) and never beside the worker. Both refusals come before any model call.
func TestRecordAdversarialStartsOnlyWhenItMay(t *testing.T) {
	t.Setenv(modelKeyVar, "a-key-that-is-not-used")
	defer func(f func(context.Context) []string) { runningServices = f }(runningServices)
	defer func(f func(context.Context) (string, error)) { treeStatus = f }(treeStatus)

	for _, tc := range []struct {
		name    string
		status  string
		running []string
		want    string
	}{
		{"an uncommitted change", " M evals/extraction/adversarial.go\n", nil, "clean tree"},
		{"an untracked cassette", "?? evals/extraction/adversarial/cassettes/x.json\n", nil, "clean tree"},
		{"the worker runs", "", []string{"worker"}, workerContainer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			treeStatus = func(context.Context) (string, error) { return tc.status, nil }
			runningServices = func(context.Context) []string { return tc.running }
			err := recordAdversarial(context.Background(), nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("recordAdversarial = %v, want a refusal naming %q", err, tc.want)
			}
		})
	}
	treeStatus = func(context.Context) (string, error) { return "", nil }
	if err := refuseDirtyTree(context.Background()); err != nil {
		t.Errorf("a clean tree is refused: %v", err)
	}
	if got := strings.Join(recordAdversarialRun, " "); !strings.Contains(got, "-tags live") ||
		!strings.Contains(got, "-run ^TestRecordAdversarial$ ./evals/extraction/") {
		t.Errorf("record-adversarial runs %q", got)
	}
}

// TestModelTasksRefuseWhileTheWorkerRuns: a record, smoke or live eval task never starts beside
// the app's worker, which counts the same day's requests in the same file, and the refusal names
// the container. Without the worker (or without Docker) they start as before.
func TestModelTasksRefuseWhileTheWorkerRuns(t *testing.T) {
	t.Setenv(modelKeyVar, "a-key-that-is-not-used") // useModelKey then needs nothing from .env
	defer func(f func(context.Context) []string) { runningServices = f }(runningServices)

	for _, tc := range []struct {
		name    string
		running []string
		refused bool
	}{
		{"nothing runs", nil, false},
		{"only the relay runs", []string{"relay"}, false},
		{"the worker runs", []string{"worker"}, true},
		{"the relay and the worker run", []string{"relay", "worker"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runningServices = func(context.Context) []string { return tc.running }
			err := useModelKey(context.Background())
			if tc.refused != (err != nil) {
				t.Fatalf("useModelKey = %v, want refused %v", err, tc.refused)
			}
			if tc.refused && !strings.Contains(err.Error(), workerContainer) {
				t.Errorf("the refusal %q doesn't name %s", err, workerContainer)
			}
		})
	}
}

// TestRecordDegradedStartsOnlyWhenItMay: the degraded cassettes are recorded from a clean tree
// (CLAUDE.md, rule 9) and never beside the worker, and a named packet reaches the test through
// the environment. Both refusals come before any model call.
func TestRecordDegradedStartsOnlyWhenItMay(t *testing.T) {
	t.Setenv(modelKeyVar, "a-key-that-is-not-used")
	defer func(f func(context.Context) []string) { runningServices = f }(runningServices)
	defer func(f func(context.Context) (string, error)) { treeStatus = f }(treeStatus)

	for _, tc := range []struct {
		name    string
		status  string
		running []string
		want    string
	}{
		{"an uncommitted change", " M evals/extraction/degraded.go\n", nil, "clean tree"},
		{"an untracked cassette", "?? evals/extraction/degraded/cassettes/x.json\n", nil, "clean tree"},
		{"the worker runs", "", []string{"worker"}, workerContainer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			treeStatus = func(context.Context) (string, error) { return tc.status, nil }
			runningServices = func(context.Context) []string { return tc.running }
			err := recordDegraded(context.Background(), []string{"seeded-medical-09"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("recordDegraded = %v, want a refusal naming %q", err, tc.want)
			}
		})
	}
	if got := strings.Join(recordDegradedRun, " "); !strings.Contains(got, "-tags live") ||
		!strings.Contains(got, "-run ^TestRecordDegraded$ ./evals/extraction/") {
		t.Errorf("record-degraded runs %q", got)
	}
	if degradedPacketsVar != "DEGRADED_PACKETS" {
		t.Errorf("the packets variable is %q", degradedPacketsVar)
	}
}
