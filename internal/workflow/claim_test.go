package workflow_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/pipeline"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/workflow"
)

const (
	claimID   = "01931111-2222-7333-8444-555566667777"
	docA      = "01931111-2222-7333-8444-0000000000a1"
	docB      = "01931111-2222-7333-8444-0000000000b1"
	partBill  = "01931111-2222-7333-8444-0000000000c1"
	partFacts = "01931111-2222-7333-8444-0000000000d1"
)

// checker is a fake documents.Checker: it records each call, takes delay to answer, and
// fails with err when it's set.
type checker struct {
	mu       sync.Mutex
	checks   []string
	rejects  []string
	finished int
	delay    time.Duration
	err      error
}

func (c *checker) Check(_ context.Context, _, documentID uuid.UUID) (claims.Document, error) {
	c.mu.Lock()
	c.checks = append(c.checks, documentID.String())
	delay, err := c.delay, c.err
	c.mu.Unlock()
	time.Sleep(delay)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.finished++
	if err != nil {
		return claims.Document{}, err
	}
	return claims.Document{ID: documentID, Status: claims.DocumentAccepted}, nil
}

func (c *checker) Reject(_ context.Context, _, documentID uuid.UUID, reason claims.RejectionReason) (claims.Document, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rejects = append(c.rejects, documentID.String()+" "+string(reason))
	return claims.Document{ID: documentID, Status: claims.DocumentRejected, RejectionReason: &reason}, nil
}

func (c *checker) seen() (checks, rejects []string, finished int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.checks...), append([]string(nil), c.rejects...), c.finished
}

func newEnv(t *testing.T, c *checker) *testsuite.TestWorkflowEnvironment {
	t.Helper()
	return newEnvWith(t, c, &trace{files: []string{docA, docB}})
}

// newEnvWith is newEnv with the steps after the checks recorded in tr.
func newEnvWith(t *testing.T, c *checker, tr *trace) *testsuite.TestWorkflowEnvironment {
	t.Helper()
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	// The deadlock detector measures wall time, and its default of 1s fails the workflow
	// (TMPRL1101) whenever a busy machine leaves its goroutine unscheduled that long, as
	// it can under -race or alongside other test binaries. 10s still catches a real
	// deadlock.
	env.SetWorkerOptions(worker.Options{DeadlockDetectionTimeout: 10 * time.Second})
	env.RegisterActivity(&workflow.Activities{Checker: c, Steps: tr})
	env.RegisterActivity(&workflow.ModelActivities{Classifier: tr, Extractor: tr, Lines: tr})
	reviewer(env, tr)
	return env
}

// reviewer approves the first version as soon as it exists, unless the test decides itself
// (tr.onAdjudicated): the workflow then finalizes the claim and completes (ADR 0024).
func reviewer(env *testsuite.TestWorkflowEnvironment, tr *trace) {
	env.SetOnActivityCompletedListener(func(info *activity.Info, _ converter.EncodedValue, err error) {
		if err == nil && info.ActivityType.Name == "AdjudicateClaim" && tr.onAdjudicated == nil {
			env.SignalWorkflow(workflow.SignalReviewDecided, workflow.ReviewDecided{EventID: "event-approve", DecisionID: approval})
		}
		if err == nil && tr.onAdjudicated != nil {
			tr.onAdjudicated(env, info.ActivityType.Name)
		}
	})
}

// approval is the decision the default reviewer makes.
const approval = "01931111-2222-7333-8444-0000000000e1"

// trace is a fake for the steps after the checks and the classifier: it records each call
// in order, with the task queue it ran on, and fails the calls named in failures.
type trace struct {
	mu       sync.Mutex
	log      []string
	queues   map[string]string
	files    []string
	parts    []pipeline.ExtractionPart
	failures map[string]error
	attempts map[string]int
	// awaits is what AdjudicateClaim was told about the wait.
	awaits bool
	// decisions logs the decision steps, apart from log, by decision ID.
	decisions []string
	// outcomes are the decisions' outcomes by ID; a decision not listed is an approval.
	outcomes map[string]string
	// balanceChanged lists the approvals whose finalize opens a new version.
	balanceChanged map[string]bool
	// ask is what RequestDocuments answers; the zero value asks for nothing. docs logs the
	// missing-documents steps (RequestDocuments and DocumentsSatisfied), apart from log.
	ask  pipeline.DocumentsAsk
	docs []string
	// onAdjudicated, when set, replaces the default reviewer: it is called as each claims-queue
	// activity completes, and sends the test's own decisions.
	onAdjudicated func(env *testsuite.TestWorkflowEnvironment, activity string)
}

// decided records a decision step in decisions, apart from the steps' log.
func (tr *trace) decided(ctx context.Context, what string) error {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.queues == nil {
		tr.queues, tr.attempts = map[string]string{}, map[string]int{}
	}
	tr.decisions = append(tr.decisions, what)
	tr.queues[what] = activity.GetInfo(ctx).TaskQueue
	return nil
}

func (tr *trace) rec(ctx context.Context, what string) error {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.queues == nil {
		tr.queues, tr.attempts = map[string]string{}, map[string]int{}
	}
	tr.log = append(tr.log, what)
	tr.queues[what] = activity.GetInfo(ctx).TaskQueue
	tr.attempts[what]++
	return tr.failures[what]
}

func (tr *trace) seen() []string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return append([]string(nil), tr.log...)
}

func (tr *trace) tries(what string) int {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return tr.attempts[what]
}

func (tr *trace) queue(what string) string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return tr.queues[what]
}

func (tr *trace) BeginValidation(ctx context.Context, _ uuid.UUID) error { return tr.rec(ctx, "begin") }

func (tr *trace) AcceptedFiles(ctx context.Context, _ uuid.UUID) ([]uuid.UUID, error) {
	if err := tr.rec(ctx, "files"); err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, len(tr.files))
	for i, f := range tr.files {
		ids[i] = uuid.MustParse(f)
	}
	return ids, nil
}

func (tr *trace) PrepareFile(ctx context.Context, _, doc uuid.UUID) error {
	return tr.rec(ctx, "prepare "+doc.String())
}

func (tr *trace) ClassifyFile(ctx context.Context, _, doc uuid.UUID) error {
	return tr.rec(ctx, "classify "+doc.String())
}

func (tr *trace) GroupClaim(ctx context.Context, _ uuid.UUID) error { return tr.rec(ctx, "group") }

func (tr *trace) FailClaim(ctx context.Context, _ uuid.UUID, reason string) error {
	return tr.rec(ctx, "fail "+reason)
}

func (tr *trace) BeginExtraction(ctx context.Context, _ uuid.UUID) error {
	return tr.rec(ctx, "extracting")
}

func (tr *trace) ExtractionParts(ctx context.Context, _ uuid.UUID) ([]pipeline.ExtractionPart, error) {
	return tr.parts, tr.rec(ctx, "parts")
}

func (tr *trace) ExtractBill(ctx context.Context, _, part uuid.UUID) error {
	return tr.rec(ctx, "bill "+part.String())
}

func (tr *trace) ExtractFacts(ctx context.Context, _, part uuid.UUID) error {
	return tr.rec(ctx, "facts "+part.String())
}

func (tr *trace) BeginAdjudication(ctx context.Context, _ uuid.UUID) error {
	return tr.rec(ctx, "adjudicating")
}

func (tr *trace) NormalizeClaim(ctx context.Context, _ uuid.UUID) (pipeline.NormalizeSummary, error) {
	return pipeline.NormalizeSummary{Lines: 3, Flags: []string{"stay_inferred"}}, tr.rec(ctx, "normalize")
}

func (tr *trace) CheckPacket(ctx context.Context, _ uuid.UUID) (pipeline.PacketSummary, error) {
	return pipeline.PacketSummary{Missing: []string{"kyc"}}, tr.rec(ctx, "check")
}

func (tr *trace) ClassifyLines(ctx context.Context, _ uuid.UUID) error { return tr.rec(ctx, "lines") }

func (tr *trace) AdjudicateClaim(ctx context.Context, _ uuid.UUID, awaits bool) (pipeline.AdjudicationSummary, error) {
	tr.mu.Lock()
	tr.awaits = awaits
	tr.mu.Unlock()
	return pipeline.AdjudicationSummary{Computed: true, Reasons: []string{"incomplete_packet"}}, tr.rec(ctx, "adjudicate")
}

func (tr *trace) DecisionOutcome(ctx context.Context, _, decisionID uuid.UUID) (string, error) {
	tr.mu.Lock()
	outcome, ok := tr.outcomes[decisionID.String()]
	tr.mu.Unlock()
	if !ok {
		outcome = "approve"
	}
	return outcome, tr.decided(ctx, "outcome "+decisionID.String())
}

func (tr *trace) RecomputeClaim(ctx context.Context, _, decisionID uuid.UUID) (pipeline.AdjudicationSummary, error) {
	return pipeline.AdjudicationSummary{Computed: true, Reasons: []string{"high_value"}}, tr.decided(ctx, "recompute "+decisionID.String())
}

func (tr *trace) FinalizeClaim(ctx context.Context, _, decisionID uuid.UUID) (pipeline.FinalizeSummary, error) {
	tr.mu.Lock()
	changed := tr.balanceChanged[decisionID.String()]
	tr.mu.Unlock()
	if changed {
		return pipeline.FinalizeSummary{Reasons: []string{"balance_changed"}}, tr.decided(ctx, "finalize "+decisionID.String())
	}
	return pipeline.FinalizeSummary{Decided: true}, tr.decided(ctx, "finalize "+decisionID.String())
}

func start() workflow.ClaimInput {
	return workflow.ClaimInput{ClaimID: claimID, EventID: "01931111-2222-7333-8444-000000000001"}
}

func uploaded(eventID, documentID string) workflow.DocumentUploaded {
	return workflow.DocumentUploaded{EventID: eventID, DocumentID: documentID}
}

// The test environment skips time while a workflow waits: left alone, a workflow waiting
// for a signal runs into the environment's own timeout. So the tests act and look from
// delayed callbacks, hours of workflow time in.

func TestClaimWorkflowWaitsForItsSubmission(t *testing.T) {
	env := newEnv(t, &checker{})
	var waiting bool
	env.RegisterDelayedCallback(func() { waiting = !env.IsWorkflowCompleted() }, time.Hour)
	env.ExecuteWorkflow(workflow.ClaimWorkflow, start())

	if !waiting {
		t.Fatalf("an hour in, with no submission, the workflow had finished (error %v)", env.GetWorkflowError())
	}
}

func TestClaimWorkflowCompletesOnceTheClaimIsSubmitted(t *testing.T) {
	env := newEnv(t, &checker{})
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "e-submitted"})
	}, time.Hour)
	env.ExecuteWorkflow(workflow.ClaimWorkflow, start())

	if !env.IsWorkflowCompleted() {
		t.Fatal("the workflow is still waiting after the submitted signal")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
}

// Each file is checked once, however often its signal arrives, and the workflow doesn't
// end while a check it started is running, even when the submission comes first.
func TestClaimWorkflowChecksEachUploadOnceAndWaitsForTheChecks(t *testing.T) {
	c := &checker{delay: 300 * time.Millisecond}
	env := newEnv(t, c)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.SignalDocumentUploaded, uploaded("e-a", docA))
		env.SignalWorkflow(workflow.SignalDocumentUploaded, uploaded("e-a", docA)) // redelivered
	}, time.Hour)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.SignalDocumentUploaded, uploaded("e-b", docB))
		env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "e-submitted"})
	}, 2*time.Hour)
	env.ExecuteWorkflow(workflow.ClaimWorkflow, start())

	if err := env.GetWorkflowError(); err != nil || !env.IsWorkflowCompleted() {
		t.Fatalf("completed %v, error %v", env.IsWorkflowCompleted(), err)
	}
	checks, rejects, finished := c.seen()
	if len(checks) != 2 || checks[0] != docA || checks[1] != docB {
		t.Errorf("checked %v, want %s then %s once each", checks, docA, docB)
	}
	if finished != 2 {
		t.Errorf("the workflow ended with %d of 2 checks finished", finished)
	}
	if len(rejects) != 0 {
		t.Errorf("rejected %v", rejects)
	}
}

// A check that keeps failing on infrastructure retries for about an hour, then the file is
// rejected as check_failed and the claim can still be submitted.
func TestClaimWorkflowRejectsAFileWhoseCheckRunsOutOfRetries(t *testing.T) {
	c := &checker{err: errors.New("object store unreachable")}
	env := newEnv(t, c)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.SignalDocumentUploaded, uploaded("e-a", docA))
	}, time.Hour)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "e-submitted"})
	}, 4*time.Hour)
	env.ExecuteWorkflow(workflow.ClaimWorkflow, start())

	if err := env.GetWorkflowError(); err != nil || !env.IsWorkflowCompleted() {
		t.Fatalf("completed %v, error %v", env.IsWorkflowCompleted(), err)
	}
	checks, rejects, _ := c.seen()
	if len(checks) < 5 {
		t.Errorf("the check ran %d times, want it retried", len(checks))
	}
	if len(rejects) != 1 || rejects[0] != docA+" check_failed" {
		t.Errorf("rejected %v, want %s as check_failed", rejects, docA)
	}
}

// A file the store says isn't uploaded isn't retried: retrying can't change that.
func TestCheckDocumentDoesNotRetryAFileThatIsNotUploaded(t *testing.T) {
	c := &checker{err: claims.ErrNotUploaded}
	env := newEnv(t, c)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.SignalDocumentUploaded, uploaded("e-a", docA))
		env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "e-submitted"})
	}, time.Hour)
	env.ExecuteWorkflow(workflow.ClaimWorkflow, start())

	if err := env.GetWorkflowError(); err != nil || !env.IsWorkflowCompleted() {
		t.Fatalf("completed %v, error %v", env.IsWorkflowCompleted(), err)
	}
	if checks, _, _ := c.seen(); len(checks) != 1 {
		t.Errorf("the check ran %d times, want once", len(checks))
	}
}

func TestClaimWorkflowIgnoresOtherSignals(t *testing.T) {
	env := newEnv(t, &checker{})
	var waiting bool
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow("documents_added", workflow.Event{EventID: "e-other"})
	}, time.Hour)
	env.RegisterDelayedCallback(func() { waiting = !env.IsWorkflowCompleted() }, 2*time.Hour)
	env.ExecuteWorkflow(workflow.ClaimWorkflow, start())

	if !waiting {
		t.Fatalf("a signal other than submitted finished the workflow (error %v)", env.GetWorkflowError())
	}
}

// After the submission and every check, the claim moves to validating, the files are
// prepared one at a time in claim order, classified on the model queue, and grouped, in that
// order. The submitted signal arrives twice, as the relay can deliver it, and the steps run
// once.
func TestClaimWorkflowReadsThePacketInOrderOnce(t *testing.T) {
	tr := &trace{files: []string{docA, docB}, parts: []pipeline.ExtractionPart{
		{ID: uuid.MustParse(partBill), Kind: pipeline.PartKindBill},
		{ID: uuid.MustParse(partFacts), Kind: pipeline.PartKindFacts},
	}}
	env := newEnvWith(t, &checker{delay: 100 * time.Millisecond}, tr)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.SignalDocumentUploaded, uploaded("e-a", docA))
		env.SignalWorkflow(workflow.SignalDocumentUploaded, uploaded("e-b", docB))
		env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "e-submitted"})
		env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "e-submitted"}) // redelivered
	}, time.Hour)
	env.ExecuteWorkflow(workflow.ClaimWorkflow, start())

	if err := env.GetWorkflowError(); err != nil || !env.IsWorkflowCompleted() {
		t.Fatalf("completed %v, error %v", env.IsWorkflowCompleted(), err)
	}
	got := tr.seen()
	if len(got) != 16 {
		t.Fatalf("steps %q, want 16", got)
	}
	// The checks come first (they aren't in the trace), then each step in its place; the two
	// classifications start together, and so do the two extractions, so either may be recorded
	// first.
	want := []string{"begin", "files", "prepare " + docA, "prepare " + docB}
	for i, w := range want {
		if got[i] != w {
			t.Errorf("step %d is %q, want %q (all: %q)", i, got[i], w, got)
		}
	}
	classified := map[string]bool{got[4]: true, got[5]: true}
	if !classified["classify "+docA] || !classified["classify "+docB] || got[6] != "group" {
		t.Errorf("steps 4 to 6 are %q, want both classifications and then group", got[4:7])
	}
	if got[7] != "extracting" || got[8] != "parts" {
		t.Errorf("steps 7 and 8 are %q, want extracting and then the parts", got[7:9])
	}
	extracted := map[string]bool{got[9]: true, got[10]: true}
	if !extracted["bill "+partBill] || !extracted["facts "+partFacts] {
		t.Errorf("steps 9 and 10 are %q, want the bill's and the summary's extraction", got[9:11])
	}
	if got[11] != "adjudicating" || got[12] != "normalize" || got[13] != "check" || got[14] != "lines" || got[15] != "adjudicate" {
		t.Errorf("last steps %q, want adjudicating, normalize, check, lines and adjudicate", got[11:])
	}
	// The model queue is the workflow's own queue and a suffix, for every step that calls a model.
	q := tr.queue("prepare " + docA)
	for _, step := range []string{"classify " + docA, "bill " + partBill, "facts " + partFacts, "lines"} {
		if m := tr.queue(step); m != workflow.ModelTaskQueue(q) || m == q {
			t.Errorf("%s ran on %q and prepare on %q, want the model queue %q", step, m, q, workflow.ModelTaskQueue(q))
		}
	}
	// The steps that read stored rows run on the claims queue.
	for _, step := range []string{"extracting", "parts", "adjudicating", "normalize", "check", "adjudicate"} {
		if got := tr.queue(step); got != q {
			t.Errorf("%s ran on %q, want the claims queue %q", step, got, q)
		}
	}
	if workflow.ModelTaskQueue(workflow.TaskQueue) != "claims-model" {
		t.Errorf("the model queue is %q, want claims-model", workflow.ModelTaskQueue(workflow.TaskQueue))
	}
}

// A classification that gives up because the day's limit is used fails the claim at once,
// with that reason, and nothing later runs.
func TestClaimWorkflowFailsTheClaimWhenClassificationCannotContinue(t *testing.T) {
	for _, tt := range []struct {
		name   string
		err    error
		reason string
		tries  int
	}{
		{"the day's limit", fmt.Errorf("classify: %w", llm.ErrDailyLimit), claims.FailedDailyLimit, 1},
		{"a stall", fmt.Errorf("classify: %w", pipeline.ErrStalled), claims.FailedStalled, 1},
		{"an error no retry fixes", fmt.Errorf("classify: %w", llm.ErrCassetteMiss), claims.FailedPermanent, 1},
		{"retries that run out", errors.New("the object store is down"), claims.FailedRetriesExhausted, 20},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tr := &trace{files: []string{docA}, failures: map[string]error{"classify " + docA: tt.err}}
			env := newEnvWith(t, &checker{}, tr)
			env.RegisterDelayedCallback(func() {
				env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "e-submitted"})
			}, time.Hour)
			env.ExecuteWorkflow(workflow.ClaimWorkflow, start())

			if !env.IsWorkflowCompleted() || env.GetWorkflowError() == nil {
				t.Fatalf("completed %v, error %v; want the workflow to end with an error", env.IsWorkflowCompleted(), env.GetWorkflowError())
			}
			got := tr.seen()
			if last := got[len(got)-1]; last != "fail "+tt.reason {
				t.Errorf("the last step is %q, want %q (all: %q)", last, "fail "+tt.reason, got)
			}
			for _, s := range got {
				if s == "group" {
					t.Errorf("grouping ran after a failed classification: %q", got)
				}
			}
			if n := tr.tries("classify " + docA); n != tt.tries {
				t.Errorf("classification ran %d times, want %d", n, tt.tries)
			}
		})
	}
}

// An extraction that gives up fails the claim, with its reason, and nothing after it runs: the
// claim doesn't move to adjudicating on a packet it couldn't read. (A part whose answer fails
// its schema after the re-ask isn't this: that step succeeds and records it.)
func TestClaimWorkflowFailsTheClaimWhenExtractionCannotContinue(t *testing.T) {
	for _, tt := range []struct {
		name   string
		step   string
		err    error
		reason string
		tries  int
	}{
		{"a stalled bill", "bill " + partBill, fmt.Errorf("extract: %w", pipeline.ErrStalled), claims.FailedStalled, 1},
		{"the day's limit on a summary", "facts " + partFacts, fmt.Errorf("extract: %w", llm.ErrDailyLimit), claims.FailedDailyLimit, 1},
		{"a response nothing stored", "bill " + partBill, fmt.Errorf("extract: %w", pipeline.ErrNotStored), claims.FailedPermanent, 1},
		{"retries that run out", "bill " + partBill, errors.New("the object store is down"), claims.FailedRetriesExhausted, 20},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tr := &trace{files: []string{docA}, failures: map[string]error{tt.step: tt.err}, parts: []pipeline.ExtractionPart{
				{ID: uuid.MustParse(partBill), Kind: pipeline.PartKindBill},
				{ID: uuid.MustParse(partFacts), Kind: pipeline.PartKindFacts},
			}}
			env := newEnvWith(t, &checker{}, tr)
			env.RegisterDelayedCallback(func() {
				env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "e-submitted"})
			}, time.Hour)
			env.ExecuteWorkflow(workflow.ClaimWorkflow, start())

			if !env.IsWorkflowCompleted() || env.GetWorkflowError() == nil {
				t.Fatalf("completed %v, error %v; want the workflow to end with an error", env.IsWorkflowCompleted(), env.GetWorkflowError())
			}
			got := tr.seen()
			// The parts' activities start together, and the first failure cancels the others,
			// which can't stop one already running: its step may be recorded after the claim's
			// failure, depending on scheduling (CI's -race runner showed it). So the failure must
			// be recorded once, and only a part's own step may follow it, never a later stage.
			failAt := slices.Index(got, "fail "+tt.reason)
			if failAt < 0 || slices.Contains(got[failAt+1:], "fail "+tt.reason) {
				t.Errorf("want %q once, and the claim failed that way (all: %q)", "fail "+tt.reason, got)
			} else {
				for _, s := range got[failAt+1:] {
					if !strings.HasPrefix(s, "bill ") && !strings.HasPrefix(s, "facts ") {
						t.Errorf("%q was recorded after the claim failed; only a part already running may be (all: %q)", s, got)
					}
				}
			}
			for _, s := range got {
				if s == "adjudicating" || s == "normalize" || s == "check" || s == "lines" || s == "adjudicate" {
					t.Errorf("%q ran after a failed extraction: %q", s, got)
				}
			}
			if n := tr.tries(tt.step); n != tt.tries {
				t.Errorf("%s ran %d times, want %d", tt.step, n, tt.tries)
			}
		})
	}
}

// A step on the claims queue that keeps failing is retried and then fails the claim too.
func TestClaimWorkflowFailsTheClaimWhenPreparationRunsOutOfRetries(t *testing.T) {
	tr := &trace{files: []string{docA}, failures: map[string]error{"prepare " + docA: errors.New("PDFium crashed")}}
	env := newEnvWith(t, &checker{}, tr)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "e-submitted"})
	}, time.Hour)
	env.ExecuteWorkflow(workflow.ClaimWorkflow, start())

	if env.GetWorkflowError() == nil {
		t.Fatal("the workflow ended without an error")
	}
	if n := tr.tries("prepare " + docA); n != 20 {
		t.Errorf("preparation ran %d times, want 20", n)
	}
	got := tr.seen()
	if got[len(got)-1] != "fail "+claims.FailedRetriesExhausted {
		t.Errorf("steps %q, want the claim failed with retries_exhausted", got)
	}
}

// The line classifier that gives up fails the claim with its reason, and the claim is never
// adjudicated or moved to in_review on a classification it doesn't have (week 5, session 3).
func TestClaimWorkflowFailsTheClaimWhenTheLineClassifierCannotContinue(t *testing.T) {
	for _, tt := range []struct {
		name   string
		err    error
		reason string
	}{
		{"the day's limit", fmt.Errorf("lines: %w", llm.ErrDailyLimit), claims.FailedDailyLimit},
		{"a cassette miss", fmt.Errorf("lines: %w", llm.ErrCassetteMiss), claims.FailedPermanent},
		{"no stored draft", fmt.Errorf("lines: %w", claims.ErrNoDraft), claims.FailedPermanent},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tr := &trace{files: []string{docA}, failures: map[string]error{"lines": tt.err}}
			env := newEnvWith(t, &checker{}, tr)
			env.RegisterDelayedCallback(func() {
				env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "e-submitted"})
			}, time.Hour)
			env.ExecuteWorkflow(workflow.ClaimWorkflow, start())

			if !env.IsWorkflowCompleted() || env.GetWorkflowError() == nil {
				t.Fatalf("completed %v, error %v; want the workflow to end with an error", env.IsWorkflowCompleted(), env.GetWorkflowError())
			}
			got := tr.seen()
			if last := got[len(got)-1]; last != "fail "+tt.reason {
				t.Errorf("the last step is %q, want %q (all: %q)", last, "fail "+tt.reason, got)
			}
			if slices.Contains(got, "adjudicate") {
				t.Errorf("the claim was adjudicated with no classification: %q", got)
			}
			if n := tr.tries("lines"); n != 1 {
				t.Errorf("the classifier ran %d times, want once", n)
			}
		})
	}
}

// TestClaimWorkflowWaitsForDecisions follows a claim through review (ADR 0024). An override is
// recomputed and its signal, redelivered, changes nothing. An approval whose balance changed
// opens a new version and the workflow waits again. The next approval decides the claim and
// the workflow completes.
func TestClaimWorkflowWaitsForDecisions(t *testing.T) {
	const (
		override = "01931111-2222-7333-8444-0000000000f1"
		stale    = "01931111-2222-7333-8444-0000000000f2"
		final    = "01931111-2222-7333-8444-0000000000f3"
	)
	tr := &trace{files: []string{docA}, outcomes: map[string]string{override: "override"}, balanceChanged: map[string]bool{stale: true}}
	signal := func(env *testsuite.TestWorkflowEnvironment, event, decision string) {
		env.SignalWorkflow(workflow.SignalReviewDecided, workflow.ReviewDecided{EventID: event, DecisionID: decision})
	}
	finalized := 0
	tr.onAdjudicated = func(env *testsuite.TestWorkflowEnvironment, activity string) {
		switch activity {
		case "AdjudicateClaim":
			signal(env, "event-1", override)
		case "RecomputeClaim":
			signal(env, "event-1", override) // the relay delivers it twice
			signal(env, "event-2", stale)
		case "FinalizeClaim":
			if finalized++; finalized == 1 {
				signal(env, "event-3", final)
			}
		}
	}
	env := newEnvWith(t, &checker{}, tr)
	env.RegisterDelayedCallback(func() { env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "submitted"}) }, time.Minute)
	env.ExecuteWorkflow(workflow.ClaimWorkflow, start())
	if err := env.GetWorkflowError(); err != nil || !env.IsWorkflowCompleted() {
		t.Fatalf("completed %v, error %v", env.IsWorkflowCompleted(), err)
	}
	if !tr.awaits {
		t.Error("AdjudicateClaim wasn't told its workflow waits for a decision")
	}
	want := []string{"outcome " + override, "recompute " + override, "outcome " + stale, "finalize " + stale,
		"outcome " + final, "finalize " + final}
	if !slices.Equal(tr.decisions, want) {
		t.Errorf("decision steps %q, want %q", tr.decisions, want)
	}
}

// docsStep records a step of the missing-documents wait in tr.docs, apart from the steps' log
// (ADR 0025), so a test that asks for nothing sees the log it always did.
func (tr *trace) docsStep(ctx context.Context, what string) error {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.queues == nil {
		tr.queues, tr.attempts = map[string]string{}, map[string]int{}
	}
	tr.docs = append(tr.docs, what)
	tr.queues[what] = activity.GetInfo(ctx).TaskQueue
	return tr.failures[what]
}

func (tr *trace) RequestDocuments(ctx context.Context, _ uuid.UUID) (pipeline.DocumentsAsk, error) {
	tr.mu.Lock()
	ask := tr.ask
	tr.mu.Unlock()
	return ask, tr.docsStep(ctx, "request")
}

func (tr *trace) DocumentsSatisfied(ctx context.Context, _ uuid.UUID, afterResubmission bool) (bool, error) {
	return true, tr.docsStep(ctx, fmt.Sprintf("satisfied resubmission=%v", afterResubmission))
}

// asked lists the missing-documents steps that ran, in order.
func (tr *trace) asked() []string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return append([]string(nil), tr.docs...)
}
