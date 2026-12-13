package claims_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
)

// reportingCase is one claim, as bare rows, and what the reporting views must say about it.
type reportingCase struct {
	name      string
	status    string
	submitted time.Duration // how long ago the claim was submitted
	updated   time.Duration // how long ago its row last changed
	task      string        // its review task's status, "" for none
	asked     bool          // it has a document request
	due       time.Duration // how long ago that request fell due; negative is in the future
	failedFor string        // the reason code on its move to failed
	decided   time.Duration // how long ago a decided task was decided
	reopened  bool          // a later task is open as well, as after a recompute

	pastTarget bool
	problem    string // "", "failed" or "stuck"
	alerting   bool
	overdue    bool
	noTask     bool // in_review_without_task shows it
}

func reportingCases() []reportingCase {
	const (
		h      = time.Hour
		days10 = 10 * 24 * time.Hour
		s      = time.Second
	)
	cases := []reportingCase{
		{name: "a task just inside its target", status: "in_review", submitted: days10 - s, task: "open"},
		{name: "a task exactly at its target", status: "in_review", submitted: days10, task: "open"},
		{name: "a task just past its target", status: "in_review", submitted: days10 + s, task: "open", pastTarget: true},
		{name: "a leased task past its target", status: "in_review", submitted: days10 + h, task: "leased", pastTarget: true},
		{name: "a decided task", status: "in_review", submitted: days10 + h, task: "decided"},

		{name: "failed just inside the window", status: "failed", submitted: 48 * h, updated: 24*h - s,
			failedFor: "stalled", problem: "failed", alerting: true},
		{name: "failed outside the window", status: "failed", submitted: 48 * h, updated: 24*h + s,
			failedFor: "daily_limit", problem: "failed"},
		{name: "failed with no audit event", status: "failed", submitted: h, updated: h, problem: "failed", alerting: true},

		{name: "an ask not yet due", status: "awaiting_documents", submitted: h, asked: true, due: -h},
		{name: "an ask just due", status: "awaiting_documents", submitted: h, asked: true, due: 5*time.Minute - s},
		{name: "an ask overdue", status: "awaiting_documents", submitted: h, asked: true, due: 5*time.Minute + s, overdue: true},
		{name: "an ask the claim has moved past", status: "in_review", submitted: h, asked: true, due: h},

		// A decision recorded and nothing done with it (migration 000010): the claim is in review
		// and every task of it is decided. The target is two hours from the last decision, or
		// from the claim's last change when it has no task at all.
		{name: "decided just inside two hours, nothing opened", status: "in_review", submitted: h,
			task: "decided", decided: 2*h - s},
		{name: "decided just past two hours, nothing opened", status: "in_review", submitted: h,
			task: "decided", decided: 2*h + s, noTask: true},
		{name: "decided long ago, the next task open", status: "in_review", submitted: h,
			task: "decided", decided: 3 * h, reopened: true},
		{name: "decided long ago, the claim decided too", status: "decided", submitted: h,
			task: "decided", decided: 3 * h},
		{name: "no task, just inside two hours", status: "in_review", submitted: 3 * h, updated: 2*h - s},
		{name: "no task, just past two hours", status: "in_review", submitted: 3 * h, updated: 2*h + s, noTask: true},
	}
	for _, status := range []string{"submitted", "validating", "extracting", "adjudicating"} {
		cases = append(cases,
			reportingCase{name: status + " just inside two hours", status: status, submitted: 3 * h, updated: 2*h - s},
			reportingCase{name: status + " stuck", status: status, submitted: 3 * h, updated: 2*h + s,
				problem: "stuck", alerting: true})
	}
	// A status that waits for a person, or is over, is never stuck, however old. An old claim
	// in review with no task at all is the in_review_without_task gap, which no other view sees.
	for _, status := range []string{"draft", "awaiting_documents", "in_review", "decided", "closed", "rejected"} {
		cases = append(cases, reportingCase{name: "an old " + status + " claim", status: status,
			submitted: 72 * h, updated: 48 * h, noTask: status == "in_review"})
	}
	return cases
}

// TestReportingViews (ADR 0027) puts each case in as bare rows and reads the five views.
//
// The cases that must appear need a principal without the "test-" prefix, which CLAUDE.md
// otherwise requires of every test principal. The exception holds only here: everything is in
// one transaction that is rolled back, so no row is left for the relay, the review queue or a
// dashboard. Each case is also put in as a test claim, which no view may show.
func TestReportingViews(t *testing.T) {
	url := os.Getenv("TEST_OWNER_DATABASE_URL")
	if url == "" {
		const msg = "TEST_OWNER_DATABASE_URL is not set; only claims_owner can both write the cases and read the views"
		if os.Getenv("TEST_S3_REQUIRED") != "" {
			t.Fatal(msg)
		}
		t.Skip(msg)
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal("connecting as claims_owner failed") // pgx's error would carry the URL
	}
	t.Cleanup(pool.Close)
	// Repeatable read, so the status counts before and after differ only by these rows,
	// whatever other packages' tests commit meanwhile. now() is the transaction's start, so
	// "just inside" and "just past" are exact.
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })

	before := statusCounts(t, tx)
	cases := reportingCases()
	shown := make([]uuid.UUID, len(cases))
	hidden := make([]uuid.UUID, len(cases))
	added := map[string]int64{}
	for i, c := range cases {
		shown[i] = insertReportingCase(t, tx, c, "view-"+uuid.NewString())
		hidden[i] = insertReportingCase(t, tx, c, platform.TestPrincipalPrefix+uuid.NewString())
		added[c.status]++
	}

	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			checkPastTarget(t, tx, shown[i], c, c.pastTarget)
			checkProblem(t, tx, shown[i], c, c.problem != "")
			checkOverdue(t, tx, shown[i], c, c.overdue)
			checkNoTask(t, tx, shown[i], c, c.noTask)
		})
		t.Run(c.name+", as a test claim", func(t *testing.T) {
			checkPastTarget(t, tx, hidden[i], c, false)
			checkProblem(t, tx, hidden[i], c, false)
			checkOverdue(t, tx, hidden[i], c, false)
			checkNoTask(t, tx, hidden[i], c, false)
		})
	}

	after := statusCounts(t, tx)
	for status, n := range added {
		if got := after[status] - before[status]; got != n {
			t.Errorf("claims_by_status: %s grew by %d, want %d (test claims left out)", status, got, n)
		}
	}
}

func insertReportingCase(t *testing.T, tx pgx.Tx, c reportingCase, principal string) uuid.UUID {
	t.Helper()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(context.Background(), sql, args...); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
	id := uuid.New()
	exec(`INSERT INTO claims (id, member_id, status, admitted_on, discharged_on, hospital_name,
			claimed_amount_paise, workflow_id, created_by, created_at, updated_at, submitted_at, decided_at)
		VALUES ($1::uuid, $2, $3::text, DATE '2026-10-01', DATE '2026-10-05', 'Synthetic Test Hospital', 12500000,
			'claim-' || $1::uuid::text, $4, now() - interval '60 days', now() - make_interval(secs => $5),
			CASE WHEN $3::text <> 'draft' THEN now() - make_interval(secs => $6) END,
			CASE WHEN $3::text IN ('decided', 'closed') THEN now() END)`,
		id, seededMember, c.status, principal, c.updated.Seconds(), c.submitted.Seconds())
	if c.task != "" {
		exec(`INSERT INTO review_tasks (id, claim_id, reason_codes, status, assignee, lease_expires_at, outcome, decided_at)
			VALUES ($1, $2, '{high_value,low_confidence}', $3::text,
				CASE WHEN $3::text = 'leased' THEN 'view-reviewer' END,
				CASE WHEN $3::text = 'leased' THEN now() + interval '30 minutes' END,
				CASE WHEN $3::text = 'decided' THEN 'approve' END,
				CASE WHEN $3::text = 'decided' THEN now() - make_interval(secs => $4) END)`,
			uuid.New(), id, c.task, c.decided.Seconds())
	}
	if c.reopened {
		exec(`INSERT INTO review_tasks (id, claim_id, reason_codes, status) VALUES ($1, $2, '{low_confidence}', 'open')`,
			uuid.New(), id)
	}
	if c.asked {
		exec(`INSERT INTO document_requests (id, claim_id, types, wait_seconds, created_at, due_at)
			VALUES ($1, $2, '{claim_form,kyc}', 60, now() - make_interval(secs => $3) - interval '60 seconds',
				now() - make_interval(secs => $3))`, uuid.New(), id, c.due.Seconds())
	}
	if c.failedFor != "" {
		hash := sha256.Sum256(id[:])
		exec(`INSERT INTO audit_events (claim_id, seq, actor_type, actor_id, action, details, hash)
			VALUES ($1, 1, 'service', 'workflow', 'claim.status_changed',
				jsonb_build_object('from', 'extracting', 'to', 'failed', 'reason', $2::text), $3)`,
			id, c.failedFor, hash[:])
	}
	return id
}

func checkPastTarget(t *testing.T, tx pgx.Tx, claim uuid.UUID, c reportingCase, want bool) {
	t.Helper()
	var claimStatus, taskStatus, reasons string
	var age int64
	err := tx.QueryRow(context.Background(), `SELECT claim_status, task_status, reason_codes, age_seconds
		FROM reporting.review_tasks_past_target WHERE claim_id = $1`, claim).Scan(&claimStatus, &taskStatus, &reasons, &age)
	if !found(t, "review_tasks_past_target", err, want) {
		return
	}
	if claimStatus != c.status || taskStatus != c.task || reasons != "high_value, low_confidence" || age != int64(c.submitted.Seconds()) {
		t.Errorf("review_tasks_past_target: %s, %s, %q, %ds", claimStatus, taskStatus, reasons, age)
	}
}

func checkProblem(t *testing.T, tx pgx.Tx, claim uuid.UUID, c reportingCase, want bool) {
	t.Helper()
	var status, problem, reason string
	var age int64
	var alerting bool
	err := tx.QueryRow(context.Background(), `SELECT status, problem, coalesce(reason_code, ''), age_seconds, alerting
		FROM reporting.failed_and_stuck_claims WHERE claim_id = $1`, claim).Scan(&status, &problem, &reason, &age, &alerting)
	if !found(t, "failed_and_stuck_claims", err, want) {
		return
	}
	if status != c.status || problem != c.problem || reason != c.failedFor || alerting != c.alerting || age != int64(c.updated.Seconds()) {
		t.Errorf("failed_and_stuck_claims: %s, %s, reason %q, %ds, alerting %v", status, problem, reason, age, alerting)
	}
}

func checkOverdue(t *testing.T, tx pgx.Tx, claim uuid.UUID, c reportingCase, want bool) {
	t.Helper()
	var status, types string
	var age int64
	err := tx.QueryRow(context.Background(), `SELECT status, requested_types, age_seconds
		FROM reporting.overdue_document_requests WHERE claim_id = $1`, claim).Scan(&status, &types, &age)
	if !found(t, "overdue_document_requests", err, want) {
		return
	}
	if status != c.status || types != "claim_form, kyc" || age != int64(c.due.Seconds()) {
		t.Errorf("overdue_document_requests: %s, %q, %ds", status, types, age)
	}
}

func checkNoTask(t *testing.T, tx pgx.Tx, claim uuid.UUID, c reportingCase, want bool) {
	t.Helper()
	var status, outcome string
	var age int64
	err := tx.QueryRow(context.Background(), `SELECT claim_status, last_outcome, age_seconds
		FROM reporting.in_review_without_task WHERE claim_id = $1`, claim).Scan(&status, &outcome, &age)
	if !found(t, "in_review_without_task", err, want) {
		return
	}
	// Counted from the last decision, or from the claim's last change when it has no task.
	wantOutcome, wantAge := "", c.updated
	if c.task == "decided" {
		wantOutcome, wantAge = "approve", c.decided
	}
	if status != c.status || outcome != wantOutcome || age != int64(wantAge.Seconds()) {
		t.Errorf("in_review_without_task: %s, outcome %q, %ds; want %s, %q, %ds",
			status, outcome, age, c.status, wantOutcome, int64(wantAge.Seconds()))
	}
}

// found reports whether the view returned the claim's row, and fails the test when that isn't
// what was wanted.
func found(t *testing.T, view string, err error, want bool) bool {
	t.Helper()
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if want {
			t.Errorf("%s doesn't show the claim", view)
		}
	case err != nil:
		t.Fatalf("%s: %v", view, err)
	case !want:
		t.Errorf("%s shows the claim, and must not", view)
	default:
		return true
	}
	return false
}

func statusCounts(t *testing.T, tx pgx.Tx) map[string]int64 {
	t.Helper()
	rows, err := tx.Query(context.Background(), `SELECT status, claims FROM reporting.claims_by_status`)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	var status string
	var n int64
	if _, err := pgx.ForEachRow(rows, []any{&status, &n}, func() error {
		out[status] = n
		return nil
	}); err != nil {
		t.Fatalf("claims_by_status: %v", err)
	}
	return out
}
