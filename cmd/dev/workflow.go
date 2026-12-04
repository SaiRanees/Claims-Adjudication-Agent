package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
)

// The dev half through the workflow (docs/plan/week-6.md, session 4): internal/api's
// TestTheDevHalfThroughTheWorkflow, which runs only when TEST_DEV_HALF names the modes, and,
// with -export, the step-limit test, both exporting the histories the replay test reads
// (ADR 0023). The names match internal/api and internal/workflow.
const (
	devHalfVar        = "TEST_DEV_HALF"
	exportHistoryVar  = "TEST_EXPORT_HISTORIES"
	devHalfTest       = "TestTheDevHalfThroughTheWorkflow"
	stepLimitTest     = "TestALoopAtItsTurnLimitRoutesWithStepLimit"
	devHalfTimeout    = "4h"
	devHalfAPIPackage = "./internal/api"
)

// errAppRunning is the dev-half run asked to start beside the app's relay or worker, which
// would start the run's claims on the app's own queue.
var errAppRunning = errors.New("the app's relay or worker is running, and would deliver the run's claims to the app's own queue; " +
	"stop them first with `go run ./cmd/dev down` and `go run ./cmd/dev up`")

// workflowDevHalf runs every seeded dev claim through the API, the outbox and ClaimWorkflow on a
// replay client in the named modes (single, loop or both; both by default) and compares each
// with the end-to-end eval. With -export it also exports the committed histories, which needs a
// clean tree and refuses to overwrite one.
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
	mode, export := "both", false
	for _, a := range args {
		switch {
		case a == "-export" || a == "--export":
			export = true
		case slices.Contains([]string{"single", "loop", "both"}, a):
			mode = a
		default:
			return nil, nil, fmt.Errorf("workflow-dev-half takes single, loop or both, and -export; not %q", a)
		}
	}
	env := map[string]string{devHalfVar: mode}
	run := devHalfTest
	if export {
		if mode != "both" {
			return nil, nil, errors.New("-export runs both modes, so every history comes from one run on a clean tree")
		}
		env[exportHistoryVar] = "1"
		run = devHalfTest + "|" + stepLimitTest
	}
	return env, []string{"-timeout", devHalfTimeout, "-v", "-run", "^(" + run + ")$", devHalfAPIPackage}, nil
}
