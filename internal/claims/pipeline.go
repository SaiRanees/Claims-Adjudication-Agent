package claims

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// What the extraction steps of the claim workflow store (docs/plan/week-4.md, "Data"): the
// pages of each accepted file, how grouping split them into parts, every model answer, and
// the model calls behind them. The tables are insert-only for the app role, except
// model_calls, whose rows move from started to succeeded or failed.
//
// Page text and extracted fields are document content. They live here and never in logs,
// traces, audit events or Temporal.

// AcceptedDocuments returns the claim's accepted files in claim order: the order they were
// registered in, which is the order later steps read them in.
func (s *Store) AcceptedDocuments(ctx context.Context, claimID uuid.UUID) ([]Document, error) {
	docs, err := s.Documents(ctx, claimID)
	if err != nil {
		return nil, err
	}
	accepted := docs[:0]
	for _, d := range docs {
		if d.Status == DocumentAccepted {
			accepted = append(accepted, d)
		}
	}
	return accepted, nil
}

// PageRow is one page of an accepted file as stored.
type PageRow struct {
	PageNumber   int
	Fingerprint  string
	HasTextLayer bool
	Text         string
	// Spans is the page's text spans with their boxes, as JSON.
	Spans json.RawMessage
	// RepeatsDocumentID and RepeatsPage name the earlier page of the claim this one repeats.
	RepeatsDocumentID *uuid.UUID
	RepeatsPage       *int
}

// PageFingerprint is a stored page's place in its claim and its fingerprint.
type PageFingerprint struct {
	DocumentID  uuid.UUID
	PageNumber  int
	Fingerprint string
}

// SavePages commits every page of an accepted file in one transaction, under the claim's
// lock, and reports whether it wrote them. A file that already has pages is left as it is,
// so a retried preparation changes nothing. The rows must come in page order, and a page's
// repeat must be a page already stored.
func (s *Store) SavePages(ctx context.Context, claimID, documentID uuid.UUID, rows []PageRow) (bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("beginning the save of file %s's pages: %w", documentID, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if _, err := lock(ctx, tx, claimID); err != nil {
		return false, err
	}
	var accepted bool
	if err := tx.QueryRow(ctx, `
		SELECT status = 'accepted' FROM documents WHERE id = $1 AND claim_id = $2`, documentID, claimID).Scan(&accepted); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrDocumentNotFound
		}
		return false, fmt.Errorf("reading file %s: %w", documentID, err)
	}
	if !accepted {
		return false, fmt.Errorf("file %s is not accepted: %w", documentID, ErrNotAccepted)
	}
	var have int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM document_pages WHERE document_id = $1`, documentID).Scan(&have); err != nil {
		return false, fmt.Errorf("counting file %s's pages: %w", documentID, err)
	}
	if have > 0 {
		return false, nil
	}
	for _, r := range rows {
		if _, err := tx.Exec(ctx, `
			INSERT INTO document_pages (document_id, page_number, fingerprint, has_text_layer, text, spans,
			                            repeats_document_id, repeats_page_number)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			documentID, r.PageNumber, r.Fingerprint, r.HasTextLayer, r.Text, r.Spans,
			r.RepeatsDocumentID, r.RepeatsPage); err != nil {
			return false, fmt.Errorf("saving file %s's page %d: %w", documentID, r.PageNumber, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("committing file %s's pages: %w", documentID, err)
	}
	return true, nil
}

// ErrNotAccepted: the file isn't accepted, so its pages aren't read.
var ErrNotAccepted = errors.New("the document is not accepted")

// Pages returns an accepted file's stored pages in page order. A file not yet prepared has
// none.
func (s *Store) Pages(ctx context.Context, claimID, documentID uuid.UUID) ([]PageRow, error) {
	rows, err := s.db.Query(ctx, `
		SELECT p.page_number, p.fingerprint, p.has_text_layer, p.text, p.spans,
		       p.repeats_document_id, p.repeats_page_number
		FROM document_pages p JOIN documents d ON d.id = p.document_id
		WHERE d.id = $1 AND d.claim_id = $2
		ORDER BY p.page_number`, documentID, claimID)
	if err != nil {
		return nil, fmt.Errorf("listing file %s's pages: %w", documentID, err)
	}
	pages, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (PageRow, error) {
		var r PageRow
		err := row.Scan(&r.PageNumber, &r.Fingerprint, &r.HasTextLayer, &r.Text, &r.Spans,
			&r.RepeatsDocumentID, &r.RepeatsPage)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("reading file %s's pages: %w", documentID, err)
	}
	return pages, nil
}

// EarlierPageFingerprints returns the fingerprints of the claim's pages in files registered
// before documentID, in claim order, which documents.Repeats compares a new file's pages with.
func (s *Store) EarlierPageFingerprints(ctx context.Context, claimID, documentID uuid.UUID) ([]PageFingerprint, error) {
	rows, err := s.db.Query(ctx, `
		SELECT p.document_id, p.page_number, p.fingerprint
		FROM document_pages p JOIN documents d ON d.id = p.document_id
		WHERE d.claim_id = $1
		  AND (d.created_at, d.id) < (SELECT created_at, id FROM documents WHERE id = $2 AND claim_id = $1)
		ORDER BY d.created_at, d.id, p.page_number`, claimID, documentID)
	if err != nil {
		return nil, fmt.Errorf("listing the pages before file %s: %w", documentID, err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (PageFingerprint, error) {
		var f PageFingerprint
		err := row.Scan(&f.DocumentID, &f.PageNumber, &f.Fingerprint)
		return f, err
	})
	if err != nil {
		return nil, fmt.Errorf("reading the pages before file %s: %w", documentID, err)
	}
	return out, nil
}

// PartRow is a logical document inside one file: a type and a page range.
type PartRow struct {
	ID             uuid.UUID
	DocumentID     uuid.UUID
	Type           string
	FirstPage      int
	LastPage       int
	DocumentNumber *string
	Relabelled     []int32
}

// SaveParts commits a claim's parts in one transaction, under the claim's lock, and reports
// whether it wrote any. A file that already has parts is left as it is, so running grouping
// again writes nothing new, and a file added after a request for documents (ADR 0025) gets its
// parts without the others' changing.
func (s *Store) SaveParts(ctx context.Context, claimID uuid.UUID, rows []PartRow) (bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("beginning the save of claim %s's parts: %w", claimID, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if _, err := lock(ctx, tx, claimID); err != nil {
		return false, err
	}
	grouped := map[uuid.UUID]bool{}
	have, err := tx.Query(ctx, `
		SELECT DISTINCT p.document_id FROM document_parts p JOIN documents d ON d.id = p.document_id WHERE d.claim_id = $1`,
		claimID)
	if err != nil {
		return false, fmt.Errorf("listing claim %s's grouped files: %w", claimID, err)
	}
	for have.Next() {
		var id uuid.UUID
		if err := have.Scan(&id); err != nil {
			have.Close()
			return false, fmt.Errorf("reading claim %s's grouped files: %w", claimID, err)
		}
		grouped[id] = true
	}
	if err := have.Err(); err != nil {
		return false, fmt.Errorf("reading claim %s's grouped files: %w", claimID, err)
	}
	wrote := false
	for _, r := range rows {
		if grouped[r.DocumentID] {
			continue
		}
		wrote = true
		relabelled := r.Relabelled
		if relabelled == nil {
			relabelled = []int32{}
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO document_parts (id, document_id, type, first_page, last_page, document_number, relabelled_pages)
			SELECT $1, d.id, $3, $4, $5, $6, $7 FROM documents d WHERE d.id = $2 AND d.claim_id = $8`,
			r.ID, r.DocumentID, r.Type, r.FirstPage, r.LastPage, r.DocumentNumber, relabelled, claimID); err != nil {
			return false, fmt.Errorf("saving part %s: %w", r.ID, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("committing claim %s's parts: %w", claimID, err)
	}
	return wrote, nil
}

// Parts returns the claim's parts in claim order.
func (s *Store) Parts(ctx context.Context, claimID uuid.UUID) ([]PartRow, error) {
	rows, err := s.db.Query(ctx, `
		SELECT p.id, p.document_id, p.type, p.first_page, p.last_page, p.document_number, p.relabelled_pages
		FROM document_parts p JOIN documents d ON d.id = p.document_id
		WHERE d.claim_id = $1
		ORDER BY d.created_at, d.id, p.first_page`, claimID)
	if err != nil {
		return nil, fmt.Errorf("listing claim %s's parts: %w", claimID, err)
	}
	parts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (PartRow, error) {
		var r PartRow
		err := row.Scan(&r.ID, &r.DocumentID, &r.Type, &r.FirstPage, &r.LastPage, &r.DocumentNumber, &r.Relabelled)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("reading claim %s's parts: %w", claimID, err)
	}
	return parts, nil
}

// ExtractionRow is one model answer for a page or page range of a file, with each check's
// result.
type ExtractionRow struct {
	ID            uuid.UUID
	ClaimID       uuid.UUID
	DocumentID    uuid.UUID
	Job           string
	SchemaVersion string // such as page_classification.v1
	RequestHash   [32]byte
	ModelCallID   uuid.UUID
	FirstPage     int
	LastPage      int
	// Output is the decoded answer as the job's Go type encodes it; Checks is an object of
	// each check's name and result.
	Output    json.RawMessage
	Checks    json.RawMessage
	CreatedAt time.Time
}

const extractionColumns = `id, claim_id, document_id, job, schema_version, request_hash, model_call_id,
	first_page, last_page, output, checks, created_at`

// SaveExtraction inserts an answer and reports whether it was new. An answer for the same
// claim, job and request hash is left as it is, so a retried step doesn't add a second row.
func (s *Store) SaveExtraction(ctx context.Context, e ExtractionRow) (bool, error) {
	if e.ID == uuid.Nil {
		id, err := uuid.NewV7()
		if err != nil {
			return false, fmt.Errorf("making an extraction ID: %w", err)
		}
		e.ID = id
	}
	var id uuid.UUID
	err := s.db.QueryRow(ctx, `
		INSERT INTO extractions (id, claim_id, document_id, job, schema_version, request_hash, model_call_id,
		                         first_page, last_page, output, checks)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (claim_id, job, request_hash) DO NOTHING
		RETURNING id`,
		e.ID, e.ClaimID, e.DocumentID, e.Job, e.SchemaVersion, e.RequestHash[:], e.ModelCallID,
		e.FirstPage, e.LastPage, e.Output, e.Checks).Scan(&id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("saving the %s answer for file %s: %w", e.Job, e.DocumentID, err)
	}
	return true, nil
}

// Extractions returns a file's stored answers for one job, by first page and then oldest
// first.
func (s *Store) Extractions(ctx context.Context, claimID, documentID uuid.UUID, job string) ([]ExtractionRow, error) {
	rows, err := s.db.Query(ctx, `
		SELECT `+extractionColumns+` FROM extractions
		WHERE claim_id = $1 AND document_id = $2 AND job = $3
		ORDER BY first_page, created_at, id`, claimID, documentID, job)
	if err != nil {
		return nil, fmt.Errorf("listing file %s's %s answers: %w", documentID, job, err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ExtractionRow, error) {
		var e ExtractionRow
		var hash []byte
		err := row.Scan(&e.ID, &e.ClaimID, &e.DocumentID, &e.Job, &e.SchemaVersion, &hash, &e.ModelCallID,
			&e.FirstPage, &e.LastPage, &e.Output, &e.Checks, &e.CreatedAt)
		copy(e.RequestHash[:], hash)
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("reading file %s's %s answers: %w", documentID, job, err)
	}
	return out, nil
}

// ModelCallStatus is where a model call is.
type ModelCallStatus string

// The statuses of a model_calls row.
const (
	CallStarted   ModelCallStatus = "started"
	CallSucceeded ModelCallStatus = "succeeded"
	CallFailed    ModelCallStatus = "failed"
)

// ModelCallKey names a model call: the claim, the step and the request's hash, which are
// unique together, so a retried step finds its call instead of paying for it again.
type ModelCallKey struct {
	ClaimID     uuid.UUID
	Step        string
	RequestHash [32]byte
	Provider    string
	Model       string
	PromptHash  [32]byte
}

// ModelCall is a model_calls row as the steps use it.
type ModelCall struct {
	ID          uuid.UUID
	Status      ModelCallStatus
	Attempts    int32
	StartedAt   time.Time
	ResponseKey *string
}

// CallDisposition says what a step does with the call it claimed.
type CallDisposition int

const (
	// CallOwned: this attempt makes the call.
	CallOwned CallDisposition = iota
	// CallStored: the call already succeeded and its response is stored.
	CallStored
)

// ErrCallInFlight: another attempt's call for the same request started less than the stale
// interval ago, so it may still be running.
var ErrCallInFlight = errors.New("another attempt's model call is still in flight")

const callColumns = `id, status, attempts, started_at, response_object_key`

func scanCall(row pgx.Row) (ModelCall, error) {
	var c ModelCall
	err := row.Scan(&c.ID, &c.Status, &c.Attempts, &c.StartedAt, &c.ResponseKey)
	return c, err
}

// ClaimModelCall claims a model call before it is made, and says what to do:
//
//   - no row: it inserts one as started, and the attempt owns the call;
//   - a succeeded row: the response is stored, and the step reuses it (CallStored);
//   - a failed row, or a started one older than staleAfter: the attempt takes it over by
//     raising attempts under an optimistic check (WHERE attempts = the value it read), so
//     two attempts can't both take the same over;
//   - a started row younger than staleAfter: ErrCallInFlight.
//
// A call can be paid twice only when an attempt died or timed out mid-call, and attempts
// records it (ADR 0017). staleAfter must be longer than any single call can run.
func (s *Store) ClaimModelCall(ctx context.Context, k ModelCallKey, staleAfter time.Duration) (ModelCall, CallDisposition, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return ModelCall{}, 0, fmt.Errorf("making a model call ID: %w", err)
	}
	for range 3 {
		c, err := scanCall(s.db.QueryRow(ctx, `
			INSERT INTO model_calls (id, claim_id, step, request_hash, provider, model, prompt_hash)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (claim_id, step, request_hash) DO NOTHING
			RETURNING `+callColumns,
			id, k.ClaimID, k.Step, k.RequestHash[:], k.Provider, k.Model, k.PromptHash[:]))
		if err == nil {
			return c, CallOwned, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return ModelCall{}, 0, fmt.Errorf("claiming the %s model call: %w", k.Step, err)
		}
		cur, err := scanCall(s.db.QueryRow(ctx, `
			SELECT `+callColumns+` FROM model_calls WHERE claim_id = $1 AND step = $2 AND request_hash = $3`,
			k.ClaimID, k.Step, k.RequestHash[:]))
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return ModelCall{}, 0, fmt.Errorf("reading the %s model call: %w", k.Step, err)
		}
		if cur.Status == CallSucceeded {
			return cur, CallStored, nil
		}
		taken, err := scanCall(s.db.QueryRow(ctx, `
			UPDATE model_calls
			SET status = 'started', attempts = attempts + 1, finished_at = NULL, error_code = NULL
			WHERE id = $1 AND attempts = $2
			  AND (status = 'failed'
			       OR (status = 'started' AND started_at < now() - $3::double precision * interval '1 second'))
			RETURNING `+callColumns, cur.ID, cur.Attempts, staleAfter.Seconds()))
		switch {
		case err == nil:
			return taken, CallOwned, nil
		case !errors.Is(err, pgx.ErrNoRows):
			return ModelCall{}, 0, fmt.Errorf("taking over the %s model call: %w", k.Step, err)
		case cur.Status == CallStarted:
			return ModelCall{}, 0, ErrCallInFlight
		}
		// A failed row someone else took first: read it again.
	}
	return ModelCall{}, 0, ErrCallInFlight
}

// ModelCallDone is what a succeeded call records: where its response is kept, and its cost.
type ModelCallDone struct {
	// ResponseKey is the object that holds the response. The object is written first, so a
	// succeeded row always names one that exists.
	ResponseKey       string
	InputTokens       int64
	OutputTokens      int64 // output and thinking tokens, which are billed alike
	CachedInputTokens int64
	CostMicros        int64
	LatencyMS         int64
}

// CompleteModelCall marks a call succeeded with its stored response. It returns the row as
// it ends up and whether this attempt's response is the one recorded: when another attempt
// succeeded first, that attempt's row stays and false comes back, so the caller reads the
// response the row names.
func (s *Store) CompleteModelCall(ctx context.Context, claimID, callID uuid.UUID, d ModelCallDone) (ModelCall, bool, error) {
	c, err := scanCall(s.db.QueryRow(ctx, `
		UPDATE model_calls
		SET status = 'succeeded', response_object_key = $3, input_tokens = $4, output_tokens = $5,
		    cache_read_tokens = $6, cost_usd_micros = $7, latency_ms = $8, error_code = NULL, finished_at = now()
		WHERE id = $1 AND claim_id = $2 AND status <> 'succeeded'
		RETURNING `+callColumns,
		callID, claimID, d.ResponseKey, d.InputTokens, d.OutputTokens, d.CachedInputTokens, d.CostMicros, d.LatencyMS))
	if err == nil {
		return c, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return ModelCall{}, false, fmt.Errorf("completing model call %s: %w", callID, err)
	}
	c, err = scanCall(s.db.QueryRow(ctx, `
		SELECT `+callColumns+` FROM model_calls WHERE id = $1 AND claim_id = $2`, callID, claimID))
	if err != nil {
		return ModelCall{}, false, fmt.Errorf("reading model call %s: %w", callID, err)
	}
	return c, false, nil
}

// ReleaseModelCall marks a call this attempt owns as failed, with a code, so the next
// attempt can take it over at once. A call another attempt took over or completed is left
// alone. Callers pass a context that outlives the attempt's own.
func (s *Store) ReleaseModelCall(ctx context.Context, callID uuid.UUID, attempts int32, code string) error {
	var id uuid.UUID
	err := s.db.QueryRow(ctx, `
		UPDATE model_calls SET status = 'failed', error_code = $3, finished_at = now()
		WHERE id = $1 AND attempts = $2 AND status = 'started'
		RETURNING id`, callID, attempts, code).Scan(&id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("releasing model call %s: %w", callID, err)
	}
	return nil
}
