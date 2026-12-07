package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
)

func TestStopTestWorkflowsArguments(t *testing.T) {
	for _, tt := range []struct {
		args    []string
		yes, ok bool
	}{
		{nil, false, true},
		{[]string{"-yes"}, true, true},
		{[]string{"--yes"}, true, true},
		{[]string{"yes"}, false, false},
		{[]string{"-y"}, false, false},
		{[]string{"-yes", "-yes"}, false, false},
		{[]string{"claim-1"}, false, false},
	} {
		yes, err := stopArgs(tt.args)
		if yes != tt.yes || (err == nil) != tt.ok {
			t.Errorf("stopArgs(%q) = %v, %v; want %v, ok %v", tt.args, yes, err, tt.yes, tt.ok)
		}
	}
	task, err := lookup("stop-test-workflows", []string{"-yes"})
	if err != nil || task.args == "" {
		t.Errorf("the task: %+v, %v; it takes -yes", task, err)
	}
}

// TestOnlyTestClaimsWorkflowsAreStopped: a running workflow is chosen only when its ID is
// claim-<id> of a claim a test principal created.
func TestOnlyTestClaimsWorkflowsAreStopped(t *testing.T) {
	test, other := uuid.New(), uuid.New()
	running := []execution{
		{"claim-" + other.String(), "r1"},
		{"claim-" + test.String(), "r2"},
		{test.String(), "r3"},
		{"claim-" + test.String() + "-x", "r4"},
	}
	got := testRuns(running, []uuid.UUID{test})
	if want := []execution{{"claim-" + test.String(), "r2"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("chose %v, want %v", got, want)
	}
}

// TestStopRunsTerminatesOnlyWhenAsked starts a ClaimWorkflow of its own on a queue no worker
// polls, and hands stopRuns that claim's ID alone, so no other workflow on a shared stack is
// touched.
func TestStopRunsTerminatesOnlyWhenAsked(t *testing.T) {
	addr := os.Getenv("TEST_TEMPORAL_ADDRESS")
	if addr == "" {
		t.Skip("TEST_TEMPORAL_ADDRESS is not set; this test needs the stack's Temporal")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	tc, err := platform.DialTemporal(ctx, platform.TemporalConfig{Address: addr, Namespace: "claims"},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer tc.Close()
	claim := uuid.New()
	id := "claim-" + claim.String()
	run, err := tc.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: id, TaskQueue: "stop-test-" + uuid.NewString()}, "ClaimWorkflow")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tc.TerminateWorkflow(context.Background(), id, run.GetRunID(), "the test is over") })

	// The list of running workflows lags a start by a moment.
	var out strings.Builder
	for {
		out.Reset()
		if err := stopRuns(ctx, tc, []uuid.UUID{claim}, false, &out); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(out.String(), "1 ") {
			break
		}
		if ctx.Err() != nil {
			t.Fatalf("the workflow never showed as running: %s", out.String())
		}
		time.Sleep(200 * time.Millisecond)
	}
	status := func() enumspb.WorkflowExecutionStatus {
		d, err := tc.DescribeWorkflow(ctx, id, run.GetRunID())
		if err != nil {
			t.Fatal(err)
		}
		return d.Status
	}
	if got := status(); got != enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING {
		t.Fatalf("counting left the workflow %v", got)
	}
	out.Reset()
	if err := stopRuns(ctx, tc, []uuid.UUID{claim}, true, &out); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != enumspb.WORKFLOW_EXECUTION_STATUS_TERMINATED {
		t.Errorf("after -yes the workflow is %v: %s", got, out.String())
	}
}
