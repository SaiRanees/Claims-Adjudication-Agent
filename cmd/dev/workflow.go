package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
)

// The dev half through the workflow (docs/plan/week-6.md, session 4): internal/api's
// TestTheDevHalfThroughTheWorkflow, which runs only when TEST_DEV_HALF names the modes. Its
// histories, and the step-limit test's, were exported once, on 4 December (ADR 0023), when the
// workflow ended at in_review. Since the review-decision marker it waits there for a reviewer and
// never completes, so the run exports nothing more: new histories come from workflow-review
// -export. The names match internal/api and internal/workflow.
const (
	devHalfVar        = "TEST_DEV_HALF"
	exportHistoryVar  = "TEST_EXPORT_HISTORIES"
	devHalfTest       = "TestTheDevHalfThroughTheWorkflow"
	devHalfTimeout    = "4h"
	devHalfAPIPackage = "./internal/api"
)

// errAppRunning is the dev-half run asked to start beside the app's relay or worker, which
// would start the run's claims on the app's own queue.
var errAppRunning = errors.New("the app's relay or worker is running, and would deliver the run's claims to the app's own queue; " +
	"stop them first with `go run ./cmd/dev down` and `go run ./cmd/dev up`")

// errDevHalfExported is workflow-dev-half -export, which can no longer write a history.
var errDevHalfExported = errors.New("the dev half's histories were exported on 4 December, and its workflows now wait at in_review " +
	"for a reviewer, so a run has nothing completed to export; `go run ./cmd/dev workflow-review -export` writes the review's history")

// workflowDevHalf runs every seeded dev claim through the API, the outbox and ClaimWorkflow on a
// replay client in the named modes (single, loop or both; both by default) and compares each
// with the end-to-end eval.
func workflowDevHalf(ctx context.Context, args []string) error {
	env, goArgs, err := devHalfArgs(args)
	if err != nil {
		return err
	}
	if len(runningServices(ctx)) > 0 {
		return errAppRunning
	}
	for k, v := range env {
		if err := os.Setenv(k, v); err != nil {
			return err
		}
	}
	fmt.Fprintln(os.Stderr, "note: run it with otel-lgtm stopped (`docker compose stop otel-lgtm`) on this 8 GB machine.")
	return test(ctx, goArgs)
}

// devHalfArgs reads the task's arguments into the environment and go test arguments it runs.
func devHalfArgs(args []string) (map[string]string, []string, error) {
	mode := "both"
	for _, a := range args {
		switch {
		case a == "-export" || a == "--export":
			return nil, nil, errDevHalfExported
		case slices.Contains([]string{"single", "loop", "both"}, a):
			mode = a
		default:
			return nil, nil, fmt.Errorf("workflow-dev-half takes single, loop or both; not %q", a)
		}
	}
	return map[string]string{devHalfVar: mode}, []string{"-timeout", devHalfTimeout, "-v", "-run", "^(" + devHalfTest + ")$", devHalfAPIPackage}, nil
}

// reviewTests are internal/api's review tests on the stack (docs/plan/week-6.md): the acceptance
// test (sessions 5 and 6: one packet through the workflow to in_review, an override, version 2
// and its approval, to decided with its ledger entries) and the balance_changed branch (two
// claims on one policy year; the second's finalize finds the cover spent and routes version 2,
// which its approval pays). Each runs on a policy year of its own.
var reviewTests = []string{"TestAReviewerDecidesAClaimThroughTheWorkflow", "TestABalanceChangedClaimGoesBackToAPerson",
	"TestAClaimMissingAFileIsAskedForItAndResubmitted", "TestAClaimNeverAnsweredGoesOnAtTheDeadline"}

// workflowReview runs the review tests on the stack, and with -export writes the history of each
// decided workflow not already exported, which the replay test reads (ADR 0023). The dev half's
// histories end at in_review and were exported before decisions existed; these carry the
// review-decision marker, the signals, the recompute and the finalize.
func workflowReview(ctx context.Context, args []string) error {
	env, goArgs, err := reviewArgs(args)
	if err != nil {
		return err
	}
	if len(runningServices(ctx)) > 0 {
		return errAppRunning
	}
	for k, v := range env {
		if err := os.Setenv(k, v); err != nil {
			return err
		}
	}
	return test(ctx, goArgs)
}

// reviewArgs reads workflow-review's arguments into the environment and go test arguments it runs.
func reviewArgs(args []string) (map[string]string, []string, error) {
	env := map[string]string{}
	for _, a := range args {
		if a != "-export" && a != "--export" {
			return nil, nil, fmt.Errorf("workflow-review takes only -export; not %q", a)
		}
		env[exportHistoryVar] = "1"
	}
	return env, []string{"-timeout", "30m", "-v", "-run", "^(" + strings.Join(reviewTests, "|") + ")$", devHalfAPIPackage}, nil
}
