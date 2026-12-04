package workflow_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/workflow"
)

// stalledClassifier stands in for a ClassifyFile that is waiting out a 429 or a 503: it does
// nothing for wait, then succeeds, and never calls a heartbeat itself. Whatever heartbeats the
// activity sends come from the activity wrapper, not from the step.
type stalledClassifier struct {
	wait  time.Duration
	calls atomic.Int32
}

func (s *stalledClassifier) ClassifyFile(ctx context.Context, _, _ uuid.UUID) error {
	s.calls.Add(1)
	select {
	case <-time.After(s.wait):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// stalledRun runs a claim whose one file's classification stalls for wait, with the heartbeat
// shortened to every and timeout. It returns the workflow's error and how many heartbeats
// Temporal received.
func stalledRun(t *testing.T, every, timeout, wait time.Duration) (int32, *stalledClassifier, error) {
	t.Helper()
	defer workflow.SetHeartbeatForTest(every, timeout)()

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetWorkerOptions(worker.Options{DeadlockDetectionTimeout: 10 * time.Second})
	tr := &trace{files: []string{docA}}
	slow := &stalledClassifier{wait: wait}
	env.RegisterActivity(&workflow.Activities{Checker: &checker{}, Steps: tr})
	env.RegisterActivity(&workflow.ModelActivities{Classifier: slow, Lines: tr})
	reviewer(env, tr)
	var beats atomic.Int32
	env.SetOnActivityHeartbeatListener(func(*activity.Info, converter.EncodedValues) { beats.Add(1) })
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "e-submitted"})
	}, time.Hour)
	env.ExecuteWorkflow(workflow.ClaimWorkflow, start())
	if !env.IsWorkflowCompleted() {
		t.Fatal("the workflow didn't complete")
	}
	return beats.Load(), slow, env.GetWorkflowError()
}

// A classification held up by a rate limit, or an outage, for far longer than the heartbeat
// timeout isn't taken for a dead worker: the activity heartbeats on its own while it waits. The
// production timeout is two minutes and the test environment measures it in wall time, so the
// test shortens both it and the interval, and stalls for four times the timeout.
func TestAStalledClassificationKeepsHeartbeating(t *testing.T) {
	beats, slow, err := stalledRun(t, 40*time.Millisecond, 500*time.Millisecond, 2*time.Second)
	if err != nil {
		t.Fatalf("a stalled classification that heartbeats failed the workflow: %v", err)
	}
	if n := slow.calls.Load(); n != 1 {
		t.Errorf("the classification ran %d times, want once: Temporal gave up on a live step", n)
	}
	// The SDK sends at most one in 0.8 of the timeout, 400ms, so a 2 second wait sends several.
	if beats < 3 {
		t.Errorf("Temporal received %d heartbeats during a 2 second stall, want at least 3", beats)
	}
}

// The negative control: with the heartbeat interval too long to fire during the stall, the same
// stall times out. If this passed, the test above would prove nothing about the heartbeats.
func TestAStalledClassificationWithoutHeartbeatsTimesOut(t *testing.T) {
	_, _, err := stalledRun(t, time.Hour, 200*time.Millisecond, time.Second)
	if err == nil {
		t.Fatal("a stall longer than the heartbeat timeout, with no heartbeats, didn't fail the workflow")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "heartbeat") {
		t.Errorf("the workflow failed with %v, want a heartbeat timeout", err)
	}
}
