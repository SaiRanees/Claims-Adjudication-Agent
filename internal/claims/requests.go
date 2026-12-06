package claims

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/audit"
)

// DocumentRequest is the one ask a claim gets for missing documents (ADR 0025).
type DocumentRequest struct {
	ID      uuid.UUID
	ClaimID uuid.UUID
	// Types are the page types asked for, from the gating list's closed set.
	Types       []string
	WaitSeconds int32
	CreatedAt   time.Time
	DueAt       time.Time
}

// ErrNoWait: a request's wait must be a second or more.
var ErrNoWait = errors.New("a request for documents needs a wait of a second or more")

// RequestDocuments records the claim's ask for missing documents: the request, a
// documents.requested audit event and the move validating → awaiting_documents, in one
// transaction under the claim's lock. A claim that already has its request returns it with
// created false and changes nothing, so a retried step finds the wait it first stored.
// The claim must be validating when it is asked.
func (s *Store) RequestDocuments(ctx context.Context, claimID uuid.UUID, types []string, wait time.Duration) (DocumentRequest, bool, error) {
	if wait < time.Second {
		return DocumentRequest{}, false, ErrNoWait
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return DocumentRequest{}, false, fmt.Errorf("beginning the request for documents: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	c, err := lock(ctx, tx, claimID)
	if err != nil {
		return DocumentRequest{}, false, err
	}
	if req, ok, err := documentRequest(ctx, tx, claimID); err != nil || ok {
		return req, false, err
	}
	if c.Status != StatusValidating {
		return DocumentRequest{}, false, fmt.Errorf("%w: from %s to %s", ErrBadTransition, c.Status, StatusAwaitingDocuments)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return DocumentRequest{}, false, fmt.Errorf("making a request ID: %w", err)
	}
	at := s.now().UTC().Truncate(time.Second)
	waitSeconds := int32(wait / time.Second) //nolint:gosec // a wait of days, checked above zero
	req := DocumentRequest{
		ID: id, ClaimID: claimID, Types: types, WaitSeconds: waitSeconds,
		CreatedAt: at, DueAt: at.Add(time.Duration(waitSeconds) * time.Second),
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO document_requests (id, claim_id, types, wait_seconds, created_at, due_at)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		req.ID, req.ClaimID, req.Types, req.WaitSeconds, req.CreatedAt, req.DueAt); err != nil {
		return DocumentRequest{}, false, fmt.Errorf("saving claim %s's request for documents: %w", claimID, err)
	}
	if _, err := scanClaim(tx.QueryRow(ctx, `
		UPDATE claims SET status = $2 WHERE id = $1 AND version = $3 RETURNING `+claimColumns,
		c.ID, string(StatusAwaitingDocuments), c.Version)); err != nil {
		return DocumentRequest{}, false, fmt.Errorf("moving claim %s to %s: %w", claimID, StatusAwaitingDocuments, err)
	}
	for _, e := range []audit.Entry{
		{ClaimID: claimID, At: at, Actor: WorkflowActor, Action: audit.ActionDocumentsRequested, Details: audit.Details{
			"requestId": req.ID.String(), "types": strings.Join(req.Types, ","), "waitSeconds": req.WaitSeconds}},
		{ClaimID: claimID, At: at, Actor: WorkflowActor, Action: audit.ActionClaimStatusChanged, Details: audit.Details{
			"from": string(StatusValidating), "to": string(StatusAwaitingDocuments)}},
	} {
		if _, err := audit.Append(ctx, tx, e); err != nil {
			return DocumentRequest{}, false, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return DocumentRequest{}, false, fmt.Errorf("committing the request for documents: %w", err)
	}
	return req, true, nil
}

// DocumentRequest returns the claim's request, and whether it has one.
func (s *Store) DocumentRequest(ctx context.Context, claimID uuid.UUID) (DocumentRequest, bool, error) {
	return documentRequest(ctx, s.db, claimID)
}

func documentRequest(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, claimID uuid.UUID) (DocumentRequest, bool, error) {
	var r DocumentRequest
	err := q.QueryRow(ctx, `
		SELECT id, claim_id, types, wait_seconds, created_at, due_at FROM document_requests WHERE claim_id = $1`,
		claimID).Scan(&r.ID, &r.ClaimID, &r.Types, &r.WaitSeconds, &r.CreatedAt, &r.DueAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return DocumentRequest{}, false, nil
	}
	if err != nil {
		return DocumentRequest{}, false, fmt.Errorf("reading claim %s's request for documents: %w", claimID, err)
	}
	r.CreatedAt, r.DueAt = r.CreatedAt.UTC(), r.DueAt.UTC()
	return r, true, nil
}

// MarkDocumentsComplete records the time the claim's documents were first found to satisfy
// the gating list, once, with a documents.complete audit event (ADR 0025). A claim already
// marked is left as it is, and reports false.
func (s *Store) MarkDocumentsComplete(ctx context.Context, claimID uuid.UUID, afterResubmission bool) (bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("beginning the documents-complete mark: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if _, err := lock(ctx, tx, claimID); err != nil {
		return false, err
	}
	at := s.now().UTC().Truncate(time.Microsecond)
	tag, err := tx.Exec(ctx, `UPDATE claims SET documents_complete_at = $2 WHERE id = $1 AND documents_complete_at IS NULL`, claimID, at)
	if err != nil {
		return false, fmt.Errorf("marking claim %s's documents complete: %w", claimID, err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if _, err := audit.Append(ctx, tx, audit.Entry{
		ClaimID: claimID, At: at, Actor: WorkflowActor, Action: audit.ActionDocumentsComplete,
		Details: audit.Details{"afterResubmission": strconv.FormatBool(afterResubmission)},
	}); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("committing the documents-complete mark: %w", err)
	}
	return true, nil
}
