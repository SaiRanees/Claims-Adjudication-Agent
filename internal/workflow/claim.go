package workflow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	sdkworkflow "go.temporal.io/sdk/workflow"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/pipeline"
)

const (
	// TaskQueue is the queue the claim workflow and its activities run on.
	TaskQueue = "claims"
	// ModelQueueSuffix is added to the workflow's own task queue to name the queue its model
	// calls run on, so "claims" gives "claims-model" and a test's queue gets a queue of its
	// own (ADR 0017).
	ModelQueueSuffix = "-model"
	// ClaimWorkflowName is the workflow type the relay starts for every new claim. It
	// must equal claims.WorkflowType, which the API writes on the outbox row.
	ClaimWorkflowName = "ClaimWorkflow"
	// SignalSubmitted is the signal sent when a claim is submitted.
	SignalSubmitted = claims.SignalSubmitted
	// SignalDocumentUploaded is sent when a file is uploaded and waits for its check.
	SignalDocumentUploaded = claims.SignalDocumentUploaded
	// SignalReviewDecided is sent when a reviewer decides the claim's task (ADR 0024).
	SignalReviewDecided = claims.SignalReviewDecided

	activityCheckDocument      = "CheckDocument"
	activityRejectDocument     = "RejectDocument"
	activityBeginValidation    = "BeginValidation"
	activityAcceptedFiles      = "AcceptedFiles"
	activityPrepareFile        = "PrepareFile"
	activityClassifyFile       = "ClassifyFile"
	activityGroupClaim         = "GroupClaim"
	activityRequestDocuments   = "RequestDocuments"
	activityDocumentsSatisfied = "DocumentsSatisfied"
	activityFailClaim          = "FailClaim"

	activityBeginExtraction   = "BeginExtraction"
	activityExtractionParts   = "ExtractionParts"
	activityExtractBill       = "ExtractBill"
	activityExtractFacts      = "ExtractFacts"
	activityBeginAdjudication = "BeginAdjudication"
	activityNormalizeClaim    = "NormalizeClaim"
	activityCheckPacket       = "CheckPacket"
	activityClassifyLines     = "ClassifyLines"
	activityAdjudicateClaim   = "AdjudicateClaim"
	activityAgentMode         = "AgentMode"
	activityStartAgent        = "StartAgent"
	activityAgentTurn         = "AgentTurn"
	activityAgentTool         = "AgentTool"
	activityFinishAgent       = "FinishAgent"
	activityDecisionOutcome   = "DecisionOutcome"
	activityRecomputeClaim    = "RecomputeClaim"
	activityFinalizeClaim     = "FinalizeClaim"

	// The application error types a step gives up with, which decide a failed claim's reason.
	errorTypeDailyLimit = "daily_limit"
	errorTypeStalled    = "stalled"
	errorTypePermanent  = "permanent"
)

// How often a model step tells Temporal it is alive, and how long Temporal waits for that before
// it gives the step to another worker. A step waits out a rate limit or an outage for up to an
// hour inside its activity, so it heartbeats from a goroutine of its own, whatever it is
// waiting for. They are variables only so a test can shorten them (export_test.go); nothing
// else changes them.
var (
	modelHeartbeatEvery   = 15 * time.Second
	modelHeartbeatTimeout = 2 * time.Minute
)

// ModelTaskQueue is the queue a workflow on queue sends its model calls to.
func ModelTaskQueue(queue string) string { return queue + ModelQueueSuffix }

// How a check retries. Only infrastructure errors reach Temporal (a bad file is a
// verdict), and they back off to a 5-minute interval for about an hour. Then the file is
// rejected with check_failed (docs/plan/week-3.md, "Decide first").
const (
	checkAttemptTimeout = 2 * time.Minute
	checkRetryBudget    = time.Hour
	checkMaxInterval    = 5 * time.Minute
)

// How the steps after the checks run (docs/plan/week-4.md, session 6). A step that needs no
// model retries for about an hour (twenty tries, backing off to five minutes). A file's
// classification waits out a rate limit or an outage inside the activity, for an hour
// without a page finishing, so a long file that is going well is never cut off by a
// workflow-wide timeout; Temporal's retries here are for a worker that died, found by its
// missing heartbeats.
const (
	stepAttemptTimeout     = 10 * time.Minute
	prepareAttemptTimeout  = 30 * time.Minute
	classifyAttemptTimeout = 3 * time.Hour
	stepMaxInterval        = 5 * time.Minute
	stepMaxAttempts        = 20
)

// ClaimInput starts a claim's workflow: the outbox row's payload plus its event ID.
// IDs only (ADR-0004).
type ClaimInput struct {
	ClaimID string `json:"claimId"`
	EventID string `json:"eventId"`
}

// Event is the payload of a signal: the ID of the outbox event that carried it, so a
// workflow can ignore a redelivered one.
type Event struct {
	EventID string `json:"eventId"`
}

// DocumentUploaded is the documentUploaded signal's payload.
type DocumentUploaded struct {
	EventID    string `json:"eventId"`
	DocumentID string `json:"documentId"`
}

// DocumentRef names one file of a claim: an activity's input.
type DocumentRef struct {
	ClaimID    string `json:"claimId"`
	DocumentID string `json:"documentId"`
}

// ClaimRef names a claim: an activity's input.
type ClaimRef struct {
	ClaimID string `json:"claimId"`
}

// PartRef names one part of a claim that a model step reads: its IDs and whether it is a bill
// or a discharge summary (pipeline.PartKindBill or PartKindFacts). IDs and a small enum only
// (ADR-0004).
type PartRef struct {
	ClaimID string `json:"claimId"`
	PartID  string `json:"partId"`
	Kind    string `json:"kind"`
}

// AgentRef names a step of a claim's agent loop: the claim, its run, and the turn and call it
// is about. IDs and counts only (ADR-0004).
type AgentRef struct {
	ClaimID string `json:"claimId"`
	RunID   string `json:"runId"`
	Turn    int    `json:"turn,omitempty"`
	Call    int    `json:"call,omitempty"`
}

// AdjudicateInput is AdjudicateClaim's input: the claim, and whether its workflow waits for a
// decision on the task it opens (ADR 0024). A history from before the wait passed a ClaimRef,
// which decodes to it with AwaitsDecision false.
type AdjudicateInput struct {
	ClaimID        string `json:"claimId"`
	AwaitsDecision bool   `json:"awaitsDecision,omitempty"`
}

// ReviewDecided is the reviewDecided signal's payload: the decision's ID and the outbox event's.
type ReviewDecided struct {
	EventID    string `json:"eventId"`
	DecisionID string `json:"decisionId"`
}

// DecisionRef names one decision on a claim: an activity's input.
type DecisionRef struct {
	ClaimID    string `json:"claimId"`
	DecisionID string `json:"decisionId"`
}

// FailInput is FailClaim's input: the claim and a reason code, a small enum.
type FailInput struct {
	ClaimID string `json:"claimId"`
	Reason  string `json:"reason"`
}

// CheckResult is a check's outcome: the file's status and, if rejected, why. Small enums
// only (ADR-0004).
type CheckResult struct {
	Status claims.DocumentStatus   `json:"status"`
	Reason *claims.RejectionReason `json:"reason,omitempty"`
}

// ClaimWorkflow is a claim's workflow, with ID claim-<claim id>. While the claim is a
// draft it checks each uploaded file as its documentUploaded signal arrives. Once the
// claim is submitted and every check it started has finished, it moves the claim to
// validating and runs the steps that read the packet:
//
//  1. PrepareFile for each accepted file, in claim order, on the claim's queue;
//  2. ClassifyFile for each file, on the model queue;
//  3. GroupClaim, which splits the pages into parts;
//  4. the claim moves to extracting, and ExtractBill or ExtractFacts reads each part, on the
//     model queue;
//  5. the claim moves to adjudicating, NormalizeClaim stores the draft once and CheckPacket
//     runs the checklist on it;
//  6. ClassifyLines asks the line classifier about the stored draft, on the model queue;
//  7. AdjudicateClaim runs the engine and routing and moves the claim to in_review with its
//     review task;
//  8. it waits for a reviewer's decision (ADR 0024): an approval runs FinalizeClaim, which
//     decides the claim, ending the workflow, or opens a balance_changed version; a correction
//     or an override runs RecomputeClaim, which opens the next version. Each new version's
//     task waits for the next decision.
//
// A workflow from before step 8 ends at in_review (the review-decision marker, ADR 0023).
//
// A step that runs out of retries moves the claim to failed, with a reason, and the
// workflow ends with that error. A claim the engine can't run isn't failed: it is routed.
//
// Submit needs no file still uploaded, and complete refuses once the claim is submitted,
// so no upload signal follows the submission.
//
// Workflow code is deterministic (CLAUDE.md, rule 5): no clock, randomness, I/O or
// goroutines outside the SDK.
func ClaimWorkflow(ctx sdkworkflow.Context, in ClaimInput) error {
	log := sdkworkflow.GetLogger(ctx)
	checkCtx := sdkworkflow.WithActivityOptions(ctx, sdkworkflow.ActivityOptions{
		StartToCloseTimeout:    checkAttemptTimeout,
		ScheduleToCloseTimeout: checkRetryBudget,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2,
			MaximumInterval:    checkMaxInterval,
		},
	})
	// Recording check_failed is one database write: it keeps retrying until it lands.
	rejectCtx := sdkworkflow.WithActivityOptions(ctx, sdkworkflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy:         &temporal.RetryPolicy{MaximumInterval: checkMaxInterval},
	})

	seen := map[string]bool{}
	st := &signalState{sel: sdkworkflow.NewSelector(ctx)}
	sel := st.sel
	submitted := false

	sel.AddReceive(sdkworkflow.GetSignalChannel(ctx, SignalDocumentUploaded), func(c sdkworkflow.ReceiveChannel, _ bool) {
		var up DocumentUploaded
		c.Receive(ctx, &up)
		// The relay can deliver a message twice (ADR-0003), and a file is uploaded once.
		if seen[up.EventID] || seen[up.DocumentID] {
			return
		}
		seen[up.EventID], seen[up.DocumentID] = true, true
		ref := DocumentRef{ClaimID: in.ClaimID, DocumentID: up.DocumentID}
		st.running++
		sel.AddFuture(sdkworkflow.ExecuteActivity(checkCtx, activityCheckDocument, ref), func(f sdkworkflow.Future) {
			var res CheckResult
			err := f.Get(ctx, &res)
			if err == nil {
				st.running--
				return
			}
			log.Error("a file's check ran out of retries; rejecting it as check_failed",
				"claimId", ref.ClaimID, "documentId", ref.DocumentID, "error", err)
			sel.AddFuture(sdkworkflow.ExecuteActivity(rejectCtx, activityRejectDocument, ref), func(f sdkworkflow.Future) {
				st.running--
				if err := f.Get(ctx, nil); err != nil {
					log.Error("recording check_failed failed", "claimId", ref.ClaimID, "documentId", ref.DocumentID, "error", err)
				}
			})
		})
	})

	// Only the first submission matters, so a redelivered submitted signal changes nothing
	// (ADR-0003: receivers are idempotent).
	sel.AddReceive(sdkworkflow.GetSignalChannel(ctx, SignalSubmitted), func(c sdkworkflow.ReceiveChannel, _ bool) {
		var ev Event
		c.Receive(ctx, &ev)
		st.noteSubmission(ev.EventID)
		if !submitted {
			submitted = true
			log.Info("claim submitted", "claimId", in.ClaimID, "eventId", ev.EventID)
		}
	})

	for !submitted || st.running > 0 {
		sel.Select(ctx)
	}
	return readPacket(ctx, in.ClaimID, st)
}

// readPacket runs the steps after the checks, and fails the claim if one gives up.
func readPacket(ctx sdkworkflow.Context, claimID string, st *signalState) error {
	log := sdkworkflow.GetLogger(ctx)
	retry := &temporal.RetryPolicy{
		InitialInterval: time.Second, BackoffCoefficient: 2, MaximumInterval: stepMaxInterval,
		MaximumAttempts: stepMaxAttempts,
	}
	stepCtx := sdkworkflow.WithActivityOptions(ctx, sdkworkflow.ActivityOptions{
		StartToCloseTimeout: stepAttemptTimeout, RetryPolicy: retry,
	})
	prepareCtx := sdkworkflow.WithActivityOptions(ctx, sdkworkflow.ActivityOptions{
		StartToCloseTimeout: prepareAttemptTimeout, RetryPolicy: retry,
	})
	// The model queue's name follows the queue this workflow runs on.
	modelCtx := sdkworkflow.WithActivityOptions(ctx, sdkworkflow.ActivityOptions{
		TaskQueue:           ModelTaskQueue(sdkworkflow.GetInfo(ctx).TaskQueueName),
		StartToCloseTimeout: classifyAttemptTimeout,
		HeartbeatTimeout:    modelHeartbeatTimeout,
		RetryPolicy:         retry,
	})
	// Recording failed is one database write: it keeps retrying until it lands.
	failCtx := sdkworkflow.WithActivityOptions(ctx, sdkworkflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy:         &temporal.RetryPolicy{MaximumInterval: stepMaxInterval},
	})

	ref := ClaimRef{ClaimID: claimID}
	fail := func(step string, err error) error {
		reason := failureReason(err)
		log.Error("a step ran out of retries; failing the claim", "claimId", claimID, "step", step, "reason", reason, "error", err)
		if ferr := sdkworkflow.ExecuteActivity(failCtx, activityFailClaim, FailInput{ClaimID: claimID, Reason: reason}).Get(ctx, nil); ferr != nil {
			log.Error("recording failed failed", "claimId", claimID, "error", ferr)
		}
		return fmt.Errorf("%s: %w", step, err)
	}

	// The files are read in a closure because a claim that was asked for documents reads them
	// again after its wait, for the files added meanwhile (ADR 0025).
	intake := func(begin bool) (string, error) {
		if begin {
			if err := sdkworkflow.ExecuteActivity(stepCtx, activityBeginValidation, ref).Get(ctx, nil); err != nil {
				return activityBeginValidation, err
			}
		}
		var files []string
		if err := sdkworkflow.ExecuteActivity(stepCtx, activityAcceptedFiles, ref).Get(ctx, &files); err != nil {
			return activityAcceptedFiles, err
		}
		// One file at a time and in claim order: a page that repeats an earlier one points at a
		// page already stored.
		for _, id := range files {
			doc := DocumentRef{ClaimID: claimID, DocumentID: id}
			if err := sdkworkflow.ExecuteActivity(prepareCtx, activityPrepareFile, doc).Get(ctx, nil); err != nil {
				return activityPrepareFile, err
			}
		}
		// The files go together; the model's limits pace them, not the workflow.
		classifyCtx, cancel := sdkworkflow.WithCancel(modelCtx)
		defer cancel()
		futures := make([]sdkworkflow.Future, len(files))
		for i, id := range files {
			futures[i] = sdkworkflow.ExecuteActivity(classifyCtx, activityClassifyFile, DocumentRef{ClaimID: claimID, DocumentID: id})
		}
		for _, f := range futures {
			if err := f.Get(ctx, nil); err != nil {
				cancel()
				return activityClassifyFile, err
			}
		}
		if err := sdkworkflow.ExecuteActivity(stepCtx, activityGroupClaim, ref).Get(ctx, nil); err != nil {
			return activityGroupClaim, err
		}
		return "", nil
	}
	if step, err := intake(true); err != nil {
		return fail(step, err)
	}
	if sdkworkflow.GetVersion(ctx, missingDocumentsChange, sdkworkflow.DefaultVersion, 1) == 1 {
		if step, err := missingDocuments(ctx, stepCtx, st, ref, intake); err != nil {
			return fail(step, err)
		}
	}

	// Extraction: each bill and each discharge summary is read once, on the model queue, and
	// commits its own rows. A part whose extraction fails after its re-ask isn't an error:
	// the step records it and succeeds, and the claim goes on without the part, carrying it
	// to routing (week 5). Only infrastructure that runs out of retries fails the claim.
	if err := sdkworkflow.ExecuteActivity(stepCtx, activityBeginExtraction, ref).Get(ctx, nil); err != nil {
		return fail(activityBeginExtraction, err)
	}
	var parts []PartRef
	if err := sdkworkflow.ExecuteActivity(stepCtx, activityExtractionParts, ref).Get(ctx, &parts); err != nil {
		return fail(activityExtractionParts, err)
	}
	extractCtx, cancelExtract := sdkworkflow.WithCancel(modelCtx)
	defer cancelExtract()
	extractions := make([]sdkworkflow.Future, len(parts))
	names := make([]string, len(parts))
	for i, p := range parts {
		names[i] = activityExtractBill
		if p.Kind == pipeline.PartKindFacts {
			names[i] = activityExtractFacts
		}
		extractions[i] = sdkworkflow.ExecuteActivity(extractCtx, names[i], p)
	}
	for i, f := range extractions {
		if err := f.Get(ctx, nil); err != nil {
			cancelExtract()
			return fail(names[i], err)
		}
	}

	// Normalisation and the checklist: the claim moves to adjudicating, the draft is read from
	// the stored rows, and the packet is checked with the context the draft derives. Week 4's
	// workflow ends here.
	if err := sdkworkflow.ExecuteActivity(stepCtx, activityBeginAdjudication, ref).Get(ctx, nil); err != nil {
		return fail(activityBeginAdjudication, err)
	}
	var normalized pipeline.NormalizeSummary
	if err := sdkworkflow.ExecuteActivity(stepCtx, activityNormalizeClaim, ref).Get(ctx, &normalized); err != nil {
		return fail(activityNormalizeClaim, err)
	}
	log.Info("the claim's facts are normalised", "claimId", claimID, "lines", normalized.Lines, "flags", normalized.Flags)
	var packet pipeline.PacketSummary
	if err := sdkworkflow.ExecuteActivity(stepCtx, activityCheckPacket, ref).Get(ctx, &packet); err != nil {
		return fail(activityCheckPacket, err)
	}
	log.Info("the packet is checked", "claimId", claimID, "missing", packet.Missing)

	// The agent step (week 5, sessions 3 and 6): the line classifier, or the agent loop when the
	// worker runs AGENT_MODE=loop, reads the stored draft on the model queue, then the engine and
	// routing run on what is stored and the claim moves to in_review in one transaction. A claim
	// the engine can't run is routed, never failed; only infrastructure that runs out of retries
	// fails it.
	if step, err := classifyLines(ctx, stepCtx, modelCtx, ref); err != nil {
		return fail(step, err)
	}
	// From the review-decision version on, the task's workflow waits for a decision, and the
	// task says so (ADR 0024). A history from before it ends at in_review.
	awaits := sdkworkflow.GetVersion(ctx, reviewDecisionChange, sdkworkflow.DefaultVersion, 1) == 1
	var adjudicate any = ref
	if awaits {
		adjudicate = AdjudicateInput{ClaimID: claimID, AwaitsDecision: true}
	}
	var adjudicated pipeline.AdjudicationSummary
	if err := sdkworkflow.ExecuteActivity(stepCtx, activityAdjudicateClaim, adjudicate).Get(ctx, &adjudicated); err != nil {
		return fail(activityAdjudicateClaim, err)
	}
	log.Info("the claim is in review", "claimId", claimID, "computed", adjudicated.Computed, "reasons", adjudicated.Reasons)
	if !awaits {
		return nil
	}
	if step, err := awaitDecisions(ctx, stepCtx, claimID); err != nil {
		return fail(step, err)
	}
	return nil
}

// reviewDecisionChange marks the workflow version that waits for a reviewer's decision after
// AdjudicateClaim (ADR 0024). Histories from before it end at in_review.
const reviewDecisionChange = "review-decision"

// awaitDecisions waits for reviewers' decisions until one decides the claim, and returns the
// step that gave up, if one did. Each reviewDecided signal names a decision: DecisionOutcome
// reads its outcome, an approval runs FinalizeClaim, and a correction or an override runs
// RecomputeClaim. Both open a new version and task when the claim isn't decided, and the loop
// waits for that task's decision. A redelivered signal is ignored (ADR-0003), and both steps are
// idempotent besides. Only IDs and an outcome pass through here (ADR-0004).
func awaitDecisions(ctx, stepCtx sdkworkflow.Context, claimID string) (string, error) {
	log := sdkworkflow.GetLogger(ctx)
	decisions := sdkworkflow.GetSignalChannel(ctx, SignalReviewDecided)
	seen := map[string]bool{}
	for {
		var d ReviewDecided
		decisions.Receive(ctx, &d)
		if seen[d.EventID] || seen[d.DecisionID] {
			continue
		}
		seen[d.EventID], seen[d.DecisionID] = true, true
		ref := DecisionRef{ClaimID: claimID, DecisionID: d.DecisionID}
		var outcome string
		if err := sdkworkflow.ExecuteActivity(stepCtx, activityDecisionOutcome, ref).Get(ctx, &outcome); err != nil {
			return activityDecisionOutcome, err
		}
		if outcome != claims.OutcomeApprove {
			var recomputed pipeline.AdjudicationSummary
			if err := sdkworkflow.ExecuteActivity(stepCtx, activityRecomputeClaim, ref).Get(ctx, &recomputed); err != nil {
				return activityRecomputeClaim, err
			}
			log.Info("the claim is recomputed", "claimId", claimID, "decisionId", d.DecisionID, "outcome", outcome,
				"computed", recomputed.Computed, "reasons", recomputed.Reasons)
			continue
		}
		var finalized pipeline.FinalizeSummary
		if err := sdkworkflow.ExecuteActivity(stepCtx, activityFinalizeClaim, ref).Get(ctx, &finalized); err != nil {
			return activityFinalizeClaim, err
		}
		if finalized.Decided {
			log.Info("the claim is decided", "claimId", claimID, "decisionId", d.DecisionID)
			return "", nil
		}
		log.Info("the balance changed before payment; a new version waits for a person", "claimId", claimID,
			"decisionId", d.DecisionID, "reasons", finalized.Reasons)
	}
}

// failureReason is the code a failed claim records for the error that ended its step.
func failureReason(err error) string {
	var app *temporal.ApplicationError
	if errors.As(err, &app) {
		switch app.Type() {
		case errorTypeDailyLimit:
			return claims.FailedDailyLimit
		case errorTypeStalled:
			return claims.FailedStalled
		case errorTypePermanent:
			return claims.FailedPermanent
		}
	}
	return claims.FailedRetriesExhausted
}

// Checker checks files; documents.Checker provides it.
type Checker interface {
	Check(ctx context.Context, claimID, documentID uuid.UUID) (claims.Document, error)
	Reject(ctx context.Context, claimID, documentID uuid.UUID, reason claims.RejectionReason) (claims.Document, error)
}

// Steps are the claims queue's steps after the checks; pipeline.Pipeline provides them.
type Steps interface {
	BeginValidation(ctx context.Context, claimID uuid.UUID) error
	AcceptedFiles(ctx context.Context, claimID uuid.UUID) ([]uuid.UUID, error)
	PrepareFile(ctx context.Context, claimID, documentID uuid.UUID) error
	GroupClaim(ctx context.Context, claimID uuid.UUID) error
	RequestDocuments(ctx context.Context, claimID uuid.UUID) (pipeline.DocumentsAsk, error)
	DocumentsSatisfied(ctx context.Context, claimID uuid.UUID, afterResubmission bool) (bool, error)
	FailClaim(ctx context.Context, claimID uuid.UUID, reason string) error
	BeginExtraction(ctx context.Context, claimID uuid.UUID) error
	ExtractionParts(ctx context.Context, claimID uuid.UUID) ([]pipeline.ExtractionPart, error)
	BeginAdjudication(ctx context.Context, claimID uuid.UUID) error
	NormalizeClaim(ctx context.Context, claimID uuid.UUID) (pipeline.NormalizeSummary, error)
	CheckPacket(ctx context.Context, claimID uuid.UUID) (pipeline.PacketSummary, error)
	AdjudicateClaim(ctx context.Context, claimID uuid.UUID, awaits bool) (pipeline.AdjudicationSummary, error)
	DecisionOutcome(ctx context.Context, claimID, decisionID uuid.UUID) (string, error)
	RecomputeClaim(ctx context.Context, claimID, decisionID uuid.UUID) (pipeline.AdjudicationSummary, error)
	FinalizeClaim(ctx context.Context, claimID, decisionID uuid.UUID) (pipeline.FinalizeSummary, error)
}

// Classifier classifies a file's pages with a model; pipeline.Classifier provides it.
type Classifier interface {
	ClassifyFile(ctx context.Context, claimID, documentID uuid.UUID) error
}

// Extractor reads a part with a model; pipeline.Extractor provides it.
type Extractor interface {
	ExtractBill(ctx context.Context, claimID, partID uuid.UUID) error
	ExtractFacts(ctx context.Context, claimID, partID uuid.UUID) error
}

// Activities are the claim workflow's activities on the claims queue. Each one is
// idempotent.
type Activities struct {
	Checker Checker
	Steps   Steps
	// Agent runs the agent loop's steps; nil means the worker runs only the single call.
	Agent AgentSteps
}

// LineClassifier asks the line classifier about a claim's stored draft; pipeline.Extractor
// provides it.
type LineClassifier interface {
	ClassifyLines(ctx context.Context, claimID uuid.UUID) error
}

// ModelActivities are the activities that call a model, run on the model queue.
type ModelActivities struct {
	Classifier Classifier
	Extractor  Extractor
	Lines      LineClassifier
	// Loop makes the agent loop's model turns; nil when the worker runs only the single call.
	Loop AgentTurner
}

// CheckDocument checks one uploaded file and commits its verdict (documents.Checker). A
// file already decided returns its stored verdict.
func (a *Activities) CheckDocument(ctx context.Context, ref DocumentRef) (CheckResult, error) {
	claimID, documentID, err := ref.ids()
	if err != nil {
		return CheckResult{}, err
	}
	d, err := a.Checker.Check(ctx, claimID, documentID)
	if err != nil {
		return CheckResult{}, permanent(err)
	}
	return CheckResult{Status: d.Status, Reason: d.RejectionReason}, nil
}

// RejectDocument records check_failed for a file whose check ran out of retries. A file
// decided in the meantime keeps its verdict.
func (a *Activities) RejectDocument(ctx context.Context, ref DocumentRef) error {
	claimID, documentID, err := ref.ids()
	if err != nil {
		return err
	}
	_, err = a.Checker.Reject(ctx, claimID, documentID, claims.RejectCheckFailed)
	return permanent(err)
}

// BeginValidation moves the submitted claim to validating, with its audit event.
func (a *Activities) BeginValidation(ctx context.Context, ref ClaimRef) error {
	claimID, err := ref.id()
	if err != nil {
		return err
	}
	return stepError(a.Steps.BeginValidation(ctx, claimID))
}

// AcceptedFiles returns the IDs of the claim's accepted files, in claim order.
func (a *Activities) AcceptedFiles(ctx context.Context, ref ClaimRef) ([]string, error) {
	claimID, err := ref.id()
	if err != nil {
		return nil, err
	}
	ids, err := a.Steps.AcceptedFiles(ctx, claimID)
	if err != nil {
		return nil, stepError(err)
	}
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out, nil
}

// PrepareFile commits an accepted file's pages. A file already prepared returns at once.
func (a *Activities) PrepareFile(ctx context.Context, ref DocumentRef) error {
	claimID, documentID, err := ref.ids()
	if err != nil {
		return err
	}
	return stepError(a.Steps.PrepareFile(ctx, claimID, documentID))
}

// GroupClaim commits the claim's parts. A claim already grouped writes nothing.
func (a *Activities) GroupClaim(ctx context.Context, ref ClaimRef) error {
	claimID, err := ref.id()
	if err != nil {
		return err
	}
	return stepError(a.Steps.GroupClaim(ctx, claimID))
}

// FailClaim moves a claim whose step gave up to failed, with a reason code, and logs it
// for an operator.
func (a *Activities) FailClaim(ctx context.Context, in FailInput) error {
	claimID, err := ClaimRef{ClaimID: in.ClaimID}.id()
	if err != nil {
		return err
	}
	return stepError(a.Steps.FailClaim(ctx, claimID, in.Reason))
}

// BeginExtraction moves the grouped claim to extracting, with its audit event.
func (a *Activities) BeginExtraction(ctx context.Context, ref ClaimRef) error {
	claimID, err := ref.id()
	if err != nil {
		return err
	}
	return stepError(a.Steps.BeginExtraction(ctx, claimID))
}

// ExtractionParts lists the parts a model reads, in claim order.
func (a *Activities) ExtractionParts(ctx context.Context, ref ClaimRef) ([]PartRef, error) {
	claimID, err := ref.id()
	if err != nil {
		return nil, err
	}
	parts, err := a.Steps.ExtractionParts(ctx, claimID)
	if err != nil {
		return nil, stepError(err)
	}
	out := make([]PartRef, len(parts))
	for i, p := range parts {
		out[i] = PartRef{ClaimID: ref.ClaimID, PartID: p.ID.String(), Kind: p.Kind}
	}
	return out, nil
}

// BeginAdjudication moves the extracted claim to adjudicating, with its audit event.
func (a *Activities) BeginAdjudication(ctx context.Context, ref ClaimRef) error {
	claimID, err := ref.id()
	if err != nil {
		return err
	}
	return stepError(a.Steps.BeginAdjudication(ctx, claimID))
}

// NormalizeClaim reads the stored extractions into the draft of the engine's facts and
// returns how many lines it has and the flag codes it carries, nothing else (ADR-0004).
func (a *Activities) NormalizeClaim(ctx context.Context, ref ClaimRef) (pipeline.NormalizeSummary, error) {
	claimID, err := ref.id()
	if err != nil {
		return pipeline.NormalizeSummary{}, err
	}
	s, err := a.Steps.NormalizeClaim(ctx, claimID)
	return s, stepError(err)
}

// CheckPacket runs the packet checklist and records the missing types in the audit chain,
// once.
func (a *Activities) CheckPacket(ctx context.Context, ref ClaimRef) (pipeline.PacketSummary, error) {
	claimID, err := ref.id()
	if err != nil {
		return pipeline.PacketSummary{}, err
	}
	s, err := a.Steps.CheckPacket(ctx, claimID)
	return s, stepError(err)
}

// AdjudicateClaim runs the engine and routing on the stored draft and classification and moves
// the claim to in_review with its review task, in one transaction. It returns whether the engine
// ran and the reason codes, nothing else (ADR-0004).
func (a *Activities) AdjudicateClaim(ctx context.Context, in AdjudicateInput) (pipeline.AdjudicationSummary, error) {
	claimID, err := ClaimRef{ClaimID: in.ClaimID}.id()
	if err != nil {
		return pipeline.AdjudicationSummary{}, err
	}
	s, err := a.Steps.AdjudicateClaim(ctx, claimID, in.AwaitsDecision)
	return s, stepError(err)
}

// DecisionOutcome reads a decision's outcome.
func (a *Activities) DecisionOutcome(ctx context.Context, ref DecisionRef) (string, error) {
	claimID, decisionID, err := ref.ids()
	if err != nil {
		return "", err
	}
	o, err := a.Steps.DecisionOutcome(ctx, claimID, decisionID)
	return o, stepError(err)
}

// RecomputeClaim runs the engine and routing with the decisions' changes and opens the next
// version and its task. It makes no model call.
func (a *Activities) RecomputeClaim(ctx context.Context, ref DecisionRef) (pipeline.AdjudicationSummary, error) {
	claimID, decisionID, err := ref.ids()
	if err != nil {
		return pipeline.AdjudicationSummary{}, err
	}
	s, err := a.Steps.RecomputeClaim(ctx, claimID, decisionID)
	return s, stepError(err)
}

// FinalizeClaim finalizes an approval against the ledger: the claim decided, or a balance_changed
// version and task. It makes no model call.
func (a *Activities) FinalizeClaim(ctx context.Context, ref DecisionRef) (pipeline.FinalizeSummary, error) {
	claimID, decisionID, err := ref.ids()
	if err != nil {
		return pipeline.FinalizeSummary{}, err
	}
	s, err := a.Steps.FinalizeClaim(ctx, claimID, decisionID)
	return s, stepError(err)
}

// ClassifyLines asks the line classifier about the claim's stored draft. It heartbeats as the
// other model steps do.
func (a *ModelActivities) ClassifyLines(ctx context.Context, ref ClaimRef) error {
	claimID, err := ref.id()
	if err != nil {
		return err
	}
	stop := heartbeats(ctx, modelHeartbeatEvery)
	defer stop()
	return stepError(a.Lines.ClassifyLines(ctx, claimID))
}

// ClassifyFile classifies the pages of one file that have no stored answer. It heartbeats
// while it works, however long a rate limit holds it, so a worker that died is found in
// minutes.
func (a *ModelActivities) ClassifyFile(ctx context.Context, ref DocumentRef) error {
	claimID, documentID, err := ref.ids()
	if err != nil {
		return err
	}
	stop := heartbeats(ctx, modelHeartbeatEvery)
	defer stop()
	return stepError(a.Classifier.ClassifyFile(ctx, claimID, documentID))
}

// ExtractBill extracts one bill part's line items. It heartbeats as ClassifyFile does, since it
// waits out the same limits: the model queue's heartbeat timeout covers every model step.
func (a *ModelActivities) ExtractBill(ctx context.Context, ref PartRef) error {
	claimID, partID, err := ref.ids()
	if err != nil {
		return err
	}
	stop := heartbeats(ctx, modelHeartbeatEvery)
	defer stop()
	return stepError(a.Extractor.ExtractBill(ctx, claimID, partID))
}

// ExtractFacts reads one discharge-summary part.
func (a *ModelActivities) ExtractFacts(ctx context.Context, ref PartRef) error {
	claimID, partID, err := ref.ids()
	if err != nil {
		return err
	}
	stop := heartbeats(ctx, modelHeartbeatEvery)
	defer stop()
	return stepError(a.Extractor.ExtractFacts(ctx, claimID, partID))
}

// heartbeats records a heartbeat now and then until stop is called or ctx ends.
func heartbeats(ctx context.Context, every time.Duration) (stop func()) {
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		t := time.NewTicker(every)
		defer t.Stop()
		activity.RecordHeartbeat(ctx, "model step")
		for {
			select {
			case <-t.C:
				activity.RecordHeartbeat(ctx, "model step")
			case <-done:
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}

// permanent stops retries for errors a retry can't fix: a file that isn't uploaded or
// doesn't exist.
func permanent(err error) error {
	if errors.Is(err, claims.ErrNotUploaded) || errors.Is(err, claims.ErrDocumentNotFound) {
		return temporal.NewNonRetryableApplicationError(err.Error(), "document", err)
	}
	return err
}

// stepError sorts a step's error for Temporal. The day's limit and a stall are given up on
// at once, with their own types, as are errors a retry can't fix; anything else is returned
// as it is and retried. The messages carry IDs, hashes and codes only (ADR-0004).
func stepError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, llm.ErrDailyLimit):
		return temporal.NewNonRetryableApplicationError(err.Error(), errorTypeDailyLimit, err)
	case errors.Is(err, pipeline.ErrStalled):
		return temporal.NewNonRetryableApplicationError(err.Error(), errorTypeStalled, err)
	case errors.Is(err, claims.ErrNotAccepted), errors.Is(err, claims.ErrDocumentNotFound),
		errors.Is(err, claims.ErrNotFound), errors.Is(err, claims.ErrBadTransition),
		errors.Is(err, pipeline.ErrNotPrepared), errors.Is(err, pipeline.ErrNotClassified),
		errors.Is(err, pipeline.ErrObjectChanged), errors.Is(err, documents.ErrUnreadable),
		errors.Is(err, pipeline.ErrNotAPart), errors.Is(err, pipeline.ErrNotStored),
		errors.Is(err, claims.ErrDraftDiffers), errors.Is(err, claims.ErrNoDraft),
		errors.Is(err, pipeline.ErrStoredDraftDiffers),
		errors.Is(err, claims.ErrNoClassification), errors.Is(err, pipeline.ErrNoReviewConfig),
		errors.Is(err, llm.ErrCassetteMiss), errors.Is(err, llm.ErrUnsupported),
		errors.Is(err, pipeline.ErrLoopOutOfStep), errors.Is(err, claims.ErrNoAgentRun),
		errors.Is(err, claims.ErrNotApproved), errors.Is(err, pipeline.ErrNotThisClaims),
		errors.Is(err, claims.ErrNoCover), errors.Is(err, claims.ErrNoWait),
		errors.Is(err, pipeline.ErrNoDocumentsWait):
		return temporal.NewNonRetryableApplicationError(err.Error(), errorTypePermanent, err)
	}
	return err
}

func (r DocumentRef) ids() (uuid.UUID, uuid.UUID, error) {
	claimID, err := uuid.Parse(r.ClaimID)
	if err != nil {
		return uuid.Nil, uuid.Nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("claim ID %q", r.ClaimID), "input", err)
	}
	documentID, err := uuid.Parse(r.DocumentID)
	if err != nil {
		return uuid.Nil, uuid.Nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("document ID %q", r.DocumentID), "input", err)
	}
	return claimID, documentID, nil
}

func (r PartRef) ids() (uuid.UUID, uuid.UUID, error) {
	claimID, err := uuid.Parse(r.ClaimID)
	if err != nil {
		return uuid.Nil, uuid.Nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("claim ID %q", r.ClaimID), "input", err)
	}
	partID, err := uuid.Parse(r.PartID)
	if err != nil {
		return uuid.Nil, uuid.Nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("part ID %q", r.PartID), "input", err)
	}
	return claimID, partID, nil
}

func (r DecisionRef) ids() (uuid.UUID, uuid.UUID, error) {
	claimID, err := ClaimRef{ClaimID: r.ClaimID}.id()
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	decisionID, err := uuid.Parse(r.DecisionID)
	if err != nil {
		return uuid.Nil, uuid.Nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("decision ID %q", r.DecisionID), "input", err)
	}
	return claimID, decisionID, nil
}

func (r ClaimRef) id() (uuid.UUID, error) {
	claimID, err := uuid.Parse(r.ClaimID)
	if err != nil {
		return uuid.Nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("claim ID %q", r.ClaimID), "input", err)
	}
	return claimID, nil
}

// Register registers the claim workflow and its claims-queue activities on a worker.
func Register(r worker.Registry, activities *Activities) {
	RegisterWorkflow(r)
	r.RegisterActivity(activities)
}

// WorkflowRegistry is what registers a workflow: a worker, or the replayer the replay test
// uses (worker.WorkflowReplayer).
type WorkflowRegistry interface {
	RegisterWorkflowWithOptions(w any, options sdkworkflow.RegisterOptions)
}

// RegisterWorkflow registers the claim workflow under its name, as every worker and the
// replay test do.
func RegisterWorkflow(r WorkflowRegistry) {
	r.RegisterWorkflowWithOptions(ClaimWorkflow, sdkworkflow.RegisterOptions{Name: ClaimWorkflowName})
}

// RegisterModel registers the model-calling activities on the worker that polls the model
// queue (ModelTaskQueue).
func RegisterModel(r worker.Registry, activities *ModelActivities) {
	r.RegisterActivity(activities)
}

// agentModeChange marks the workflow version that asks the worker which agent mode it runs.
// Histories from before it classify lines with the single call, as they did.
const agentModeChange = "agent-mode"

// classifyLines classifies the claim's lines in the worker's agent mode, and returns the step
// that gave up, if one did. The single call is one activity. The loop runs a turn at a time: an
// AgentTurn on the model queue makes the model call, one AgentTool per call answers it, and the
// last call's answer says whether the run ends there (a submission, the turn limit or the token
// budget); a turn the loop can't go on from ends it too. FinishAgent then stores the run's
// classification. Only IDs and counts pass through here (ADR-0004), and the loop is bounded by
// the run's turn limit, which the activities enforce and the workflow checks again.
func classifyLines(ctx, stepCtx, modelCtx sdkworkflow.Context, ref ClaimRef) (string, error) {
	mode := pipeline.AgentModeSingle
	if sdkworkflow.GetVersion(ctx, agentModeChange, sdkworkflow.DefaultVersion, 1) == 1 {
		if err := sdkworkflow.ExecuteActivity(stepCtx, activityAgentMode, ref).Get(ctx, &mode); err != nil {
			return activityAgentMode, err
		}
	}
	if mode != pipeline.AgentModeLoop {
		return activityClassifyLines, sdkworkflow.ExecuteActivity(modelCtx, activityClassifyLines, ref).Get(ctx, nil)
	}
	var start pipeline.AgentStart
	if err := sdkworkflow.ExecuteActivity(stepCtx, activityStartAgent, ref).Get(ctx, &start); err != nil {
		return activityStartAgent, err
	}
	if start.RunID == "" {
		// No policy year covers the admission: nothing to ask, and AdjudicateClaim routes it.
		return "", nil
	}
	for turn := 1; ; turn++ {
		if turn > start.MaxTurns {
			return activityAgentTurn, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("the run went past its %d turns", start.MaxTurns), errorTypePermanent, nil)
		}
		var t pipeline.AgentTurnSummary
		at := AgentRef{ClaimID: ref.ClaimID, RunID: start.RunID, Turn: turn}
		if err := sdkworkflow.ExecuteActivity(modelCtx, activityAgentTurn, at).Get(ctx, &t); err != nil {
			return activityAgentTurn, err
		}
		if t.Malformed {
			break
		}
		var answer pipeline.AgentToolSummary
		for i := range t.Calls {
			at.Call = i
			if err := sdkworkflow.ExecuteActivity(stepCtx, activityAgentTool, at).Get(ctx, &answer); err != nil {
				return activityAgentTool, err
			}
		}
		if answer.End != "" {
			break
		}
	}
	return activityFinishAgent, sdkworkflow.ExecuteActivity(stepCtx, activityFinishAgent, AgentRef{ClaimID: ref.ClaimID, RunID: start.RunID}).Get(ctx, nil)
}

// AgentSteps are the agent loop's steps on the claims queue; pipeline.Pipeline provides them.
type AgentSteps interface {
	Mode(ctx context.Context) (string, error)
	StartAgent(ctx context.Context, claimID uuid.UUID) (pipeline.AgentStart, error)
	AgentTool(ctx context.Context, claimID, runID uuid.UUID, turn, call int) (pipeline.AgentToolSummary, error)
	FinishAgent(ctx context.Context, claimID, runID uuid.UUID) error
}

// AgentTurner makes one turn of the agent loop; pipeline.Extractor provides it.
type AgentTurner interface {
	AgentTurn(ctx context.Context, claimID, runID uuid.UUID, turn int) (pipeline.AgentTurnSummary, error)
}

// AgentMode says which agent mode the worker runs: single, unless its Agent steps say loop.
func (a *Activities) AgentMode(ctx context.Context, _ ClaimRef) (string, error) {
	if a.Agent == nil {
		return pipeline.AgentModeSingle, nil
	}
	mode, err := a.Agent.Mode(ctx)
	if err != nil {
		return "", temporal.NewNonRetryableApplicationError(err.Error(), errorTypePermanent, err)
	}
	return mode, nil
}

// StartAgent stores the claim's run of the loop, once, and returns its ID and turn limit.
func (a *Activities) StartAgent(ctx context.Context, ref ClaimRef) (pipeline.AgentStart, error) {
	claimID, err := ref.id()
	if err != nil {
		return pipeline.AgentStart{}, err
	}
	if a.Agent == nil {
		return pipeline.AgentStart{}, temporal.NewNonRetryableApplicationError("the worker runs no agent loop", errorTypePermanent, nil)
	}
	s, err := a.Agent.StartAgent(ctx, claimID)
	return s, stepError(err)
}

// AgentTool answers one call of a turn and stores the result.
func (a *Activities) AgentTool(ctx context.Context, ref AgentRef) (pipeline.AgentToolSummary, error) {
	claimID, runID, err := ref.ids()
	if err != nil {
		return pipeline.AgentToolSummary{}, err
	}
	if a.Agent == nil {
		return pipeline.AgentToolSummary{}, temporal.NewNonRetryableApplicationError("the worker runs no agent loop", errorTypePermanent, nil)
	}
	s, err := a.Agent.AgentTool(ctx, claimID, runID, ref.Turn, ref.Call)
	return s, stepError(err)
}

// FinishAgent stores the finished run's classification.
func (a *Activities) FinishAgent(ctx context.Context, ref AgentRef) error {
	claimID, runID, err := ref.ids()
	if err != nil {
		return err
	}
	if a.Agent == nil {
		return temporal.NewNonRetryableApplicationError("the worker runs no agent loop", errorTypePermanent, nil)
	}
	return stepError(a.Agent.FinishAgent(ctx, claimID, runID))
}

// AgentTurn makes one model turn of the loop. It heartbeats as the other model steps do.
func (a *ModelActivities) AgentTurn(ctx context.Context, ref AgentRef) (pipeline.AgentTurnSummary, error) {
	claimID, runID, err := ref.ids()
	if err != nil {
		return pipeline.AgentTurnSummary{}, err
	}
	if a.Loop == nil {
		return pipeline.AgentTurnSummary{}, temporal.NewNonRetryableApplicationError("the model worker runs no agent loop", errorTypePermanent, nil)
	}
	stop := heartbeats(ctx, modelHeartbeatEvery)
	defer stop()
	s, err := a.Loop.AgentTurn(ctx, claimID, runID, ref.Turn)
	return s, stepError(err)
}

func (r AgentRef) ids() (uuid.UUID, uuid.UUID, error) {
	claimID, err := uuid.Parse(r.ClaimID)
	if err != nil {
		return uuid.Nil, uuid.Nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("claim ID %q", r.ClaimID), "input", err)
	}
	runID, err := uuid.Parse(r.RunID)
	if err != nil {
		return uuid.Nil, uuid.Nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("run ID %q", r.RunID), "input", err)
	}
	return claimID, runID, nil
}

// signalState is what the workflow's signal handlers keep: the selector they are added to, how
// many file checks are running, and the distinct submitted events seen. A claim waiting for
// missing documents reads it to find a resubmission (ADR 0025). Handlers only record into it;
// no handler starts a command that depends on it, so it is the same in every version.
type signalState struct {
	sel     sdkworkflow.Selector
	running int
	// submits are the distinct EventIDs of the submitted signals, in arrival order. The first
	// is the submission; each later one is a resubmission.
	submits []string
}

// noteSubmission records a submitted signal's event once, so a redelivery isn't a resubmission.
func (s *signalState) noteSubmission(eventID string) {
	if eventID == "" || slices.Contains(s.submits, eventID) {
		return
	}
	s.submits = append(s.submits, eventID)
}

// missingDocumentsChange marks the workflow version that asks for missing documents after
// grouping, waits for them and reads the files again (ADR 0025). Histories from before it go
// from GroupClaim straight to extraction.
const missingDocumentsChange = "missing-documents"

// missingDocuments is the ask (ADR 0025). RequestDocuments checks the grouped packet against
// the gating list: a claim that has everything goes straight on, and any other is asked once
// and moves to awaiting_documents. The workflow then waits for a resubmission or for the
// timer, whichever comes first, and reads the files again with no second ask. It returns the
// step that gave up, if one did.
//
// At the deadline the order matters, because a file completed as the timer fires must not be
// lost: the claim moves to validating first (which closes uploads), the signals already
// delivered are handled and the checks they started finish, and only then are the files read.
// A resubmission has no race: submitting refused while a check was pending, and moved the claim
// to submitted, so every file is checked by then. Only IDs, a bool and seconds pass through
// here (ADR-0004).
func missingDocuments(ctx, stepCtx sdkworkflow.Context, st *signalState, ref ClaimRef,
	intake func(begin bool) (string, error)) (string, error) {
	log := sdkworkflow.GetLogger(ctx)
	var ask pipeline.DocumentsAsk
	if err := sdkworkflow.ExecuteActivity(stepCtx, activityRequestDocuments, ref).Get(ctx, &ask); err != nil {
		return activityRequestDocuments, err
	}
	if !ask.Asked {
		return "", nil
	}
	log.Info("the claim is waiting for documents", "claimId", ref.ClaimID, "types", ask.Types, "waitSeconds", ask.WaitSeconds)

	baseline := len(st.submits)
	timerCtx, cancelTimer := sdkworkflow.WithCancel(ctx)
	defer cancelTimer()
	fired := false
	st.sel.AddFuture(sdkworkflow.NewTimer(timerCtx, time.Duration(ask.WaitSeconds)*time.Second), func(f sdkworkflow.Future) {
		if f.Get(ctx, nil) == nil {
			fired = true
		}
	})
	for !fired && len(st.submits) == baseline {
		st.sel.Select(ctx)
	}
	cancelTimer()

	if err := sdkworkflow.ExecuteActivity(stepCtx, activityBeginValidation, ref).Get(ctx, nil); err != nil {
		return activityBeginValidation, err
	}
	for st.sel.HasPending() || st.running > 0 {
		st.sel.Select(ctx)
	}
	resubmitted := len(st.submits) > baseline
	log.Info("the wait for documents is over", "claimId", ref.ClaimID, "resubmitted", resubmitted)
	if step, err := intake(false); err != nil {
		return step, err
	}
	var satisfied bool
	if err := sdkworkflow.ExecuteActivity(stepCtx, activityDocumentsSatisfied,
		DocumentsCheck{ClaimID: ref.ClaimID, AfterResubmission: resubmitted}).Get(ctx, &satisfied); err != nil {
		return activityDocumentsSatisfied, err
	}
	return "", nil
}

// DocumentsCheck is DocumentsSatisfied's input: the claim, and whether the wait ended in a
// resubmission rather than at the deadline.
type DocumentsCheck struct {
	ClaimID           string `json:"claimId"`
	AfterResubmission bool   `json:"afterResubmission,omitempty"`
}

// RequestDocuments asks for what the gating list finds missing, once (ADR 0025), and returns
// the page types and the wait, nothing else.
func (a *Activities) RequestDocuments(ctx context.Context, ref ClaimRef) (pipeline.DocumentsAsk, error) {
	claimID, err := ref.id()
	if err != nil {
		return pipeline.DocumentsAsk{}, err
	}
	ask, err := a.Steps.RequestDocuments(ctx, claimID)
	return ask, stepError(err)
}

// DocumentsSatisfied reports whether the gating list is now met, marking the claim's documents
// complete the first time it is.
func (a *Activities) DocumentsSatisfied(ctx context.Context, in DocumentsCheck) (bool, error) {
	claimID, err := ClaimRef{ClaimID: in.ClaimID}.id()
	if err != nil {
		return false, err
	}
	ok, err := a.Steps.DocumentsSatisfied(ctx, claimID, in.AfterResubmission)
	return ok, stepError(err)
}
