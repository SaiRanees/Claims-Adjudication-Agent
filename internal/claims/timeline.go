package claims

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/audit"
)

// StatusEvent is a status the claim reached and when, read from its audit chain.
type StatusEvent struct {
	Status Status
	At     time.Time
}

// StatusEvents returns every status the claim has had, oldest first, in its audit chain's
// order: claim.created is draft, claim.submitted is submitted, and each claim.status_changed is
// the status it reached (its "to"). Every write that changes a claim's status appends one of
// these in the same transaction, so the list ends at the claim's current status.
func (s *Store) StatusEvents(ctx context.Context, claimID uuid.UUID) ([]StatusEvent, error) {
	rows, err := s.db.Query(ctx, `
		SELECT CASE action WHEN $2 THEN 'draft' WHEN $3 THEN 'submitted' ELSE details->>'to' END, occurred_at
		FROM audit_events
		WHERE claim_id = $1 AND action IN ($2, $3, $4)
		ORDER BY seq`,
		claimID, audit.ActionClaimCreated, audit.ActionClaimSubmitted, audit.ActionClaimStatusChanged)
	if err != nil {
		return nil, fmt.Errorf("listing claim %s's status events: %w", claimID, err)
	}
	defer rows.Close()
	events, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (StatusEvent, error) {
		var e StatusEvent
		err := row.Scan(&e.Status, &e.At)
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("reading claim %s's status events: %w", claimID, err)
	}
	return events, nil
}

// AuditEvents reads one page of the claim's audit chain, in chain order: at most limit events
// whose seq is above after.
func (s *Store) AuditEvents(ctx context.Context, claimID uuid.UUID, after int32, limit int) ([]audit.Record, error) {
	return audit.ListAfter(ctx, s.db, claimID, after, limit)
}
