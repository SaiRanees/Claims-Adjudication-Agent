package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/api/apigen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
)

// The review queue, the lease and the decision (ADR 0024). A reviewer does all three; an admin
// can list the queue but neither lease nor decide; a submitter can do none.

// defaultPage is the queue's page size when the caller gives none (the contract's default).
const defaultPage = 50

func forbiddenRole(ctx context.Context, detail string) apigen.Problem {
	return problem(ctx, http.StatusForbidden, typeForbidden, "role_not_allowed", detail)
}

func ownClaim(ctx context.Context) apigen.Problem {
	return problem(ctx, http.StatusForbidden, typeForbidden, "own_claim", "Nobody reviews a claim they created.")
}

func conflictProblem(ctx context.Context, code, detail string) apigen.Problem {
	return problem(ctx, http.StatusConflict, typeConflict, code, detail)
}

// taskConflict is the 409 for a store error, or false when err isn't one.
func taskConflict(ctx context.Context, err error) (apigen.Problem, bool) {
	switch {
	case errors.Is(err, claims.ErrTaskLeased):
		return conflictProblem(ctx, "task_leased", "Another reviewer holds the task's lease, or you hold none. Take the task first."), true
	case errors.Is(err, claims.ErrTaskDecided):
		return conflictProblem(ctx, "task_decided", "The task is already decided."), true
	case errors.Is(err, claims.ErrStaleVersion):
		return conflictProblem(ctx, "stale_version", "The claim has moved since that version. Read it again and decide on what it shows."), true
	case errors.Is(err, claims.ErrNothingToApprove):
		return conflictProblem(ctx, "nothing_to_approve",
			"The engine couldn't run this claim, so there is no amount to approve. Correct or override the input that stopped it."), true
	case errors.Is(err, claims.ErrNoWaitingWorkflow):
		return conflictProblem(ctx, "no_waiting_workflow",
			"The claim's workflow ended before decisions existed, so nothing would act on one."), true
	}
	return apigen.Problem{}, false
}

// ListReviewTasks lists the review queue, by the claim's submission and then the task's age.
// Roles: reviewer, admin.
func (s *Server) ListReviewTasks(ctx context.Context, req apigen.ListReviewTasksRequestObject) (apigen.ListReviewTasksResponseObject, error) {
	caller, ok := principalFrom(ctx)
	if !ok {
		return nil, errors.New("no caller on an authenticated operation")
	}
	if caller.Role != platform.RoleReviewer && caller.Role != platform.RoleAdmin {
		return apigen.ListReviewTasks403ApplicationProblemPlusJSONResponse{
			ForbiddenApplicationProblemPlusJSONResponse: apigen.ForbiddenApplicationProblemPlusJSONResponse(
				forbiddenRole(ctx, "Only reviewers and admins can list the review queue.")),
		}, nil
	}
	f := claims.TaskFilter{Limit: defaultPage, HideTestClaims: s.hideTestClaims}
	if p := req.Params.Limit; p != nil {
		f.Limit = int(*p)
	}
	if p := req.Params.Status; p != nil {
		f.Status = string(*p)
	}
	if p := req.Params.ReasonCode; p != nil {
		f.Reason = *p
	}
	if p := req.Params.Cursor; p != nil {
		f.After = *p
	}
	f.ClaimID = req.Params.ClaimID
	tasks, next, err := s.claims.ListReviewTasks(ctx, f)
	if errors.Is(err, claims.ErrBadCursor) {
		return apigen.ListReviewTasks400ApplicationProblemPlusJSONResponse{
			BadRequestApplicationProblemPlusJSONResponse: apigen.BadRequestApplicationProblemPlusJSONResponse(
				validationFailed(ctx, apigen.FieldError{Pointer: "/query/cursor", Detail: "not a cursor this queue gave"})),
		}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("listing review tasks: %w", err)
	}
	page := apigen.ReviewTaskPage{Items: make([]apigen.ReviewTask, 0, len(tasks))}
	for _, t := range tasks {
		page.Items = append(page.Items, taskView(t))
	}
	if next != "" {
		page.NextCursor = &next
	}
	return apigen.ListReviewTasks200JSONResponse(page), nil
}

// ClaimReviewTask leases a task to the caller for 30 minutes, or renews their lease.
// Role: reviewer, on a claim they didn't create.
func (s *Server) ClaimReviewTask(ctx context.Context, req apigen.ClaimReviewTaskRequestObject) (apigen.ClaimReviewTaskResponseObject, error) {
	caller, ok := principalFrom(ctx)
	if !ok {
		return nil, errors.New("no caller on an authenticated operation")
	}
	if caller.Role != platform.RoleReviewer {
		return apigen.ClaimReviewTask403ApplicationProblemPlusJSONResponse{
			ForbiddenApplicationProblemPlusJSONResponse: apigen.ForbiddenApplicationProblemPlusJSONResponse(
				forbiddenRole(ctx, "Only reviewers take review tasks.")),
		}, nil
	}
	t, err := s.claims.LeaseTask(ctx, req.TaskID, caller.Subject)
	if p, ok := taskConflict(ctx, err); ok {
		return apigen.ClaimReviewTask409ApplicationProblemPlusJSONResponse{
			ConflictApplicationProblemPlusJSONResponse: apigen.ConflictApplicationProblemPlusJSONResponse(p),
		}, nil
	}
	switch {
	case errors.Is(err, claims.ErrTaskNotFound):
		return apigen.ClaimReviewTask404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: apigen.NotFoundApplicationProblemPlusJSONResponse(notFoundProblem(ctx)),
		}, nil
	case errors.Is(err, claims.ErrOwnClaim):
		return apigen.ClaimReviewTask403ApplicationProblemPlusJSONResponse{
			ForbiddenApplicationProblemPlusJSONResponse: apigen.ForbiddenApplicationProblemPlusJSONResponse(ownClaim(ctx)),
		}, nil
	case err != nil:
		return nil, fmt.Errorf("leasing task %s: %w", req.TaskID, err)
	}
	return apigen.ClaimReviewTask200JSONResponse(taskView(t)), nil
}

// DecideReviewTask records the caller's decision on a task they hold the lease on (ADR 0024).
// The changes are checked against the closed lists before the store sees them, and the store
// checks the lease, the workflow, the claim's version and each line. Role: reviewer.
func (s *Server) DecideReviewTask(ctx context.Context, req apigen.DecideReviewTaskRequestObject) (apigen.DecideReviewTaskResponseObject, error) {
	caller, ok := principalFrom(ctx)
	if !ok {
		return nil, errors.New("no caller on an authenticated operation")
	}
	if caller.Role != platform.RoleReviewer {
		return apigen.DecideReviewTask403ApplicationProblemPlusJSONResponse{
			ForbiddenApplicationProblemPlusJSONResponse: apigen.ForbiddenApplicationProblemPlusJSONResponse(
				forbiddenRole(ctx, "Only reviewers decide review tasks.")),
		}, nil
	}
	body := req.Body
	unprocessable := func(code, detail string, errs ...apigen.FieldError) apigen.DecideReviewTask422ApplicationProblemPlusJSONResponse {
		return apigen.DecideReviewTask422ApplicationProblemPlusJSONResponse{
			UnprocessableContentApplicationProblemPlusJSONResponse: apigen.UnprocessableContentApplicationProblemPlusJSONResponse(
				withErrors(problem(ctx, http.StatusUnprocessableEntity, typeUnprocessable, code, detail), errs...)),
		}
	}

	in := claims.DecisionInput{
		TaskID: req.TaskID, Reviewer: caller.Subject, Outcome: string(body.Outcome),
		ClaimVersion: body.ClaimVersion, Note: body.Note,
	}
	for _, c := range body.ReasonCodes {
		in.Reasons = append(in.Reasons, string(c))
	}
	var changes []review.Change
	var hasLine []bool
	if body.Changes != nil {
		for _, c := range *body.Changes {
			ch := claims.ChangeInput{LineItemID: c.LineItemID, Field: string(c.Field), Value: c.Value}
			in.Changes = append(in.Changes, ch)
			changes = append(changes, review.Change{Field: ch.Field, Value: ch.Value})
			hasLine = append(hasLine, ch.LineItemID != nil)
		}
	}
	if err := review.CheckDecision(in.Outcome, in.Reasons, changes, hasLine); err != nil {
		var de *review.DecisionError
		if !errors.As(err, &de) {
			return nil, err
		}
		switch {
		case de.Change >= 0:
			return unprocessable("change_not_allowed", de.Reason,
				apigen.FieldError{Pointer: fmt.Sprintf("/changes/%d", de.Change), Detail: de.Reason}), nil
		case de.Code >= 0:
			return unprocessable("reason_code_not_allowed", de.Reason,
				apigen.FieldError{Pointer: fmt.Sprintf("/reasonCodes/%d", de.Code), Detail: de.Reason}), nil
		}
		return unprocessable("change_not_allowed", de.Reason, apigen.FieldError{Pointer: "/changes", Detail: de.Reason}), nil
	}

	t, err := s.claims.Decide(ctx, in)
	if p, ok := taskConflict(ctx, err); ok {
		return apigen.DecideReviewTask409ApplicationProblemPlusJSONResponse{
			ConflictApplicationProblemPlusJSONResponse: apigen.ConflictApplicationProblemPlusJSONResponse(p),
		}, nil
	}
	var line *claims.LineError
	switch {
	case errors.Is(err, claims.ErrTaskNotFound):
		return apigen.DecideReviewTask404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: apigen.NotFoundApplicationProblemPlusJSONResponse(notFoundProblem(ctx)),
		}, nil
	case errors.Is(err, claims.ErrOwnClaim):
		return apigen.DecideReviewTask403ApplicationProblemPlusJSONResponse{
			ForbiddenApplicationProblemPlusJSONResponse: apigen.ForbiddenApplicationProblemPlusJSONResponse(ownClaim(ctx)),
		}, nil
	case errors.As(err, &line):
		return unprocessable("unknown_line", "The change names a line the claim doesn't have.",
			apigen.FieldError{Pointer: fmt.Sprintf("/changes/%d/lineItemId", line.Change), Detail: "no such line on this claim"}), nil
	case err != nil:
		return nil, fmt.Errorf("deciding task %s: %w", req.TaskID, err)
	}
	return apigen.DecideReviewTask200JSONResponse(taskView(t)), nil
}

// taskView is a task as the contract shows it.
func taskView(t claims.ReviewTask) apigen.ReviewTask {
	v := apigen.ReviewTask{
		ID: t.ID, ClaimID: t.ClaimID, ClaimedPaise: t.ClaimedPaise, AdjudicationVersion: t.AdjudicationVersion,
		Status:      apigen.ReviewTaskStatus(t.Status),
		ReasonCodes: append(make([]apigen.ReasonCode, 0, len(t.Reasons)), t.Reasons...),
		Assignee:    t.Assignee, LeaseExpiresAt: t.LeaseExpiresAt, DecidedAt: t.DecidedAt, CreatedAt: t.CreatedAt,
	}
	if t.Outcome != nil {
		o := apigen.ReviewOutcome(*t.Outcome)
		v.Outcome = &o
	}
	return v
}
