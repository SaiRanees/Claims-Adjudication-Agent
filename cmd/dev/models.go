package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// modelKeyVar is the model provider's key (ADR 0016). It lives only in .env,
// which git ignores, and reaches only the live and record runs this file
// starts: never `dev test`, never CI, and never a log line.
const modelKeyVar = "GEMINI_API_KEY"

// smokeRun is the go test command line for the live smoke tests: record any
// missing smoke cassette, then make one live call per job.
var smokeRun = []string{
	"test", "-tags", "live", "-count=1", "-v",
	"-run", "^(TestRecordSmoke|TestLiveSmoke)$",
	"./internal/extraction/",
}

// recordPagesRun records page classification on the dev half. It calls
// only for pages without a cassette, so a run stopped by the day's limit
// continues where it stopped when it runs again. No timeout: the free
// tier's 15 a minute make a full pass take over half an hour.
var recordPagesRun = []string{
	"test", "-tags", "live", "-count=1", "-v", "-timeout", "0",
	"-run", "^TestRecordClassification$",
	"./evals/extraction/",
}

// recordLinesRun records line-item extraction on the dev half, the job's
// model on every bill and each compare variant on the first ten, calling
// only for requests without a cassette. No timeout, as for record-pages.
var recordLinesRun = []string{
	"test", "-tags", "live", "-count=1", "-v", "-timeout", "0",
	"-run", "^TestRecordLineItems$",
	"./evals/extraction/",
}

// evalExtraction runs go run ./cmd/evalrunner extraction with the task's
// arguments, passing the key from .env only to a record or live run, so a
// replay never has it.
func evalExtraction(ctx context.Context, args []string) error {
	if callsModel(args) {
		if err := useModelKey(ctx); err != nil {
			return err
		}
	}
	return run(ctx, nil, "go", append([]string{"run", "./cmd/evalrunner", "extraction"}, args...)...)
}

// callsModel reports whether the eval's arguments ask for a record or live
// run: --mode record, --mode=live and the like.
func callsModel(args []string) bool {
	for i, a := range args {
		if !strings.HasPrefix(a, "-") {
			continue
		}
		v, ok := strings.CutPrefix(strings.TrimLeft(a, "-"), "mode")
		switch {
		case !ok:
			continue
		case v == "" && i+1 < len(args):
			v = args[i+1]
		default:
			v = strings.TrimPrefix(v, "=")
		}
		if v == "record" || v == "live" {
			return true
		}
	}
	return false
}

// recordLines runs the line-item record with the key from .env.
func recordLines(ctx context.Context, _ []string) error {
	if err := useModelKey(ctx); err != nil {
		return err
	}
	return run(ctx, nil, "go", recordLinesRun...)
}

// recordFactsRun records the claim-facts job on the dev half's discharge
// summaries, calling only for requests without a cassette. No timeout, as for
// record-pages.
var recordFactsRun = []string{
	"test", "-tags", "live", "-count=1", "-v", "-timeout", "0",
	"-run", "^TestRecordClaimFacts$",
	"./evals/extraction/",
}

// recordFacts runs the claim-facts record with the key from .env.
func recordFacts(ctx context.Context, _ []string) error {
	if err := useModelKey(ctx); err != nil {
		return err
	}
	return run(ctx, nil, "go", recordFactsRun...)
}

// recordClassifierRun records the line classifier on the dev half's 57 claims,
// calling only for requests without a cassette, so a run stopped by the day's
// limit continues where it stopped. No timeout, as for record-pages.
var recordClassifierRun = []string{
	"test", "-tags", "live", "-count=1", "-v", "-timeout", "0",
	"-run", "^TestRecordLineClassifier$",
	"./evals/extraction/",
}

// recordClassifier runs the line-classifier record with the key from .env. It
// refuses while the app's worker runs, like every task that calls a model.
func recordClassifier(ctx context.Context, _ []string) error {
	if err := useModelKey(ctx); err != nil {
		return err
	}
	return run(ctx, nil, "go", recordClassifierRun...)
}

// liveClassifierRun classifies dev-half claims live, writing nothing: the loop
// for iterating on the classifier's prompt before it is recorded.
var liveClassifierRun = []string{
	"test", "-tags", "live", "-count=1", "-v", "-timeout", "0",
	"-run", "^TestLiveLineClassifier$",
	"./evals/extraction/",
}

// liveClassifier runs the classifier on the dev-half claims named as arguments
// (the first five without any), writing no cassette. It refuses while the
// app's worker runs, like every task that calls a model.
func liveClassifier(ctx context.Context, args []string) error {
	if err := useModelKey(ctx); err != nil {
		return err
	}
	if len(args) > 0 {
		if err := os.Setenv("CLASSIFIER_PACKETS", strings.Join(args, ",")); err != nil {
			return err
		}
	}
	return run(ctx, nil, "go", liveClassifierRun...)
}

// recordFixturesRun records each fixture's calls into its own cassette
// directory, never the dev half's, calling only for requests without a
// cassette.
var recordFixturesRun = []string{
	"test", "-tags", "live", "-count=1", "-v", "-timeout", "0",
	"-run", "^TestRecordFixtures$",
	"./evals/extraction/",
}

// recordFixtures runs the fixtures' record with the key from .env.
func recordFixtures(ctx context.Context, _ []string) error {
	if err := useModelKey(ctx); err != nil {
		return err
	}
	return run(ctx, nil, "go", recordFixturesRun...)
}

// recordAdversarialRun records the adversarial set's dev half in both agent modes into
// evals/extraction/adversarial/cassettes, calling only for requests without a cassette, so a run
// stopped by the day's limit continues by replaying what it has. No timeout, as for record-pages.
var recordAdversarialRun = []string{
	"test", "-tags", "live", "-count=1", "-v", "-timeout", "0",
	"-run", "^TestRecordAdversarial$",
	"./evals/extraction/",
}

// treeStatus is `git status --porcelain`; tests replace it.
var treeStatus = func(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "git", "status", "--porcelain").Output()
	return string(out), err
}

// refuseDirtyTree holds a recording to a clean tree, so its cassettes name a commit.
func refuseDirtyTree(ctx context.Context) error {
	status, err := treeStatus(ctx)
	if err != nil {
		return fmt.Errorf("git status: %w", err)
	}
	if strings.TrimSpace(status) != "" {
		return fmt.Errorf("record from a clean tree (CLAUDE.md, rule 9); commit first, the cassettes of an earlier run included:\n%s", status)
	}
	return nil
}

// recordAdversarial records the adversarial set with the key from .env.
func recordAdversarial(ctx context.Context, _ []string) error {
	if err := refuseDirtyTree(ctx); err != nil {
		return err
	}
	if err := useModelKey(ctx); err != nil {
		return err
	}
	return run(ctx, nil, "go", recordAdversarialRun...)
}

// recordDegradedRun records the degraded set's dev half in both agent modes into
// evals/extraction/degraded/cassettes, calling only for requests without a cassette, as
// record-adversarial does (week 8, session 3; ADR 0028).
var recordDegradedRun = []string{
	"test", "-tags", "live", "-count=1", "-v", "-timeout", "0",
	"-run", "^TestRecordDegraded$",
	"./evals/extraction/",
}

// degradedPacketsVar names the packets to record, which the test reads.
const degradedPacketsVar = "DEGRADED_PACKETS"

// recordDegraded records the degraded set with the key from .env, from a clean tree and with the
// worker stopped. Named packets, such as the first live one, limit it; none records the whole dev
// half. A name outside the dev half is refused by the test before any model call.
func recordDegraded(ctx context.Context, args []string) error {
	if err := refuseDirtyTree(ctx); err != nil {
		return err
	}
	if err := useModelKey(ctx); err != nil {
		return err
	}
	if len(args) > 0 {
		if err := os.Setenv(degradedPacketsVar, strings.Join(args, ",")); err != nil {
			return err
		}
	}
	return run(ctx, nil, "go", recordDegradedRun...)
}

// recordPages runs the classification record with the key from .env.
func recordPages(ctx context.Context, _ []string) error {
	if err := useModelKey(ctx); err != nil {
		return err
	}
	return run(ctx, nil, "go", recordPagesRun...)
}

// loopProofRun is session 5's function-calling proof (docs/plan/week-5.md): up to three live
// turns of the agent loop on flash-lite with every call required, writing nothing.
var loopProofRun = []string{
	"test", "-tags", "live", "-count=1", "-v",
	"-run", "^TestLiveLoopProof$",
	"./internal/agent/",
}

// loopProof runs the function-calling proof with the key from .env.
func loopProof(ctx context.Context, _ []string) error {
	if err := useModelKey(ctx); err != nil {
		return err
	}
	return run(ctx, nil, "go", loopProofRun...)
}

// recordLoopRun records the agent loop on the dev half's 57 claims, calling only for turns
// without a cassette, so a run stopped by the day's limit resumes by replaying the turns it has.
// No timeout, as for record-pages.
var recordLoopRun = []string{
	"test", "-tags", "live", "-count=1", "-v", "-timeout", "0",
	"-run", "^TestRecordAgentLoop$",
	"./evals/extraction/",
}

// recordLoop runs the loop's record with the key from .env. It refuses while the app's worker
// runs, like every task that calls a model.
func recordLoop(ctx context.Context, _ []string) error {
	if err := useModelKey(ctx); err != nil {
		return err
	}
	return run(ctx, nil, "go", recordLoopRun...)
}

// liveLoopRun runs the loop live on named dev-half claims, writing nothing: the loop for
// iterating on its prompt before the recording.
var liveLoopRun = []string{
	"test", "-tags", "live", "-count=1", "-v", "-timeout", "0",
	"-run", "^TestLiveAgentLoop$",
	"./evals/extraction/",
}

// liveLoop runs the loop live on the dev-half claims named as arguments, writing no cassette.
func liveLoop(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("name the dev-half claims to run, such as seeded-medical-01")
	}
	if err := useModelKey(ctx); err != nil {
		return err
	}
	if err := os.Setenv("LOOP_PACKETS", strings.Join(args, ",")); err != nil {
		return err
	}
	return run(ctx, nil, "go", liveLoopRun...)
}

// smoke runs the live smoke tests with the key from .env.
func smoke(ctx context.Context, _ []string) error {
	if err := useModelKey(ctx); err != nil {
		return err
	}
	return run(ctx, nil, "go", smokeRun...)
}

// workerContainer is the app profile's worker, which keeps the day's request
// count in out/llm-usage.json and classifies a claim's pages.
const workerContainer = "claims-agent-worker-1"

// errWorkerRunning is a model task asked to start beside the app's worker.
var errWorkerRunning = fmt.Errorf("the app profile's worker container (%s) is running. It and this task would each "+
	"count the day's model requests in out/llm-usage.json and neither sees the other's, so together they can pass the "+
	"free tier's limit. Stop it first with `docker compose --profile app stop worker`, or `go run ./cmd/dev down`", workerContainer)

// runningServices is how the model tasks learn what runs; tests replace it.
var runningServices = runningAppServices

// refuseWhileWorkerRuns stops a task that calls a model from starting while the worker
// container runs (docs/plan/week-4.md, "One quota, one count"). Without Docker nothing is
// found running, so it never blocks a machine that has none.
func refuseWhileWorkerRuns(ctx context.Context) error {
	if slices.Contains(runningServices(ctx), "worker") {
		return errWorkerRunning
	}
	return nil
}

// useModelKey puts the key from .env into this process's environment, so
// the go test it starts inherits it. The key is never printed: run prints
// only the command line. A key already in the environment is used as it is.
// It refuses while the app's worker runs, since a model task shares the
// worker's one daily count.
func useModelKey(ctx context.Context) error {
	if err := refuseWhileWorkerRuns(ctx); err != nil {
		return err
	}
	if os.Getenv(modelKeyVar) != "" {
		return nil
	}
	content, err := os.ReadFile(".env")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	key := parseEnv(string(content))[modelKeyVar]
	if key == "" {
		return fmt.Errorf("set %s in .env: a Google AI Studio key on a project with no billing (ADR 0016)", modelKeyVar)
	}
	return os.Setenv(modelKeyVar, key)
}
