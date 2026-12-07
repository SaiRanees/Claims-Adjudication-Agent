package claims

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/audit"
)

// What the extraction and normalisation steps of the claim workflow need beyond pipeline.go
// (docs/plan/week-4.md, session 7): the answers a step already holds, the hospital register,
// the wording a claim is under, a part's rows committed together, and the checklist's event.

// StoredModelCall returns the succeeded model call for a request, and whether there is one. It
// never claims or changes a call: a step that must not ask a provider uses it to read what was
// already answered.
func (s *Store) StoredModelCall(ctx context.Context, claimID uuid.UUID, step string, requestHash [32]byte) (ModelCall, bool, error) {
	c, err := scanCall(s.db.QueryRow(ctx, `
		SELECT `+callColumns+` FROM model_calls
		WHERE claim_id = $1 AND step = $2 AND request_hash = $3 AND status = 'succeeded'`,
		claimID, step, requestHash[:]))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ModelCall{}, false, nil
	case err != nil:
		return ModelCall{}, false, fmt.Errorf("reading the stored %s model call: %w", step, err)
	}
	return c, true, nil
}

// Hospital is one entry of the hospital register (ADR 0019): a hospital by the registration
// number its pages print, and whether it bills by room category.
type Hospital struct {
	Registration        string
	Name                string
	DifferentialBilling string // yes, no or unknown
}

// Hospitals returns the whole register, by registration. The register is reference data the
// services only read.
func (s *Store) Hospitals(ctx context.Context) ([]Hospital, error) {
	rows, err := s.db.Query(ctx, `
		SELECT registration, name, differential_billing FROM hospitals ORDER BY registration`)
	if err != nil {
		return nil, fmt.Errorf("listing the hospital register: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Hospital, error) {
		var h Hospital
		err := row.Scan(&h.Registration, &h.Name, &h.DifferentialBilling)
		return h, err
	})
	if err != nil {
		return nil, fmt.Errorf("reading the hospital register: %w", err)
	}
	return out, nil
}

// MemberName returns the name of the member the claim is for, which normalisation compares
// with the discharge summary's patient.
func (s *Store) MemberName(ctx context.Context, claimID uuid.UUID) (string, error) {
	var name string
	err := s.db.QueryRow(ctx, `
		SELECT m.full_name FROM claims c
		JOIN members m ON m.id = c.member_id
		WHERE c.id = $1`, claimID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("reading claim %s's member: %w", claimID, err)
	}
	return name, nil
}

// WordingUIN returns the UIN of the policy wording the claim's member is covered by, which
// picks the lists and the rule pack that apply.
func (s *Store) WordingUIN(ctx context.Context, claimID uuid.UUID) (string, error) {
	var uin string
	err := s.db.QueryRow(ctx, `
		SELECT p.wording_uin FROM claims c
		JOIN members m ON m.id = c.member_id
		JOIN policies p ON p.id = m.policy_id
		WHERE c.id = $1`, claimID).Scan(&uin)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("reading claim %s's wording: %w", claimID, err)
	}
	return uin, nil
}

// PartFailure is a part whose extraction failed after its re-ask: recorded in the claim's
// audit chain, with a reason code, and never hidden. The claim goes on without the part.
type PartFailure struct {
	DocumentID uuid.UUID
	Job        string
	FirstPage  int
	LastPage   int
	// Reason is a code: schema, stopped, max_tokens or unsupported.
	Reason string
}

// SaveExtractions commits every row of one part's extraction in one transaction, under the
// claim's lock, and, for a part that failed, its audit event. A part already committed is left
// as it is: a retried step writes nothing twice, and the audit chain gets the failure once. It
// reports whether it wrote anything.
func (s *Store) SaveExtractions(ctx context.Context, claimID uuid.UUID, rows []ExtractionRow, failure *PartFailure) (bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("beginning the save of claim %s's extractions: %w", claimID, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if _, err := lock(ctx, tx, claimID); err != nil {
		return false, err
	}
	wrote := false
	for _, e := range rows {
		id, err := uuid.NewV7()
		if err != nil {
			return false, fmt.Errorf("making an extraction ID: %w", err)
		}
		var got uuid.UUID
		err = tx.QueryRow(ctx, `
			INSERT INTO extractions (id, claim_id, document_id, job, schema_version, request_hash, model_call_id,
			                         first_page, last_page, output, checks)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			ON CONFLICT (claim_id, job, request_hash) DO NOTHING
			RETURNING id`,
			id, claimID, e.DocumentID, e.Job, e.SchemaVersion, e.RequestHash[:], e.ModelCallID,
			e.FirstPage, e.LastPage, e.Output, e.Checks).Scan(&got)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return false, fmt.Errorf("saving the %s answer for file %s: %w", e.Job, e.DocumentID, err)
		default:
			wrote = true
		}
	}
	if failure != nil {
		match := audit.Details{"document_id": failure.DocumentID.String(), "job": failure.Job,
			"first_page": failure.FirstPage, "last_page": failure.LastPage}
		details := audit.Details{"document_id": failure.DocumentID.String(), "job": failure.Job,
			"first_page": failure.FirstPage, "last_page": failure.LastPage, "reason": failure.Reason}
		appended, err := s.appendOnce(ctx, tx, claimID, audit.ActionExtractionFailed, details, match)
		if err != nil {
			return false, err
		}
		wrote = wrote || appended
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("committing claim %s's extractions: %w", claimID, err)
	}
	return wrote, nil
}

// RecordPacketChecked appends the packet checklist's event to the claim's audit chain, once:
// the types still missing, as codes. A claim already checked is left as it is, since the chain
// is append-only and a duplicate from a retry would stay for good. It reports whether it wrote.
func (s *Store) RecordPacketChecked(ctx context.Context, claimID uuid.UUID, missing []string) (bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("beginning the packet check of claim %s: %w", claimID, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if _, err := lock(ctx, tx, claimID); err != nil {
		return false, err
	}
	details := audit.Details{"missing": strings.Join(missing, ","), "missing_count": len(missing)}
	appended, err := s.appendOnce(ctx, tx, claimID, audit.ActionPacketChecked, details, audit.Details{})
	if err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("committing the packet check of claim %s: %w", claimID, err)
	}
	return appended, nil
}

// appendOnce appends an event unless the claim's chain already holds one with the same action
// whose details contain match. The caller holds the claim's lock, so two attempts can't both
// find none.
func (s *Store) appendOnce(ctx context.Context, tx pgx.Tx, claimID uuid.UUID, action string,
	details, match audit.Details) (bool, error) {
	probe, err := json.Marshal(match)
	if err != nil {
		return false, fmt.Errorf("encoding the probe for audit event %s: %w", action, err)
	}
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM audit_events WHERE claim_id = $1 AND action = $2 AND details @> $3::jsonb)`,
		claimID, action, string(probe)).Scan(&exists); err != nil {
		return false, fmt.Errorf("looking for audit event %s on claim %s: %w", action, claimID, err)
	}
	if exists {
		return false, nil
	}
	at := s.now().UTC().Truncate(time.Microsecond)
	if _, err := audit.Append(ctx, tx, audit.Entry{
		ClaimID: claimID, At: at, Actor: WorkflowActor, Action: action, Details: details,
	}); err != nil {
		return false, err
	}
	return true, nil
}
