package workflow_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/pipeline"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/workflow"
)

const runID = "01931111-2222-7333-8444-0000000000e1"

// loopSteps is a fake for the agent loop's steps, recorded in the trace: turn n makes calls[n-1]
// calls, the last call of turn n answers end[n], and turn malformed can't be answered.
type loopSteps struct {
	*trace
	mode      string
	maxTurns  int
	calls     []int
	end       map[int]string
	malformed int
	noCover   bool // StartAgent finds no policy year for the admission
}

func (l *loopSteps) Mode(context.Context) (string, error) { return l.mode, nil }

func (l *loopSteps) StartAgent(ctx context.Context, _ uuid.UUID) (pipeline.AgentStart, error) {
	if l.noCover {
		return pipeline.AgentStart{}, l.rec(ctx, "start")
	}
	return pipeline.AgentStart{RunID: runID, MaxTurns: l.maxTurns}, l.rec(ctx, "start")
}

func (l *loopSteps) AgentTurn(ctx context.Context, _, run uuid.UUID, n int) (pipeline.AgentTurnSummary, error) {
	if run.String() != runID {
		return pipeline.AgentTurnSummary{}, fmt.Errorf("run %s", run)
	}
	s := pipeline.AgentTurnSummary{Malformed: n == l.malformed}
	if n <= len(l.calls) {
		s.Calls = l.calls[n-1]
	}
	return s, l.rec(ctx, fmt.Sprintf("turn %d", n))
}

func (l *loopSteps) AgentTool(ctx context.Context, _, _ uuid.UUID, n, i int) (pipeline.AgentToolSummary, error) {
	s := pipeline.AgentToolSummary{}
	if i == l.calls[n-1]-1 {
		s.End = l.end[n]
	}
	return s, l.rec(ctx, fmt.Sprintf("tool %d.%d", n, i))
}

func (l *loopSteps) FinishAgent(ctx context.Context, _, _ uuid.UUID) error {
	return l.rec(ctx, "finish")
}

// loopEnv is a workflow environment whose agent steps are l's, with one file uploaded and the
// claim submitted an hour in.
func loopEnv(l *loopSteps) *testsuite.TestWorkflowEnvironment {
	l.trace = &trace{files: []string{docA}}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetWorkerOptions(worker.Options{DeadlockDetectionTimeout: 10 * time.Second})
	env.RegisterActivity(&workflow.Activities{Checker: &checker{}, Steps: l.trace, Agent: l})
	env.RegisterActivity(&workflow.ModelActivities{Classifier: l.trace, Extractor: l.trace, Lines: l.trace, Loop: l})
	reviewer(env, l.trace)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.SignalDocumentUploaded, uploaded("e-a", docA))
		env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "e-submitted"})
	}, time.Hour)
	return env
}

// In loop mode the agent step is the loop: a turn on the model queue, then one tool answer per
// call on the claims queue, until a turn's last answer ends the run or a turn can't be
// answered; then the run's classification is stored and the claim adjudicated. Single mode
// never touches the loop.
func TestTheWorkflowRunsTheLoopInLoopMode(t *testing.T) {
	tests := []struct {
		name  string
		steps *loopSteps
		want  []string
	}{
		{
			name:  "a submission on turn 2",
			steps: &loopSteps{mode: pipeline.AgentModeLoop, maxTurns: 12, calls: []int{2, 1}, end: map[int]string{2: "submitted"}},
			want:  []string{"start", "turn 1", "tool 1.0", "tool 1.1", "turn 2", "tool 2.0", "finish", "adjudicate"},
		},
		{
			name:  "the turn limit",
			steps: &loopSteps{mode: pipeline.AgentModeLoop, maxTurns: 2, calls: []int{1, 1}, end: map[int]string{2: "turn_limit"}},
			want:  []string{"start", "turn 1", "tool 1.0", "turn 2", "tool 2.0", "finish", "adjudicate"},
		},
		{
			name:  "a turn the loop can't answer",
			steps: &loopSteps{mode: pipeline.AgentModeLoop, maxTurns: 12, calls: []int{1, 0}, malformed: 2},
			want:  []string{"start", "turn 1", "tool 1.0", "turn 2", "finish", "adjudicate"},
		},
		{
			name:  "a claim no policy year covers",
			steps: &loopSteps{mode: pipeline.AgentModeLoop, noCover: true},
			want:  []string{"start", "adjudicate"},
		},
		{
			name:  "single mode",
			steps: &loopSteps{mode: pipeline.AgentModeSingle},
			want:  []string{"lines", "adjudicate"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := loopEnv(tt.steps)
			env.ExecuteWorkflow(workflow.ClaimWorkflow, start())
			if err := env.GetWorkflowError(); err != nil || !env.IsWorkflowCompleted() {
				t.Fatalf("completed %v, error %v", env.IsWorkflowCompleted(), err)
			}
			all := tt.steps.seen()
			i := slices.Index(all, "check")
			if i < 0 {
				t.Fatalf("no packet check in %q", all)
			}
			got := all[i+1:]
			if !slices.Equal(got, tt.want) {
				t.Errorf("steps %q, want %q", got, tt.want)
			}
			claimsQueue := tt.steps.queue("adjudicate")
			for _, step := range got {
				want := claimsQueue
				if step == "lines" || strings.HasPrefix(step, "turn ") {
					want = workflow.ModelTaskQueue(claimsQueue)
				}
				if q := tt.steps.queue(step); q != want {
					t.Errorf("%s ran on %q, want %q", step, q, want)
				}
			}
		})
	}
}

// A run that goes past its turn limit with no end is refused by the workflow too: the claim
// fails as permanent rather than looping on.
func TestTheWorkflowStopsALoopPastItsLimit(t *testing.T) {
	l := &loopSteps{mode: pipeline.AgentModeLoop, maxTurns: 2, calls: []int{1, 1, 1}}
	env := loopEnv(l)
	env.ExecuteWorkflow(workflow.ClaimWorkflow, start())
	if env.GetWorkflowError() == nil {
		t.Fatal("a loop past its limit completed")
	}
	got := l.seen()
	if slices.Contains(got, "turn 3") || !slices.Contains(got, "fail permanent") {
		t.Errorf("steps %q, want no third turn and the claim failed as permanent", got)
	}
}
