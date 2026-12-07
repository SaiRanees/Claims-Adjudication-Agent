package claims

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/audit"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// The review decision and the ledger (ADR 0024; migrations 000006 and 000007). A reviewer
// leases a task, decides it with changes to inputs, and the workflow recomputes a new version
// or finalizes the approved one against the ledger. Every write is under the claim's lock, and
// finalize also under its policy year's advisory lock.

const (
	// LeaseDuration is how long a reviewer holds a task (ADR 0024).
	LeaseDuration = 30 * time.Minute
	// SignalReviewDecided is the signal a decision sends the claim's workflow. Its payload is
	// the decision's ID only.
	SignalReviewDecided = "reviewDecided"
	// ledgerLockClass namespaces the policy year's advisory lock, beside idempotencyLockClass.
	ledgerLockClass int32 = 0x1d3f
)

// The strings the store needs from internal/review, which it can't import (review imports
// extraction, which imports this package through documents). The migrations' CHECKs list
// the same values, and a test in internal/pipeline holds them to review's.
const (
	OutcomeApprove       = "approve"
	ReasonBalanceChanged = "balance_changed"
)

// The task statuses, as stored and as the contract shows them.
const (
	TaskOpen    = "open"
	TaskLeased  = "leased"
	TaskDecided = "decided"
)

// Errors the review handlers turn into problems.
var (
	// ErrTaskNotFound: no task has the ID.
	ErrTaskNotFound = errors.New("no such review task")
	// ErrOwnClaim: the reviewer created the claim.
	ErrOwnClaim = errors.New("nobody reviews a claim they created")
	// ErrTaskLeased: another reviewer holds an unexpired lease, or, for a decision, the
	// caller holds none.
	ErrTaskLeased = errors.New("the task is leased to someone else, or not to the caller")
	// ErrTaskDecided: the task has its decision.
	ErrTaskDecided = errors.New("the task is decided")
	// ErrStaleVersion: the claim moved since the version the reviewer saw.
	ErrStaleVersion = errors.New("the claim has moved since that version")
	// ErrNothingToApprove: the task has no adjudication to approve.
	ErrNothingToApprove = errors.New("the task has no adjudication to approve")
	// ErrNoWaitingWorkflow: the task's workflow doesn't wait for a decision.
	ErrNoWaitingWorkflow = errors.New("no workflow waits for a decision on the task")
	// ErrBadCursor: the cursor isn't one ListReviewTasks wrote.
	ErrBadCursor = errors.New("the cursor isn't valid")
	// ErrNotApproved: finalize was asked for a decision that isn't an approval.
	ErrNotApproved = errors.New("the decision isn't an approval")
)

// LineError is a change naming a line the claim's draft doesn't have, or one it leaves out of
// the engine's facts as a repeat of another (ADR 0022). Change is its index.
type LineError struct{ Change int }

func (e *LineError) Error() string {
	return fmt.Sprintf("change %d names a line the claim doesn't have", e.Change)
}

// Shown is the task as a reviewer sees it at now: a leased task whose lease has run out is
// open again, with no assignee.
func (t ReviewTask) Shown(now time.Time) ReviewTask {
	if t.Status == TaskLeased && t.LeaseExpiresAt != nil && !t.LeaseExpiresAt.After(now) {
		t.Status, t.Assignee, t.LeaseExpiresAt = TaskOpen, nil, nil
	}
	return t
}

// TaskFilter selects tasks for the queue. Status is empty for every undecided task; Reason
// keeps tasks routed with it; ClaimID, when not nil, keeps one claim's tasks; After is the
// previous page's cursor. HideTestClaims leaves out the tasks of claims created by a test
// principal, unless ClaimID asks for one (ADR 0026).
type TaskFilter struct {
	Status         string
	Reason         string
	ClaimID        *uuid.UUID
	After          string
	Limit          int
	HideTestClaims bool
}

// taskCursor is where a page of the queue ends, in its order.
type taskCursor struct {
	SubmittedAt time.Time `json:"s"`
	CreatedAt   time.Time `json:"c"`
	ID          uuid.UUID `json:"i"`
}

// ListReviewTasks reads one page of the queue (ADR 0024): by the claim's submission, which
// starts its settlement deadline, then by the task's age. It returns the next page's cursor,
// or "" after the last page. A leased task whose lease has run out counts, and shows, as open.
func (s *Store) ListReviewTasks(ctx context.Context, f TaskFilter) ([]ReviewTask, string, error) {
	if f.Limit < 1 || f.Limit > 100 {
		return nil, "", fmt.Errorf("claims: a page of %d tasks", f.Limit)
	}
	now := s.now().UTC()
	after := taskCursor{}
	hasAfter := f.After != ""
	if hasAfter {
		raw, err := base64.RawURLEncoding.DecodeString(f.After)
		if err != nil || json.Unmarshal(raw, &after) != nil || after.ID == uuid.Nil {
			return nil, "", ErrBadCursor
		}
	}
	var status string
	switch f.Status {
	case "":
		status = `t.status <> 'decided'`
	case TaskOpen:
		status = `(t.status = 'open' OR (t.status = 'leased' AND t.lease_expires_at <= p.now))`
	case TaskLeased:
		status = `(t.status = 'leased' AND t.lease_expires_at > p.now)`
	case TaskDecided:
		status = `t.status = 'decided'`
	default:
		return nil, "", fmt.Errorf("claims: %q is not a task status", f.Status)
	}
	rows, err := s.db.Query(ctx, `
		WITH p AS (SELECT $1::timestamptz AS now)
		SELECT c.submitted_at, `+strings.TrimPrefix(taskSelect, "SELECT ")+`
		JOIN claims c ON c.id = t.claim_id
		CROSS JOIN p
		WHERE `+status+`
		  AND ($2 = '' OR $2 = ANY (t.reason_codes))
		  AND (NOT $3 OR (c.submitted_at, t.created_at, t.id) > ($4, $5, $6))
		  AND ($8::uuid IS NULL OR t.claim_id = $8)
		  AND (NOT $9 OR $8::uuid IS NOT NULL OR NOT starts_with(c.created_by, $10))
		ORDER BY c.submitted_at, t.created_at, t.id
		LIMIT $7`, now, f.Reason, hasAfter, after.SubmittedAt, after.CreatedAt, after.ID, f.Limit+1, f.ClaimID,
		f.HideTestClaims, platform.TestPrincipalPrefix)
	if err != nil {
		return nil, "", fmt.Errorf("listing review tasks: %w", err)
	}
	defer rows.Close()
	var tasks []ReviewTask
	var submitted []time.Time
	for rows.Next() {
		var t ReviewTask
		var at time.Time
		if err := rows.Scan(append([]any{&at}, t.taskFields()...)...); err != nil {
			return nil, "", fmt.Errorf("reading a review task: %w", err)
		}
		tasks = append(tasks, t.Shown(now))
		submitted = append(submitted, at)
	}
	if err := rows.Err(); err != nil {
		return nil, "", fmt.Errorf("listing review tasks: %w", err)
	}
	if len(tasks) <= f.Limit {
		return tasks, "", nil
	}
	last := f.Limit - 1
	raw, err := json.Marshal(taskCursor{SubmittedAt: submitted[last], CreatedAt: tasks[last].CreatedAt, ID: tasks[last].ID})
	if err != nil {
		return nil, "", err
	}
	return tasks[:f.Limit], base64.RawURLEncoding.EncodeToString(raw), nil
}

// lockTask locks the task's claim, then reads the task. A task's claim never changes, so
// reading it before the lock is safe; every write to a task holds its claim's lock.
func lockTask(ctx context.Context, tx pgx.Tx, taskID uuid.UUID) (Claim, ReviewTask, error) {
	var claimID uuid.UUID
	err := tx.QueryRow(ctx, `SELECT claim_id FROM review_tasks WHERE id = $1`, taskID).Scan(&claimID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Claim{}, ReviewTask{}, ErrTaskNotFound
	}
	if err != nil {
		return Claim{}, ReviewTask{}, fmt.Errorf("reading task %s: %w", taskID, err)
	}
	c, err := lock(ctx, tx, claimID)
	if err != nil {
		return Claim{}, ReviewTask{}, err
	}
	t, err := scanTask(tx.QueryRow(ctx, taskSelect+` WHERE t.id = $1`, taskID))
	if err != nil {
		return Claim{}, ReviewTask{}, fmt.Errorf("reading task %s: %w", taskID, err)
	}
	return c, t, nil
}

// heldBy says whether reviewer holds an unexpired lease on the task at now.
func heldBy(t ReviewTask, reviewer string, now time.Time) bool {
	return t.Status == TaskLeased && t.Assignee != nil && *t.Assignee == reviewer &&
		t.LeaseExpiresAt != nil && t.LeaseExpiresAt.After(now)
}

// LeaseTask gives reviewer the task for LeaseDuration, or renews their lease, with
// review_task.leased, under the claim's lock. Another reviewer's unexpired lease is
// ErrTaskLeased, a decided task ErrTaskDecided, and the reviewer's own claim ErrOwnClaim.
func (s *Store) LeaseTask(ctx context.Context, taskID uuid.UUID, reviewer string) (ReviewTask, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return ReviewTask{}, fmt.Errorf("beginning the lease: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	c, t, err := lockTask(ctx, tx, taskID)
	if err != nil {
		return ReviewTask{}, err
	}
	now := s.now().UTC().Truncate(time.Microsecond)
	switch {
	case c.CreatedBy == reviewer:
		return ReviewTask{}, ErrOwnClaim
	case t.Status == TaskDecided:
		return ReviewTask{}, ErrTaskDecided
	case t.Shown(now).Status == TaskLeased && !heldBy(t, reviewer, now):
		return ReviewTask{}, ErrTaskLeased
	}
	expires := now.Add(LeaseDuration)
	if _, err := tx.Exec(ctx, `
		UPDATE review_tasks SET status = 'leased', assignee = $2, lease_expires_at = $3 WHERE id = $1`,
		taskID, reviewer, expires); err != nil {
		return ReviewTask{}, fmt.Errorf("leasing task %s: %w", taskID, err)
	}
	if _, err := audit.Append(ctx, tx, audit.Entry{ClaimID: c.ID, At: now, Actor: audit.Actor{Type: audit.ActorUser, ID: reviewer},
		Action: audit.ActionReviewTaskLeased, Details: audit.Details{"task_id": taskID.String()}}); err != nil {
		return ReviewTask{}, err
	}
	t, err = scanTask(tx.QueryRow(ctx, taskSelect+` WHERE t.id = $1`, taskID))
	if err != nil {
		return ReviewTask{}, fmt.Errorf("reading task %s: %w", taskID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return ReviewTask{}, fmt.Errorf("committing the lease on task %s: %w", taskID, err)
	}
	return t, nil
}

// ChangeInput is one change as the API takes it: a line by its ID, or none for the claim's
// condition.
type ChangeInput struct {
	LineItemID *uuid.UUID
	Field      string
	Value      string
}

// DecisionInput is a reviewer's decision, already checked against the closed lists
// (review.CheckDecision).
type DecisionInput struct {
	TaskID       uuid.UUID
	Reviewer     string
	Outcome      string
	Reasons      []string
	ClaimVersion int32
	Note         *string
	Changes      []ChangeInput
}

// Decide records a decision (ADR 0024). In one transaction under the claim's lock it checks
// the lease, the workflow, the claim's version and each change's line; writes the decision
// and its changes, each with the value the model or the extraction gave; moves the task to
// decided; appends review.decided; and queues the reviewDecided signal with the decision's
// ID. It returns the decided task.
func (s *Store) Decide(ctx context.Context, d DecisionInput) (ReviewTask, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return ReviewTask{}, fmt.Errorf("beginning the decision: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	c, t, err := lockTask(ctx, tx, d.TaskID)
	if err != nil {
		return ReviewTask{}, err
	}
	now := s.now().UTC().Truncate(time.Microsecond)
	switch {
	case c.CreatedBy == d.Reviewer:
		return ReviewTask{}, ErrOwnClaim
	case t.Status == TaskDecided:
		return ReviewTask{}, ErrTaskDecided
	case !heldBy(t, d.Reviewer, now):
		return ReviewTask{}, ErrTaskLeased
	case !t.AwaitsDecision:
		return ReviewTask{}, ErrNoWaitingWorkflow
	case c.Version != d.ClaimVersion:
		return ReviewTask{}, ErrStaleVersion
	case d.Outcome == OutcomeApprove && t.AdjudicationID == nil:
		return ReviewTask{}, ErrNothingToApprove
	}
	models := make([]*string, len(d.Changes))
	for i, ch := range d.Changes {
		if ch.LineItemID == nil {
			continue
		}
		v, found, err := modelValue(ctx, tx, c.ID, *ch.LineItemID, ch.Field)
		if err != nil {
			return ReviewTask{}, err
		}
		if !found {
			return ReviewTask{}, &LineError{Change: i}
		}
		models[i] = v
	}
	decisionID, err := uuid.NewV7()
	if err != nil {
		return ReviewTask{}, fmt.Errorf("making a decision ID: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO review_decisions (id, claim_id, task_id, adjudication_id, reviewer, outcome, reason_codes, note,
		                              claim_version, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		decisionID, c.ID, t.ID, t.AdjudicationID, d.Reviewer, d.Outcome, d.Reasons, d.Note, d.ClaimVersion, now); err != nil {
		return ReviewTask{}, fmt.Errorf("saving the decision on task %s: %w", t.ID, err)
	}
	for i, ch := range d.Changes {
		if _, err := tx.Exec(ctx, `
			INSERT INTO input_changes (decision_id, claim_id, seq, line_item_id, field, model_value, value)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			decisionID, c.ID, i+1, ch.LineItemID, ch.Field, models[i], ch.Value); err != nil {
			return ReviewTask{}, fmt.Errorf("saving change %d of the decision on task %s: %w", i+1, t.ID, err)
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE review_tasks SET status = 'decided', outcome = $2, decided_at = $3 WHERE id = $1`,
		t.ID, d.Outcome, now); err != nil {
		return ReviewTask{}, fmt.Errorf("deciding task %s: %w", t.ID, err)
	}
	details := audit.Details{"decision_id": decisionID.String(), "task_id": t.ID.String(), "outcome": d.Outcome,
		"reason_codes": strings.Join(d.Reasons, ","), "change_count": len(d.Changes)}
	if t.AdjudicationID != nil {
		details["adjudication_id"] = t.AdjudicationID.String()
	}
	if _, err := audit.Append(ctx, tx, audit.Entry{ClaimID: c.ID, At: now, Actor: audit.Actor{Type: audit.ActorUser, ID: d.Reviewer},
		Action: audit.ActionReviewDecided, Details: details}); err != nil {
		return ReviewTask{}, err
	}
	if err := queue(ctx, tx, c, "workflow_signal", SignalReviewDecided, struct {
		DecisionID uuid.UUID `json:"decisionId"`
	}{decisionID}); err != nil {
		return ReviewTask{}, err
	}
	t, err = scanTask(tx.QueryRow(ctx, taskSelect+` WHERE t.id = $1`, t.ID))
	if err != nil {
		return ReviewTask{}, fmt.Errorf("reading task %s: %w", d.TaskID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return ReviewTask{}, fmt.Errorf("committing the decision on task %s: %w", d.TaskID, err)
	}
	return t, nil
}

// modelValue reads what the pipeline gave the line's input before any person changed it, in
// the change's format: a misread value as the extraction read it, and a judgment as version
// 1's line recorded it (the classifier's answer with the code-side rules), or nil when there
// is none. found is false when the claim has no such line, and for a repeat of another line,
// which the engine doesn't run and so has no input to change.
func modelValue(ctx context.Context, tx pgx.Tx, claimID, lineID uuid.UUID, field string) (*string, bool, error) {
	var amount, quantity, unit, date, category, list, treatment, eye *string
	err := tx.QueryRow(ctx, `
		SELECT l.amount_paise::text, l.quantity::text, l.unit_price_paise::text, to_char(l.service_date, 'YYYY-MM-DD'),
		       al.category, coalesce(al.item_list, ''), coalesce(al.treatment, ''), coalesce(al.eye, '')
		FROM line_items l
		LEFT JOIN adjudications a ON a.claim_id = l.claim_id AND a.version = 1
		LEFT JOIN adjudication_lines al ON al.adjudication_id = a.id AND al.line_item_id = l.id
		WHERE l.id = $1 AND l.claim_id = $2 AND NOT l.candidates ? 'duplicate_of'`, lineID, claimID).Scan(&amount, &quantity, &unit, &date, &category, &list, &treatment, &eye)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("reading line %s of claim %s: %w", lineID, claimID, err)
	}
	judged := func(v *string) *string {
		if category == nil {
			return nil
		}
		return v
	}
	// The line fields of the contract's InputField (review.InputFields).
	switch field {
	case "amountPaise":
		return amount, true, nil
	case "quantity":
		return quantity, true, nil
	case "unitPricePaise":
		return unit, true, nil
	case "serviceDate":
		return date, true, nil
	case "category":
		return category, true, nil
	case "itemList":
		return judged(list), true, nil
	case "treatment":
		return judged(treatment), true, nil
	case "eye":
		return judged(eye), true, nil
	}
	return nil, true, nil
}

// Decision is a stored decision.
type Decision struct {
	ID             uuid.UUID
	ClaimID        uuid.UUID
	TaskID         uuid.UUID
	AdjudicationID *uuid.UUID
	Outcome        string
}

// DecisionOf reads a stored decision.
func (s *Store) DecisionOf(ctx context.Context, decisionID uuid.UUID) (Decision, error) {
	var d Decision
	err := s.db.QueryRow(ctx, `SELECT id, claim_id, task_id, adjudication_id, outcome FROM review_decisions WHERE id = $1`,
		decisionID).Scan(&d.ID, &d.ClaimID, &d.TaskID, &d.AdjudicationID, &d.Outcome)
	if err != nil {
		return Decision{}, fmt.Errorf("reading decision %s: %w", decisionID, err)
	}
	return d, nil
}

// StoredChange is a stored change, by its line's label (empty for the claim's condition),
// the shape of review.Change.
type StoredChange struct {
	Label, Field, Value string
}

// ChangesThrough reads every change of every decision on the claim up to and including
// decisionID, in the order they were decided, each with its line's label (ADR 0024: a later
// change to the same input wins).
func (s *Store) ChangesThrough(ctx context.Context, claimID, decisionID uuid.UUID) ([]StoredChange, error) {
	rows, err := s.db.Query(ctx, `
		WITH upto AS (SELECT created_at, id FROM review_decisions WHERE id = $2 AND claim_id = $1)
		SELECT coalesce(l.label, ''), ic.field, ic.value
		FROM input_changes ic
		JOIN review_decisions d ON d.id = ic.decision_id
		LEFT JOIN line_items l ON l.id = ic.line_item_id
		WHERE d.claim_id = $1 AND (d.created_at, d.id) <= (SELECT created_at, id FROM upto)
		ORDER BY d.created_at, d.id, ic.seq`, claimID, decisionID)
	if err != nil {
		return nil, fmt.Errorf("reading claim %s's changes: %w", claimID, err)
	}
	defer rows.Close()
	changes := []StoredChange{}
	for rows.Next() {
		var c StoredChange
		if err := rows.Scan(&c.Label, &c.Field, &c.Value); err != nil {
			return nil, err
		}
		changes = append(changes, c)
	}
	return changes, rows.Err()
}

// SaveVersion writes the adjudication a decision's recompute made as the claim's next
// version, with its task, under the claim's lock (ADR 0024). The claim stays in_review and its
// version moves, so a decision made on the old one is stale. A decision that already has its
// task returns that task: a retried recompute writes nothing twice.
func (s *Store) SaveVersion(ctx context.Context, claimID, decisionID uuid.UUID, r Routed) (ReviewTask, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return ReviewTask{}, fmt.Errorf("beginning claim %s's recompute: %w", claimID, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	c, err := lock(ctx, tx, claimID)
	if err != nil {
		return ReviewTask{}, err
	}
	t, found, err := taskOfDecision(ctx, tx, decisionID)
	if err != nil || found {
		return t, err
	}
	if c.Status != StatusInReview {
		return ReviewTask{}, fmt.Errorf("%w: claim %s is %s, not in_review", ErrBadTransition, claimID, c.Status)
	}
	t, err = s.openVersion(ctx, tx, c, decisionID, r)
	if err != nil {
		return ReviewTask{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ReviewTask{}, fmt.Errorf("committing claim %s's recompute: %w", claimID, err)
	}
	return t, nil
}

func taskOfDecision(ctx context.Context, tx pgx.Tx, decisionID uuid.UUID) (ReviewTask, bool, error) {
	t, err := scanTask(tx.QueryRow(ctx, taskSelect+` WHERE t.decision_id = $1`, decisionID))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ReviewTask{}, false, nil
	case err != nil:
		return ReviewTask{}, false, fmt.Errorf("reading decision %s's task: %w", decisionID, err)
	}
	return t, true, nil
}

// openVersion writes the next adjudication version (when the engine ran) and its task, which
// waits for a decision, and moves the claim's version. The caller holds the claim's lock.
func (s *Store) openVersion(ctx context.Context, tx pgx.Tx, c Claim, decisionID uuid.UUID, r Routed) (ReviewTask, error) {
	reasons := slices.Clone(r.Reasons)
	if reasons == nil {
		reasons = []string{}
	}
	at := s.now().UTC().Truncate(time.Microsecond)
	var adjID *uuid.UUID
	if a := r.Adjudication; a != nil {
		var version int32
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(version), 0) + 1 FROM adjudications WHERE claim_id = $1`,
			c.ID).Scan(&version); err != nil {
			return ReviewTask{}, fmt.Errorf("reading claim %s's next version: %w", c.ID, err)
		}
		id, err := insertAdjudication(ctx, tx, c.ID, version, *a, reasons)
		if err != nil {
			return ReviewTask{}, err
		}
		adjID = &id
		if _, err := audit.Append(ctx, tx, audit.Entry{ClaimID: c.ID, At: at, Actor: WorkflowActor, Action: audit.ActionAdjudicationCreated,
			Details: audit.Details{"adjudication_id": id.String(), "version": version, "billed_paise": a.BilledPaise,
				"payable_paise": a.PayablePaise, "decision_id": decisionID.String()}}); err != nil {
			return ReviewTask{}, err
		}
	}
	t, err := openTask(ctx, tx, c.ID, adjID, reasons, true, &decisionID, at)
	if err != nil {
		return ReviewTask{}, err
	}
	// The trigger moves the version on every UPDATE: a decision made on the version before
	// this one is now stale.
	if _, err := tx.Exec(ctx, `UPDATE claims SET status = status WHERE id = $1 AND version = $2`, c.ID, c.Version); err != nil {
		return ReviewTask{}, fmt.Errorf("moving claim %s's version: %w", c.ID, err)
	}
	return t, nil
}

// FinalizeRun reruns the engine on an approved version's inputs against a cover read inside
// finalize's transaction. It returns the routed result, with the reasons routing gives it,
// and the result's ledger effects.
type FinalizeRun func(period rules.PolicyPeriod, cover rules.Cover) (Routed, rules.Ledger, error)

// Finalized is what Finalize did: the claim decided, or a new version and task routed with
// balance_changed.
type Finalized struct {
	Decided bool
	Task    *ReviewTask
}

// Finalize finalizes an approval (ADR 0024). In one transaction it locks the claim, then its
// policy year (an advisory lock, so claims on one year finalize one after the other), reads
// the cover with every entry committed before it, and reruns the engine with run. When the
// payable, every line's payable and every adjustment equal the approved version's, the ledger
// effects are the same too: it writes them as entries, moves the claim to decided with
// decided_at, and appends ledger.written, claim.decided and claim.status_changed. Otherwise
// another claim spent the cover in between, and it writes the next version routed with
// balance_changed and a new task, so a different amount is never paid without a person. It is
// idempotent: a decided claim, or a decision that already has its task, returns as it is.
func (s *Store) Finalize(ctx context.Context, claimID, decisionID uuid.UUID, run FinalizeRun) (Finalized, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Finalized{}, fmt.Errorf("beginning claim %s's finalize: %w", claimID, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	c, err := lock(ctx, tx, claimID)
	if err != nil {
		return Finalized{}, err
	}
	if c.Status == StatusDecided {
		return Finalized{Decided: true}, nil
	}
	if t, found, err := taskOfDecision(ctx, tx, decisionID); err != nil || found {
		return Finalized{Task: &t}, err
	}
	if c.Status != StatusInReview {
		return Finalized{}, fmt.Errorf("%w: claim %s is %s, not in_review", ErrBadTransition, claimID, c.Status)
	}
	var outcome string
	var approvedID *uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT outcome, adjudication_id FROM review_decisions WHERE id = $1 AND claim_id = $2`,
		decisionID, claimID).Scan(&outcome, &approvedID); err != nil {
		return Finalized{}, fmt.Errorf("reading decision %s: %w", decisionID, err)
	}
	if outcome != OutcomeApprove || approvedID == nil {
		return Finalized{}, fmt.Errorf("%w: decision %s is %s", ErrNotApproved, decisionID, outcome)
	}
	approved, err := readResult(ctx, tx, *approvedID)
	if err != nil {
		return Finalized{}, err
	}

	// The year's lock, then the cover: every entry committed before the lock is in the sums.
	y, err := readYear(ctx, tx, claimID)
	if err != nil {
		return Finalized{}, err
	}
	class, object := yearLockKey(y.periodID)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, $2)`, class, object); err != nil {
		return Finalized{}, fmt.Errorf("locking claim %s's policy year: %w", claimID, err)
	}
	y, err = readYear(ctx, tx, claimID)
	if err != nil {
		return Finalized{}, err
	}
	r, ledger, err := run(y.period, y.cover)
	if err != nil {
		return Finalized{}, err
	}

	if r.Adjudication == nil || !sameResult(approved, *r.Adjudication) {
		reasons := append(slices.Clone(r.Reasons), ReasonBalanceChanged)
		slices.Sort(reasons)
		r.Reasons = slices.Compact(reasons)
		t, err := s.openVersion(ctx, tx, c, decisionID, r)
		if err != nil {
			return Finalized{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return Finalized{}, fmt.Errorf("committing claim %s's balance_changed version: %w", claimID, err)
		}
		return Finalized{Task: &t}, nil
	}

	at := s.now().UTC().Truncate(time.Microsecond)
	details := audit.Details{"adjudication_id": approvedID.String()}
	for _, e := range []struct {
		kind  string
		paise int64
	}{
		{"paid", int64(ledger.Paid)},
		{"cataract_left", int64(ledger.CataractUsed.Left)},
		{"cataract_right", int64(ledger.CataractUsed.Right)},
		{"modern_treatment", int64(ledger.ModernTreatmentUsed)},
	} {
		if e.paise < 0 {
			return Finalized{}, fmt.Errorf("claim %s: a negative %s of %d paise", claimID, e.kind, e.paise)
		}
		if e.paise == 0 {
			continue
		}
		id, err := uuid.NewV7()
		if err != nil {
			return Finalized{}, fmt.Errorf("making a ledger entry ID: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO ledger_entries (id, policy_id, policy_period_id, member_id, source, claim_id, adjudication_id,
			                            kind, amount_paise)
			VALUES ($1, $2, $3, $4, 'finalize', $5, $6, $7, $8)`,
			id, y.policyID, y.periodID, y.memberID, claimID, *approvedID, e.kind, e.paise); err != nil {
			return Finalized{}, fmt.Errorf("writing claim %s's %s entry: %w", claimID, e.kind, err)
		}
		details[e.kind+"_paise"] = e.paise
	}
	if _, err := audit.Append(ctx, tx, audit.Entry{ClaimID: claimID, At: at, Actor: WorkflowActor, Action: audit.ActionLedgerWritten,
		Details: details}); err != nil {
		return Finalized{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE claims SET status = 'decided', decided_at = $3 WHERE id = $1 AND version = $2`,
		claimID, c.Version, at); err != nil {
		return Finalized{}, fmt.Errorf("deciding claim %s: %w", claimID, err)
	}
	if _, err := audit.Append(ctx, tx, audit.Entry{ClaimID: claimID, At: at, Actor: WorkflowActor, Action: audit.ActionClaimDecided,
		Details: audit.Details{"adjudication_id": approvedID.String(), "version": approved.version,
			"payable_paise": approved.payable, "decision_id": decisionID.String()}}); err != nil {
		return Finalized{}, err
	}
	if _, err := audit.Append(ctx, tx, audit.Entry{ClaimID: claimID, At: at, Actor: WorkflowActor, Action: audit.ActionClaimStatusChanged,
		Details: audit.Details{"from": string(StatusInReview), "to": string(StatusDecided)}}); err != nil {
		return Finalized{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Finalized{}, fmt.Errorf("committing claim %s's finalize: %w", claimID, err)
	}
	return Finalized{Decided: true}, nil
}

// yearLockKey is the policy year's advisory-lock key in ledgerLockClass.
func yearLockKey(periodID uuid.UUID) (class, object int32) {
	sum := sha256.Sum256(periodID[:])
	for _, b := range sum[:4] {
		object = object<<8 | int32(b)
	}
	return ledgerLockClass, object
}

// result is what finalize compares: an adjudication's payable, its lines' payables by label
// and its adjustments in order.
type result struct {
	version     int32
	payable     int64
	lines       map[string]int64
	adjustments []string
}

func readResult(ctx context.Context, tx pgx.Tx, adjudicationID uuid.UUID) (result, error) {
	r := result{lines: map[string]int64{}}
	if err := tx.QueryRow(ctx, `SELECT version, payable_paise FROM adjudications WHERE id = $1`, adjudicationID).
		Scan(&r.version, &r.payable); err != nil {
		return result{}, fmt.Errorf("reading adjudication %s: %w", adjudicationID, err)
	}
	rows, err := tx.Query(ctx, `
		SELECT l.label, al.payable_paise FROM adjudication_lines al JOIN line_items l ON l.id = al.line_item_id
		WHERE al.adjudication_id = $1`, adjudicationID)
	if err != nil {
		return result{}, fmt.Errorf("reading adjudication %s's lines: %w", adjudicationID, err)
	}
	for rows.Next() {
		var label string
		var paise int64
		if err := rows.Scan(&label, &paise); err != nil {
			rows.Close()
			return result{}, err
		}
		r.lines[label] = paise
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return result{}, err
	}
	rows, err = tx.Query(ctx, `
		SELECT coalesce(l.label, ''), a.rule_id, a.deducted_paise FROM adjustments a
		LEFT JOIN line_items l ON l.id = a.line_item_id
		WHERE a.adjudication_id = $1 ORDER BY a.seq`, adjudicationID)
	if err != nil {
		return result{}, fmt.Errorf("reading adjudication %s's adjustments: %w", adjudicationID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var label, rule string
		var paise int64
		if err := rows.Scan(&label, &rule, &paise); err != nil {
			return result{}, err
		}
		r.adjustments = append(r.adjustments, adjustmentKey(label, rule, paise))
	}
	return r, rows.Err()
}

func adjustmentKey(label, rule string, paise int64) string {
	return fmt.Sprintf("%s|%s|%d", label, rule, paise)
}

// sameResult says whether a rerun gives the approved version's payable, line payables and
// adjustments.
func sameResult(approved result, rerun AdjudicationRow) bool {
	if rerun.PayablePaise != approved.payable || len(rerun.Lines) != len(approved.lines) ||
		len(rerun.Adjustments) != len(approved.adjustments) {
		return false
	}
	for _, l := range rerun.Lines {
		if p, ok := approved.lines[l.Label]; !ok || p != l.PayablePaise {
			return false
		}
	}
	for i, a := range rerun.Adjustments {
		if adjustmentKey(a.Label, a.RuleID, a.DeductedPaise) != approved.adjustments[i] {
			return false
		}
	}
	return true
}
