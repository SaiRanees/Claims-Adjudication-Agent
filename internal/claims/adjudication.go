package claims

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/audit"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules/money"
)

// The draft, the classification, the adjudication and the review task
// (migration 000004, week 5 session 2). Every write is under the claim's lock
// and idempotent: a retried step writes nothing twice, and a different draft
// for a claim that has one is an error, never an overwrite.

var (
	// ErrDraftDiffers: the claim has a stored draft whose lines differ.
	ErrDraftDiffers = errors.New("the claim already has a different draft")
	// ErrNoDraft: the claim has no stored draft.
	ErrNoDraft = errors.New("the claim has no stored draft")
	// ErrNoAdjudication: the claim has no adjudication, because it hasn't
	// reached one or because the engine couldn't run.
	ErrNoAdjudication = errors.New("the claim has no adjudication")
	// ErrNoCover: no policy year of the claim's member covers its admission.
	ErrNoCover = errors.New("no policy year covers the claim's admission")
)

// DraftRow is a draft to store: its header (the draft without its lines, as
// JSON), the SHA-256 of its encoded lines, and the lines.
type DraftRow struct {
	Header      json.RawMessage
	LinesSHA256 [32]byte
	Lines       []LineItemRow
}

// LineItemRow is one draft line. A value that wasn't printed is nil.
type LineItemRow struct {
	Label          string
	DocumentID     uuid.UUID
	Page           int32
	BillType       string
	ServiceDate    *time.Time
	Description    string
	Quantity       *int64
	UnitPricePaise *int64
	AmountPaise    *int64
	Candidates     json.RawMessage
	Flags          []string
}

// SaveDraft stores the claim's draft and its lines once. The same draft again
// (the same lines' hash) changes nothing; a different one is ErrDraftDiffers.
// It returns each line's ID by label, and whether it wrote.
func (s *Store) SaveDraft(ctx context.Context, claimID uuid.UUID, d DraftRow) (map[string]uuid.UUID, bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("beginning the save of claim %s's draft: %w", claimID, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := lock(ctx, tx, claimID); err != nil {
		return nil, false, err
	}
	var stored []byte
	err = tx.QueryRow(ctx, `SELECT lines_sha256 FROM claim_drafts WHERE claim_id = $1`, claimID).Scan(&stored)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return nil, false, fmt.Errorf("reading claim %s's draft: %w", claimID, err)
	case !slices.Equal(stored, d.LinesSHA256[:]):
		return nil, false, fmt.Errorf("%w: claim %s", ErrDraftDiffers, claimID)
	default:
		ids, err := lineIDs(ctx, tx, claimID)
		return ids, false, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO claim_drafts (claim_id, header, lines_sha256, line_count) VALUES ($1, $2, $3, $4)`,
		claimID, d.Header, d.LinesSHA256[:], len(d.Lines)); err != nil {
		return nil, false, fmt.Errorf("saving claim %s's draft: %w", claimID, err)
	}
	ids := map[string]uuid.UUID{}
	for _, l := range d.Lines {
		id, err := uuid.NewV7()
		if err != nil {
			return nil, false, fmt.Errorf("making a line ID: %w", err)
		}
		flags := l.Flags
		if flags == nil {
			flags = []string{}
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO line_items (id, claim_id, label, document_id, page_number, bill_type, service_date,
			                        description, quantity, unit_price_paise, amount_paise, candidates, flags)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
			id, claimID, l.Label, l.DocumentID, l.Page, l.BillType, l.ServiceDate, l.Description,
			l.Quantity, l.UnitPricePaise, l.AmountPaise, l.Candidates, flags); err != nil {
			return nil, false, fmt.Errorf("saving line %s of claim %s: %w", l.Label, claimID, err)
		}
		ids[l.Label] = id
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, false, fmt.Errorf("committing claim %s's draft: %w", claimID, err)
	}
	return ids, true, nil
}

// Draft reads the claim's stored draft: its header, its lines' hash and its
// lines, in no particular order. A claim with none is ErrNoDraft.
func (s *Store) Draft(ctx context.Context, claimID uuid.UUID) (DraftRow, error) {
	var d DraftRow
	var sum []byte
	err := s.db.QueryRow(ctx, `SELECT header, lines_sha256 FROM claim_drafts WHERE claim_id = $1`, claimID).Scan(&d.Header, &sum)
	if errors.Is(err, pgx.ErrNoRows) {
		return DraftRow{}, fmt.Errorf("%w: claim %s", ErrNoDraft, claimID)
	}
	if err != nil {
		return DraftRow{}, fmt.Errorf("reading claim %s's draft: %w", claimID, err)
	}
	copy(d.LinesSHA256[:], sum)
	rows, err := s.db.Query(ctx, `
		SELECT label, document_id, page_number, bill_type, service_date, description, quantity, unit_price_paise,
		       amount_paise, candidates, flags
		FROM line_items WHERE claim_id = $1`, claimID)
	if err != nil {
		return DraftRow{}, fmt.Errorf("reading claim %s's lines: %w", claimID, err)
	}
	d.Lines, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (LineItemRow, error) {
		var l LineItemRow
		err := row.Scan(&l.Label, &l.DocumentID, &l.Page, &l.BillType, &l.ServiceDate, &l.Description, &l.Quantity,
			&l.UnitPricePaise, &l.AmountPaise, &l.Candidates, &l.Flags)
		return l, err
	})
	if err != nil {
		return DraftRow{}, fmt.Errorf("reading claim %s's lines: %w", claimID, err)
	}
	return d, nil
}

func lineIDs(ctx context.Context, tx pgx.Tx, claimID uuid.UUID) (map[string]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT label, id FROM line_items WHERE claim_id = $1`, claimID)
	if err != nil {
		return nil, fmt.Errorf("reading claim %s's lines: %w", claimID, err)
	}
	defer rows.Close()
	ids := map[string]uuid.UUID{}
	for rows.Next() {
		var label string
		var id uuid.UUID
		if err := rows.Scan(&label, &id); err != nil {
			return nil, err
		}
		ids[label] = id
	}
	return ids, rows.Err()
}

// ClassificationRow is one line classifier answer to store.
type ClassificationRow struct {
	Source        string
	SchemaVersion string
	RequestHash   [32]byte
	ModelCallID   uuid.UUID
	Output        json.RawMessage
	Checks        json.RawMessage
	Valid         bool
	// AgentRunID names the loop's run on a row whose source is loop, and is nil otherwise.
	AgentRunID *uuid.UUID
}

// SaveClassification stores one classifier answer, once per (claim, source,
// request hash), and returns its ID and whether it wrote.
func (s *Store) SaveClassification(ctx context.Context, claimID uuid.UUID, c ClassificationRow) (uuid.UUID, bool, error) {
	ids, wrote, err := s.SaveClassifications(ctx, claimID, []ClassificationRow{c})
	if err != nil {
		return uuid.Nil, false, err
	}
	return ids[0], wrote, nil
}

// SaveClassifications stores a classification's rows, one per request it
// made, in one transaction under the claim's lock, so a reader sees all of
// them or none. A row already stored is kept. It returns each row's ID, in
// order, and whether it wrote any.
func (s *Store) SaveClassifications(ctx context.Context, claimID uuid.UUID, cs []ClassificationRow) ([]uuid.UUID, bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("beginning the save of claim %s's classification: %w", claimID, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := lock(ctx, tx, claimID); err != nil {
		return nil, false, err
	}
	ids := make([]uuid.UUID, len(cs))
	wroteAny := false
	for i, c := range cs {
		id, wrote, err := insertClassification(ctx, tx, claimID, c)
		if err != nil {
			return nil, false, err
		}
		ids[i], wroteAny = id, wroteAny || wrote
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, false, fmt.Errorf("committing claim %s's classification: %w", claimID, err)
	}
	return ids, wroteAny, nil
}

func insertClassification(ctx context.Context, tx pgx.Tx, claimID uuid.UUID, c ClassificationRow) (uuid.UUID, bool, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("making a classification ID: %w", err)
	}
	validity := "invalid"
	if c.Valid {
		validity = "valid"
	}
	var got uuid.UUID
	err = tx.QueryRow(ctx, `
		INSERT INTO line_classifications (id, claim_id, source, schema_version, request_hash, model_call_id,
		                                  output, checks, validity, agent_run_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (claim_id, source, request_hash) DO NOTHING
		RETURNING id`,
		id, claimID, c.Source, c.SchemaVersion, c.RequestHash[:], c.ModelCallID, c.Output, c.Checks, validity, c.AgentRunID).Scan(&got)
	wrote := true
	if errors.Is(err, pgx.ErrNoRows) {
		wrote = false
		err = tx.QueryRow(ctx, `SELECT id FROM line_classifications WHERE claim_id = $1 AND source = $2 AND request_hash = $3`,
			claimID, c.Source, c.RequestHash[:]).Scan(&got)
	}
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("saving claim %s's classification: %w", claimID, err)
	}
	return got, wrote, nil
}

// ErrNoClassification: the claim has no deciding classification row for the
// source.
var ErrNoClassification = errors.New("the claim has no classification")

// StoredClassification is a claim's deciding classifier row: its ID, the
// classification it holds and whether it is valid.
type StoredClassification struct {
	ID     uuid.UUID
	Output json.RawMessage
	Valid  bool
	// Checks are what the row records about its request: for the loop, how the run ended.
	Checks json.RawMessage
}

// Classification reads the claim's deciding classification for a source: the
// row whose checks mark it deciding (checks.decisive), the last request of the
// classification. A claim with none is ErrNoClassification.
func (s *Store) Classification(ctx context.Context, claimID uuid.UUID, source string) (StoredClassification, error) {
	var c StoredClassification
	var validity string
	err := s.db.QueryRow(ctx, `
		SELECT id, output, validity, checks FROM line_classifications
		WHERE claim_id = $1 AND source = $2 AND checks->>'decisive' = 'true'
		ORDER BY created_at DESC, id DESC LIMIT 1`, claimID, source).Scan(&c.ID, &c.Output, &validity, &c.Checks)
	if errors.Is(err, pgx.ErrNoRows) {
		return StoredClassification{}, fmt.Errorf("%w: claim %s, source %s", ErrNoClassification, claimID, source)
	}
	if err != nil {
		return StoredClassification{}, fmt.Errorf("reading claim %s's classification: %w", claimID, err)
	}
	c.Valid = validity == "valid"
	return c, nil
}

// AdjudicationRow is the engine's result on the stored draft, to store.
type AdjudicationRow struct {
	ClassificationID uuid.UUID
	RulePack         string
	EngineVersion    string
	ClaimedPaise     int64
	BilledPaise      int64
	PayablePaise     int64
	// Flags are the engine's flags as rules.Flag encodes them.
	Flags       json.RawMessage
	Lines       []AdjudicationLineRow
	Adjustments []AdjustmentRow
}

// AdjudicationLineRow is one line of the result, by its draft label.
type AdjudicationLineRow struct {
	Label        string
	Category     string
	ItemList     string
	Treatment    string
	Eye          string
	Confidence   int32
	ClauseIDs    []string
	BilledPaise  int64
	PayablePaise int64
}

// AdjustmentRow is one rule's reduction, in the engine's order. Label is the
// line's, or empty for the whole claim.
type AdjustmentRow struct {
	Label         string
	RuleID        string
	ClauseID      string
	DeductedPaise int64
	Inputs        json.RawMessage
	Explanation   string
}

// Routed is a claim's adjudication, or none when the engine couldn't run, and
// the reasons it is routed with (ADR 0022). AwaitsDecision says whether the
// claim's workflow waits for a decision on the task it opens (ADR 0024); it is
// written once, with the task.
type Routed struct {
	Adjudication   *AdjudicationRow
	Reasons        []string
	AwaitsDecision bool
}

// ReviewTask is a stored review task. Status is as stored: a leased task whose
// lease has run out is still leased here, and TaskView shows it as open.
type ReviewTask struct {
	ID             uuid.UUID
	ClaimID        uuid.UUID
	AdjudicationID *uuid.UUID
	// AdjudicationVersion is the version AdjudicationID names.
	AdjudicationVersion *int32
	Reasons             []string
	Status              string
	Assignee            *string
	LeaseExpiresAt      *time.Time
	Outcome             *string
	DecidedAt           *time.Time
	AwaitsDecision      bool
	// DecisionID is the decision whose recompute or finalize opened the task;
	// nil for a claim's first task.
	DecisionID *uuid.UUID
	CreatedAt  time.Time
	// ClaimedPaise is the claim's claimed amount, which the queue shows.
	ClaimedPaise int64
}

// SaveAdjudication writes the claim's adjudication (version 1, when the engine
// ran) with its lines and adjustments, opens its review task with the reasons,
// moves the claim from adjudicating to in_review, and appends
// adjudication.created, review_task.opened and claim.status_changed, all in one
// transaction under the claim's lock: a claim is never in_review without its
// task, and never has a task without its adjudication. A claim that already has
// its task is returned as it is. It reports whether it wrote.
func (s *Store) SaveAdjudication(ctx context.Context, claimID uuid.UUID, r Routed) (ReviewTask, bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return ReviewTask{}, false, fmt.Errorf("beginning claim %s's adjudication: %w", claimID, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	c, err := lock(ctx, tx, claimID)
	if err != nil {
		return ReviewTask{}, false, err
	}
	existing, err := scanTask(tx.QueryRow(ctx, taskSelect+` WHERE t.claim_id = $1 ORDER BY t.created_at DESC, t.id DESC LIMIT 1`, claimID))
	switch {
	case err == nil:
		return existing, false, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return ReviewTask{}, false, fmt.Errorf("reading claim %s's review task: %w", claimID, err)
	}
	if c.Status != StatusAdjudicating {
		return ReviewTask{}, false, fmt.Errorf("%w: from %s to %s", ErrBadTransition, c.Status, StatusInReview)
	}
	reasons := slices.Clone(r.Reasons)
	if reasons == nil {
		reasons = []string{}
	}
	at := s.now().UTC().Truncate(time.Microsecond)

	var adjID *uuid.UUID
	if a := r.Adjudication; a != nil {
		id, err := insertAdjudication(ctx, tx, claimID, 1, *a, reasons)
		if err != nil {
			return ReviewTask{}, false, err
		}
		adjID = &id
		if _, err := audit.Append(ctx, tx, audit.Entry{ClaimID: claimID, At: at, Actor: WorkflowActor, Action: audit.ActionAdjudicationCreated,
			Details: audit.Details{"adjudication_id": id.String(), "version": 1, "billed_paise": a.BilledPaise, "payable_paise": a.PayablePaise}}); err != nil {
			return ReviewTask{}, false, err
		}
	}
	task, err := openTask(ctx, tx, claimID, adjID, reasons, r.AwaitsDecision, nil, at)
	if err != nil {
		return ReviewTask{}, false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE claims SET status = $2 WHERE id = $1 AND version = $3`, claimID, string(StatusInReview), c.Version); err != nil {
		return ReviewTask{}, false, fmt.Errorf("moving claim %s to in_review: %w", claimID, err)
	}
	if _, err := audit.Append(ctx, tx, audit.Entry{ClaimID: claimID, At: at, Actor: WorkflowActor, Action: audit.ActionClaimStatusChanged,
		Details: audit.Details{"from": string(c.Status), "to": string(StatusInReview)}}); err != nil {
		return ReviewTask{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ReviewTask{}, false, fmt.Errorf("committing claim %s's adjudication: %w", claimID, err)
	}
	return task, true, nil
}

// openTask inserts the claim's next review task, with review_task.opened, and returns it.
// decisionID is the decision whose recompute or finalize opened it, or nil.
func openTask(ctx context.Context, tx pgx.Tx, claimID uuid.UUID, adjID *uuid.UUID, reasons []string, awaits bool,
	decisionID *uuid.UUID, at time.Time) (ReviewTask, error) {
	taskID, err := uuid.NewV7()
	if err != nil {
		return ReviewTask{}, fmt.Errorf("making a task ID: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO review_tasks (id, claim_id, adjudication_id, reason_codes, awaits_decision, decision_id)
		VALUES ($1, $2, $3, $4, $5, $6)`, taskID, claimID, adjID, reasons, awaits, decisionID); err != nil {
		return ReviewTask{}, fmt.Errorf("opening claim %s's review task: %w", claimID, err)
	}
	task, err := scanTask(tx.QueryRow(ctx, taskSelect+` WHERE t.id = $1`, taskID))
	if err != nil {
		return ReviewTask{}, fmt.Errorf("reading claim %s's new review task: %w", claimID, err)
	}
	details := audit.Details{"task_id": taskID.String(), "reason_codes": strings.Join(reasons, ","), "reason_count": len(reasons)}
	if adjID != nil {
		details["adjudication_id"] = adjID.String()
	}
	if decisionID != nil {
		details["decision_id"] = decisionID.String()
	}
	if _, err := audit.Append(ctx, tx, audit.Entry{ClaimID: claimID, At: at, Actor: WorkflowActor, Action: audit.ActionReviewTaskOpened, Details: details}); err != nil {
		return ReviewTask{}, err
	}
	return task, nil
}

func insertAdjudication(ctx context.Context, tx pgx.Tx, claimID uuid.UUID, version int32, a AdjudicationRow, reasons []string) (uuid.UUID, error) {
	ids, err := lineIDs(ctx, tx, claimID)
	if err != nil {
		return uuid.Nil, err
	}
	if len(ids) == 0 && len(a.Lines) > 0 {
		return uuid.Nil, fmt.Errorf("%w: claim %s", ErrNoDraft, claimID)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, fmt.Errorf("making an adjudication ID: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO adjudications (id, claim_id, version, rule_pack, engine_version, line_classification_id,
		                           claimed_paise, billed_paise, payable_paise, flags, reason_codes)
		VALUES ($1, $2, $11, $3, $4, $5, $6, $7, $8, $9, $10)`,
		id, claimID, a.RulePack, a.EngineVersion, a.ClassificationID, a.ClaimedPaise, a.BilledPaise, a.PayablePaise,
		a.Flags, reasons, version); err != nil {
		return uuid.Nil, fmt.Errorf("saving claim %s's adjudication: %w", claimID, err)
	}
	for _, l := range a.Lines {
		lineID, ok := ids[l.Label]
		if !ok {
			return uuid.Nil, fmt.Errorf("claim %s: the result has line %s, which the stored draft doesn't", claimID, l.Label)
		}
		clauses := l.ClauseIDs
		if clauses == nil {
			clauses = []string{}
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO adjudication_lines (adjudication_id, claim_id, line_item_id, category, item_list, treatment, eye,
			                                confidence, clause_ids, billed_paise, payable_paise)
			VALUES ($1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''), NULLIF($7, ''), $8, $9, $10, $11)`,
			id, claimID, lineID, l.Category, l.ItemList, l.Treatment, l.Eye, l.Confidence, clauses,
			l.BilledPaise, l.PayablePaise); err != nil {
			return uuid.Nil, fmt.Errorf("saving line %s of claim %s's adjudication: %w", l.Label, claimID, err)
		}
	}
	for i, adj := range a.Adjustments {
		adjID, err := uuid.NewV7()
		if err != nil {
			return uuid.Nil, fmt.Errorf("making an adjustment ID: %w", err)
		}
		var lineID *uuid.UUID
		if adj.Label != "" {
			l, ok := ids[adj.Label]
			if !ok {
				return uuid.Nil, fmt.Errorf("claim %s: an adjustment names line %s, which the stored draft doesn't", claimID, adj.Label)
			}
			lineID = &l
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO adjustments (id, adjudication_id, claim_id, seq, line_item_id, rule_id, clause_id,
			                         deducted_paise, inputs, explanation)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
			adjID, id, claimID, i+1, lineID, adj.RuleID, adj.ClauseID, adj.DeductedPaise, adj.Inputs, adj.Explanation); err != nil {
			return uuid.Nil, fmt.Errorf("saving adjustment %d of claim %s: %w", i+1, claimID, err)
		}
	}
	return id, nil
}

// taskSelect reads tasks as t, with their adjudication's version and their claim's claimed
// amount; a caller adds the WHERE.
const taskSelect = `SELECT t.id, t.claim_id, t.adjudication_id, a.version, t.reason_codes, t.status, t.assignee,
	t.lease_expires_at, t.outcome, t.decided_at, t.awaits_decision, t.decision_id, t.created_at, tc.claimed_amount_paise
	FROM review_tasks t LEFT JOIN adjudications a ON a.id = t.adjudication_id JOIN claims tc ON tc.id = t.claim_id`

// taskFields are where a taskSelect row scans to, in its order.
func (t *ReviewTask) taskFields() []any {
	return []any{&t.ID, &t.ClaimID, &t.AdjudicationID, &t.AdjudicationVersion, &t.Reasons, &t.Status, &t.Assignee,
		&t.LeaseExpiresAt, &t.Outcome, &t.DecidedAt, &t.AwaitsDecision, &t.DecisionID, &t.CreatedAt, &t.ClaimedPaise}
}

func scanTask(row pgx.Row) (ReviewTask, error) {
	var t ReviewTask
	err := row.Scan(t.taskFields()...)
	return t, err
}

// Adjudication is an adjudication as stored, with its lines and adjustments.
type Adjudication struct {
	ID           uuid.UUID
	ClaimID      uuid.UUID
	Version      int32
	RulePack     string
	ClaimedPaise int64
	BilledPaise  int64
	PayablePaise int64
	Flags        json.RawMessage
	Reasons      []string
	CreatedAt    time.Time
	Lines        []AdjudicationLine
	Adjustments  []Adjustment
	// Excluded are the draft's lines the engine didn't see as repeats of an earlier bill's
	// (ADR 0022). They belong to the claim's draft, so every version lists the same.
	Excluded []ExcludedLine
}

// ExcludedLine is a draft line left out as a duplicate. It has no category or payable.
type ExcludedLine struct {
	LineItemID  uuid.UUID
	Label       string
	DocumentID  uuid.UUID
	Page        int32
	Description string
	ServiceDate *time.Time
	AmountPaise int64
	DuplicateOf string
}

// AdjudicationLine is one line of an adjudication, with its draft line.
type AdjudicationLine struct {
	LineItemID   uuid.UUID
	Label        string
	DocumentID   uuid.UUID
	Page         int32
	Description  string
	ServiceDate  *time.Time
	Category     string
	Confidence   int32
	ClauseIDs    []string
	Flags        []string
	BilledPaise  int64
	PayablePaise int64
}

// Adjustment is one stored adjustment.
type Adjustment struct {
	ID            uuid.UUID
	LineItemID    *uuid.UUID
	RuleID        string
	ClauseID      string
	DeductedPaise int64
	Explanation   string
}

// LatestAdjudication reads the claim's latest adjudication version, or
// ErrNoAdjudication.
func (s *Store) LatestAdjudication(ctx context.Context, claimID uuid.UUID) (Adjudication, error) {
	var a Adjudication
	err := s.db.QueryRow(ctx, `
		SELECT id, claim_id, version, rule_pack, claimed_paise, billed_paise, payable_paise, flags, reason_codes, created_at
		FROM adjudications WHERE claim_id = $1 ORDER BY version DESC LIMIT 1`, claimID).Scan(
		&a.ID, &a.ClaimID, &a.Version, &a.RulePack, &a.ClaimedPaise, &a.BilledPaise, &a.PayablePaise, &a.Flags, &a.Reasons, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Adjudication{}, ErrNoAdjudication
	}
	if err != nil {
		return Adjudication{}, fmt.Errorf("reading claim %s's adjudication: %w", claimID, err)
	}
	rows, err := s.db.Query(ctx, `
		SELECT l.id, l.label, l.document_id, l.page_number, l.description, l.service_date, al.category, al.confidence,
		       al.clause_ids, l.flags, al.billed_paise, al.payable_paise
		FROM adjudication_lines al JOIN line_items l ON l.id = al.line_item_id
		WHERE al.adjudication_id = $1 ORDER BY l.label`, a.ID)
	if err != nil {
		return Adjudication{}, fmt.Errorf("reading claim %s's adjudication lines: %w", claimID, err)
	}
	for rows.Next() {
		var l AdjudicationLine
		if err := rows.Scan(&l.LineItemID, &l.Label, &l.DocumentID, &l.Page, &l.Description, &l.ServiceDate, &l.Category,
			&l.Confidence, &l.ClauseIDs, &l.Flags, &l.BilledPaise, &l.PayablePaise); err != nil {
			rows.Close()
			return Adjudication{}, err
		}
		a.Lines = append(a.Lines, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Adjudication{}, err
	}
	// An exact repeat's amount was read, or it wouldn't have matched, so amount_paise is never
	// null here.
	rows, err = s.db.Query(ctx, `
		SELECT id, label, document_id, page_number, description, service_date, amount_paise, candidates->>'duplicate_of'
		FROM line_items WHERE claim_id = $1 AND candidates ? 'duplicate_of' ORDER BY label`, claimID)
	if err != nil {
		return Adjudication{}, fmt.Errorf("reading claim %s's excluded lines: %w", claimID, err)
	}
	if a.Excluded, err = pgx.CollectRows(rows, pgx.RowToStructByPos[ExcludedLine]); err != nil {
		return Adjudication{}, fmt.Errorf("reading claim %s's excluded lines: %w", claimID, err)
	}
	rows, err = s.db.Query(ctx, `
		SELECT id, line_item_id, rule_id, clause_id, deducted_paise, explanation
		FROM adjustments WHERE adjudication_id = $1 ORDER BY seq`, a.ID)
	if err != nil {
		return Adjudication{}, fmt.Errorf("reading claim %s's adjustments: %w", claimID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var adj Adjustment
		if err := rows.Scan(&adj.ID, &adj.LineItemID, &adj.RuleID, &adj.ClauseID, &adj.DeductedPaise, &adj.Explanation); err != nil {
			return Adjudication{}, err
		}
		a.Adjustments = append(a.Adjustments, adj)
	}
	return a, rows.Err()
}

// Review is what a claim's view shows of its review: the reasons on its
// latest task and the latest adjudication's totals, each only when there is one.
type Review struct {
	HasTask bool
	Reasons []string
	// HasTotals is set once there is an adjudication.
	HasTotals                                 bool
	ClaimedPaise, PayablePaise, DeductedPaise int64
}

// ReviewOf reads the claim's latest review task and adjudication totals.
func (s *Store) ReviewOf(ctx context.Context, claimID uuid.UUID) (Review, error) {
	var r Review
	task, err := scanTask(s.db.QueryRow(ctx, taskSelect+` WHERE t.claim_id = $1 ORDER BY t.created_at DESC, t.id DESC LIMIT 1`, claimID))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return Review{}, fmt.Errorf("reading claim %s's review task: %w", claimID, err)
	default:
		r.HasTask, r.Reasons = true, task.Reasons
	}
	var billed int64
	err = s.db.QueryRow(ctx, `
		SELECT claimed_paise, billed_paise, payable_paise FROM adjudications WHERE claim_id = $1
		ORDER BY version DESC LIMIT 1`, claimID).Scan(&r.ClaimedPaise, &billed, &r.PayablePaise)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return Review{}, fmt.Errorf("reading claim %s's totals: %w", claimID, err)
	default:
		// Deducted is what the bills asked for less what is payable; the
		// engine guarantees it is at least zero.
		r.HasTotals, r.DeductedPaise = true, billed-r.PayablePaise
	}
	return r, nil
}

// Cover reads the claim's policy period and the member's cover from the policy
// tables and the ledger (ADR 0024): the year that contains the admission, one
// tranche of its sum insured continuous since the member's covered_since, its
// cumulative bonus, and the year's earlier use as the sum of its ledger entries.
// The period names the wording, through which the rule pack is chosen.
func (s *Store) Cover(ctx context.Context, claimID uuid.UUID) (rules.PolicyPeriod, rules.Cover, error) {
	y, err := readYear(ctx, s.db, claimID)
	if err != nil {
		return rules.PolicyPeriod{}, rules.Cover{}, err
	}
	return y.period, y.cover, nil
}

// year is a claim's policy year, its keys and its cover with the ledger summed.
type year struct {
	policyID, periodID, memberID uuid.UUID
	period                       rules.PolicyPeriod
	cover                        rules.Cover
}

// querier is what readYear needs: a pool or a transaction.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// readYear reads the claim's policy year and sums its ledger entries: every paid entry of
// the year, and the member's sub-limit entries in it. Finalize calls it in its own
// transaction after the year's lock, so it sees every entry committed before it.
func readYear(ctx context.Context, q querier, claimID uuid.UUID) (year, error) {
	var y year
	var uin string
	var start, end, since time.Time
	var sumInsured, bonus, paid, left, right, modern int64
	err := q.QueryRow(ctx, `
		SELECT p.id, pp.id, m.id, p.wording_uin, pp.starts_on, pp.ends_on, pp.sum_insured_paise,
		       pp.cumulative_bonus_paise, m.covered_since,
		       coalesce((SELECT sum(amount_paise) FROM ledger_entries l
		                 WHERE l.policy_period_id = pp.id AND l.kind = 'paid'), 0),
		       coalesce((SELECT sum(amount_paise) FROM ledger_entries l
		                 WHERE l.policy_period_id = pp.id AND l.member_id = m.id AND l.kind = 'cataract_left'), 0),
		       coalesce((SELECT sum(amount_paise) FROM ledger_entries l
		                 WHERE l.policy_period_id = pp.id AND l.member_id = m.id AND l.kind = 'cataract_right'), 0),
		       coalesce((SELECT sum(amount_paise) FROM ledger_entries l
		                 WHERE l.policy_period_id = pp.id AND l.member_id = m.id AND l.kind = 'modern_treatment'), 0)
		FROM claims c
		JOIN members m ON m.id = c.member_id
		JOIN policies p ON p.id = m.policy_id
		JOIN policy_periods pp ON pp.policy_id = p.id AND c.admitted_on BETWEEN pp.starts_on AND pp.ends_on
		WHERE c.id = $1`, claimID).Scan(&y.policyID, &y.periodID, &y.memberID, &uin, &start, &end, &sumInsured, &bonus,
		&since, &paid, &left, &right, &modern)
	if errors.Is(err, pgx.ErrNoRows) {
		return year{}, fmt.Errorf("%w: claim %s", ErrNoCover, claimID)
	}
	if err != nil {
		return year{}, fmt.Errorf("reading claim %s's cover: %w", claimID, err)
	}
	y.period, y.cover, err = CoverOf(uin, start, end, sumInsured, bonus, since)
	if err != nil {
		return year{}, err
	}
	y.cover.PaidThisYear = money.Paise(paid)
	y.cover.CataractUsed = rules.EyeAmounts{Left: money.Paise(left), Right: money.Paise(right)}
	y.cover.ModernTreatmentUsed = money.Paise(modern)
	return y, nil
}

// CoverOf makes the period and the cover from the policy tables' values.
func CoverOf(uin string, start, end time.Time, sumInsuredPaise, bonusPaise int64, coveredSince time.Time) (rules.PolicyPeriod, rules.Cover, error) {
	date := func(t time.Time) (rules.Date, error) { return rules.NewDate(t.Year(), t.Month(), t.Day()) }
	s, err := date(start)
	if err != nil {
		return rules.PolicyPeriod{}, rules.Cover{}, err
	}
	e, err := date(end)
	if err != nil {
		return rules.PolicyPeriod{}, rules.Cover{}, err
	}
	since, err := date(coveredSince)
	if err != nil {
		return rules.PolicyPeriod{}, rules.Cover{}, err
	}
	return rules.PolicyPeriod{WordingUIN: uin, Start: s, End: e},
		rules.Cover{
			Tranches:        []rules.Tranche{{SumInsured: money.Paise(sumInsuredPaise), ContinuousSince: since}},
			CumulativeBonus: money.Paise(bonusPaise),
		}, nil
}
