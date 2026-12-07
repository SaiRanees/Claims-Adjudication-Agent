package claims

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/audit"
)

// WorkflowActor is the audit actor for the status moves the claim workflow makes.
var WorkflowActor = audit.Actor{Type: audit.ActorService, ID: "workflow"}

// ErrBadTransition: the claim can't move from its status to the one asked for.
var ErrBadTransition = errors.New("the claim can't move to that status")

// Reason codes a move to failed records (audit details, never free text).
const (
	// FailedStalled: the model's limits or availability held a step up for about an hour.
	FailedStalled = "stalled"
	// FailedDailyLimit: the day's request limit was used, which waiting an hour can't undo.
	FailedDailyLimit = "daily_limit"
	// FailedRetriesExhausted: a step failed more often than its retry policy allows.
	FailedRetriesExhausted = "retries_exhausted"
	// FailedPermanent: a step failed in a way retrying can't fix.
	FailedPermanent = "permanent"
)

// moves lists, for each status the workflow moves a claim to, the statuses it may leave.
var moves = map[Status][]Status{
	// A claim leaves awaiting_documents for validating at the deadline (ADR 0025); a
	// resubmission moves it to submitted first, in the API.
	StatusValidating:        {StatusSubmitted, StatusAwaitingDocuments},
	StatusAwaitingDocuments: {StatusValidating},
	StatusExtracting:        {StatusValidating},
	StatusAdjudicating:      {StatusExtracting},
	StatusFailed: {StatusSubmitted, StatusValidating, StatusAwaitingDocuments, StatusExtracting,
		StatusAdjudicating, StatusInReview},
}

// MoveStatus moves a claim to a status the workflow drives, with its audit event, under the
// claim's lock. A claim already at the status is returned as it is, so a retried step
// changes and records nothing twice. A move the table doesn't allow is ErrBadTransition.
// reason is a code and is recorded only for a move to failed.
func (s *Store) MoveStatus(ctx context.Context, claimID uuid.UUID, to Status, reason string) (Claim, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Claim{}, fmt.Errorf("beginning the move to %s: %w", to, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	c, err := lock(ctx, tx, claimID)
	if err != nil {
		return Claim{}, err
	}
	if c.Status == to {
		return c, nil
	}
	if !slices.Contains(moves[to], c.Status) {
		return Claim{}, fmt.Errorf("%w: from %s to %s", ErrBadTransition, c.Status, to)
	}
	from := c.Status
	at := s.now().UTC().Truncate(time.Microsecond)
	c, err = scanClaim(tx.QueryRow(ctx, `
		UPDATE claims SET status = $2 WHERE id = $1 AND version = $3
		RETURNING `+claimColumns, c.ID, string(to), c.Version))
	if err != nil {
		return Claim{}, fmt.Errorf("moving claim %s to %s: %w", claimID, to, err)
	}
	details := audit.Details{"from": string(from), "to": string(to)}
	if to == StatusFailed && reason != "" {
		details["reason"] = reason
	}
	if _, err := audit.Append(ctx, tx, audit.Entry{
		ClaimID: c.ID, At: at, Actor: WorkflowActor, Action: audit.ActionClaimStatusChanged, Details: details,
	}); err != nil {
		return Claim{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Claim{}, fmt.Errorf("committing the move to %s: %w", to, err)
	}
	return c, nil
}
