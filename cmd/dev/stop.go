package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
)

// `dev stop-test-workflows` (ADR 0026). Stack tests, and a relay that didn't yet skip test
// claims, leave ClaimWorkflows running on a long-lived stack. This lists the running ones whose
// claim a test principal created and, only with -yes, terminates them. It reads Postgres and
// Temporal and writes no row.

// runningClaimWorkflows is the visibility query for every ClaimWorkflow still running.
const runningClaimWorkflows = `WorkflowType = "ClaimWorkflow" AND ExecutionStatus = "Running"`

// execution is one running workflow.
type execution struct{ workflowID, runID string }

// workflows is the part of a Temporal client stopRuns uses.
type workflows interface {
	ListWorkflow(ctx context.Context, req *workflowservice.ListWorkflowExecutionsRequest) (*workflowservice.ListWorkflowExecutionsResponse, error)
	TerminateWorkflow(ctx context.Context, workflowID, runID, reason string, details ...any) error
}

var _ workflows = client.Client(nil)

// stopArgs reads the task's arguments: none counts, -yes terminates.
func stopArgs(args []string) (bool, error) {
	switch {
	case len(args) == 0:
		return false, nil
	case len(args) == 1 && (args[0] == "-yes" || args[0] == "--yes"):
		return true, nil
	}
	return false, fmt.Errorf("stop-test-workflows takes only -yes, not %q", strings.Join(args, " "))
}

// testRuns keeps the executions whose workflow ID is claim-<id> of one of testClaims.
func testRuns(running []execution, testClaims []uuid.UUID) []execution {
	ids := make(map[string]bool, len(testClaims))
	for _, id := range testClaims {
		ids["claim-"+id.String()] = true
	}
	return slices.DeleteFunc(slices.Clone(running), func(e execution) bool { return !ids[e.workflowID] })
}

// stopRuns writes how many of testClaims' workflows are running and, with yes, terminates them.
// One that closed in the meantime is left as it is.
func stopRuns(ctx context.Context, tc workflows, testClaims []uuid.UUID, yes bool, out io.Writer) error {
	var running []execution
	var page []byte
	for {
		resp, err := tc.ListWorkflow(ctx, &workflowservice.ListWorkflowExecutionsRequest{Query: runningClaimWorkflows, NextPageToken: page})
		if err != nil {
			return fmt.Errorf("listing running workflows: %w", err)
		}
		for _, e := range resp.GetExecutions() {
			running = append(running, execution{e.GetExecution().GetWorkflowId(), e.GetExecution().GetRunId()})
		}
		if page = resp.GetNextPageToken(); len(page) == 0 {
			break
		}
	}
	found := testRuns(running, testClaims)
	if _, err := fmt.Fprintf(out, "%d of %d running claim workflows belong to test claims.\n", len(found), len(running)); err != nil {
		return err
	}
	if !yes {
		if len(found) > 0 {
			_, err := fmt.Fprintln(out, "Nothing was changed. `go run ./cmd/dev stop-test-workflows -yes` terminates them.")
			return err
		}
		return nil
	}
	terminated := 0
	for _, e := range found {
		err := tc.TerminateWorkflow(ctx, e.workflowID, e.runID, "a test claim's workflow (dev stop-test-workflows)")
		var gone *serviceerror.NotFound
		if errors.As(err, &gone) {
			continue
		}
		if err != nil {
			return fmt.Errorf("terminating %s after %d others: %w", e.workflowID, terminated, err)
		}
		terminated++
	}
	_, err := fmt.Fprintf(out, "Terminated %d. No row was deleted.\n", terminated)
	return err
}

// stopTestWorkflows runs against the local stack only: Postgres as claims_app, and Temporal's
// claims namespace.
func stopTestWorkflows(ctx context.Context, args []string) error {
	yes, err := stopArgs(args)
	if err != nil {
		return err
	}
	if err := ensureEnv(); err != nil {
		return err
	}
	env, err := readEnvFile(".env")
	if err != nil {
		return err
	}
	dsn := localTestEnv(env, func(string) bool { return false })["TEST_DATABASE_URL"]
	if dsn == "" {
		return errors.New("CLAIMS_APP_PASSWORD isn't set in .env")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("reaching the local database (is the stack up?): %w", err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	rows, err := conn.Query(ctx, `SELECT id FROM claims WHERE starts_with(created_by, $1)`, platform.TestPrincipalPrefix)
	if err != nil {
		return fmt.Errorf("reading the test claims: %w", err)
	}
	testClaims, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return fmt.Errorf("reading the test claims: %w", err)
	}
	tc, err := platform.DialTemporal(ctx, platform.TemporalConfig{Address: localTemporal, Namespace: "claims"},
		platform.NewLogger(os.Stderr, slog.LevelWarn))
	if err != nil {
		return err
	}
	defer tc.Close()
	return stopRuns(ctx, tc, testClaims, yes, os.Stdout)
}
