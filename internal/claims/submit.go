package claims

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/audit"
)

// SignalSubmitted tells a claim's workflow that the claim is submitted. The payload is
// empty; the relay adds the event ID.
const SignalSubmitted = "submitted"

// MaxPacketPages is the most pages a submitted claim's accepted files hold in all. It limits
// quota, not Temporal's history: one 300-page claim takes 60% of a day's 500 classifications on
// the free tier (ADR 0017).
const MaxPacketPages = 300

// Errors Submit returns for a claim that can't be submitted yet.
var (
	// ErrNoAcceptedDocuments: the claim has no accepted file.
	ErrNoAcceptedDocuments = errors.New("the claim has no accepted document")
	// ErrChecksPending: a file is uploaded and its check hasn't finished.
	ErrChecksPending = errors.New("a document's check hasn't finished")
	// ErrTooManyPages: the accepted files hold more than MaxPacketPages pages in all.
	ErrTooManyPages = errors.New("the accepted documents hold too many pages")
)

// Submit moves the submitter's draft claim to submitted: the status, the submitted signal
// for the workflow and the claim.submitted audit event commit together, under the claim's
// lock. It needs at least one accepted file and none still uploaded, so no check is
// pending; files still pending_upload stay out of the packet. A claim waiting for missing
// documents (awaiting_documents) is submitted again the same way, a resubmission that keeps
// its first submitted_at (ADR 0025). A claim in any other status is returned as it is, so
// submitting again gets the current state.
//
// Because complete takes the same lock and refuses a claim past draft, an upload and a
// submission can't both commit: whichever locks second sees the other's result.
func (s *Store) Submit(ctx context.Context, principal string, claimID uuid.UUID) (Claim, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Claim{}, fmt.Errorf("beginning the submission: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	c, err := lockOwned(ctx, tx, claimID, principal)
	if err != nil {
		return Claim{}, err
	}
	resubmission := c.Status == StatusAwaitingDocuments
	if c.Status != StatusDraft && !resubmission {
		return c, nil
	}

	var accepted, uploaded, pages int32
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE status = 'accepted'), count(*) FILTER (WHERE status = 'uploaded'),
		       coalesce(sum(page_count) FILTER (WHERE status = 'accepted'), 0)
		FROM documents WHERE claim_id = $1`, c.ID).Scan(&accepted, &uploaded, &pages); err != nil {
		return Claim{}, fmt.Errorf("counting claim %s's documents: %w", c.ID, err)
	}
	switch {
	case uploaded > 0:
		return Claim{}, ErrChecksPending
	case accepted == 0:
		return Claim{}, ErrNoAcceptedDocuments
	case pages > MaxPacketPages:
		return Claim{}, ErrTooManyPages
	}

	at := s.now().UTC().Truncate(time.Microsecond)
	c, err = scanClaim(tx.QueryRow(ctx, `
		UPDATE claims SET status = 'submitted', submitted_at = coalesce(submitted_at, $2)
		WHERE id = $1 AND version = $3
		RETURNING `+claimColumns, c.ID, at, c.Version))
	if err != nil {
		return Claim{}, fmt.Errorf("submitting claim %s: %w", claimID, err)
	}
	if err := queue(ctx, tx, c, "workflow_signal", SignalSubmitted, struct{}{}); err != nil {
		return Claim{}, fmt.Errorf("queueing the %s signal: %w", SignalSubmitted, err)
	}
	if _, err := audit.Append(ctx, tx, audit.Entry{
		ClaimID: c.ID,
		At:      at,
		Actor:   audit.Actor{Type: audit.ActorUser, ID: principal},
		Action:  audit.ActionClaimSubmitted,
		Details: submittedDetails(accepted, resubmission),
	}); err != nil {
		return Claim{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Claim{}, fmt.Errorf("committing the submission: %w", err)
	}
	return c, nil
}

// submittedDetails is the claim.submitted event's details: the count of accepted files, and
// "resubmission" only for a claim waiting for documents, so a first submission's event is
// what it always was.
func submittedDetails(accepted int32, resubmission bool) audit.Details {
	d := audit.Details{"acceptedDocuments": accepted}
	if resubmission {
		d["resubmission"] = "true"
	}
	return d
}
