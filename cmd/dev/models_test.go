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
