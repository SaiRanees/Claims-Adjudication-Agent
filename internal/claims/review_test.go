package claims_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules/money"
)

// The ledger tests' member and policy year (db/seed/dev.sql, SYN-AS-000002): the 2026-27
// year with ₹5,00,000. Every finalize here spends ₹1 or less of it, and the ledger is
// insert-only, so the year lasts for thousands of runs before `dev reset` is needed.
var (
	ledgerMember = uuid.MustParse("01930000-0000-7000-8000-000000000202")
	ledgerPeriod = uuid.MustParse("01930000-0000-7000-8000-000000000102")
)

// ledgerClaim is a ledger member's claim at adjudicating with one accepted file of two pages.
func ledgerClaim(t *testing.T, pool *pgxpool.Pool) (*claims.Store, uuid.UUID, uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	s := claims.NewStore(pool)
	d := draft()
	d.MemberID = ledgerMember
	res, err := s.Create(ctx, request(newPrincipal(), "key-"+uuid.NewString(), "body", d, (&recorder{}).render))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE claims SET status = 'submitted', submitted_at = now() WHERE id = $1`, res.ClaimID); err != nil {
		t.Fatal(err)
	}
	doc := acceptFile(t, pool, res.ClaimID, "bill-"+uuid.NewString(), 2)
	var pages []claims.PageRow
	for n := 1; n <= 2; n++ {
		sum := sha256.Sum256(fmt.Appendf(nil, "%s-%d", doc, n))
		pages = append(pages, claims.PageRow{PageNumber: n, Fingerprint: fmt.Sprintf("%x", sum), HasTextLayer: true, Text: "text", Spans: json.RawMessage(`[]`)})
	}
	if _, err := s.SavePages(ctx, res.ClaimID, doc, pages); err != nil {
		t.Fatal(err)
	}
	for _, to := range []claims.Status{claims.StatusValidating, claims.StatusExtracting, claims.StatusAdjudicating} {
		if _, err := s.MoveStatus(ctx, res.ClaimID, to, ""); err != nil {
			t.Fatal(err)
		}
	}
	return s, res.ClaimID, doc
}

// inReviewClaim is a ledger member's claim at in_review, with a stored draft, a
// classification and version 1 paying payable on B1-L001, its task waiting for a decision
// when awaits is set. reason is on the task, so a test can find its own tasks in the queue.
// A negative payable means the engine couldn't run: no adjudication.
func inReviewClaim(t *testing.T, pool *pgxpool.Pool, payable int64, awaits bool, reason string) (*claims.Store, claims.Claim, claims.ReviewTask) {
	t.Helper()
	ctx := context.Background()
	s, id, doc := ledgerClaim(t, pool)
	r := claims.Routed{Reasons: []string{reason}, AwaitsDecision: awaits}
	if payable >= 0 {
		if _, _, err := s.SaveDraft(ctx, id, draftRow(doc, "lines")); err != nil {
			t.Fatal(err)
		}
		r.Adjudication = result(classify(t, s, id), payable)
	}
	task, _, err := s.SaveAdjudication(ctx, id, r)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return s, c, task
}

// result is an engine result paying payable of B1-L001's ₹8,000, the rest deducted by one
// adjustment.
func result(classificationID uuid.UUID, payable int64) *claims.AdjudicationRow {
	return &claims.AdjudicationRow{
		ClassificationID: classificationID, RulePack: "arogya-sanjeevani/godigit-2024@1", EngineVersion: "0.1.0",
		ClaimedPaise: 12500000, BilledPaise: 800000, PayablePaise: payable, Flags: json.RawMessage(`[]`),
		Lines: []claims.AdjudicationLineRow{{Label: "B1-L001", Category: "room-rent", Confidence: 95, ClauseIDs: []string{"C.I.1"},
			BilledPaise: 800000, PayablePaise: payable}},
		Adjustments: []claims.AdjustmentRow{{Label: "B1-L001", RuleID: "daily-cap-room", ClauseID: "C.I.1(i)", DeductedPaise: 800000 - payable,
			Inputs: json.RawMessage(`[]`), Explanation: "test"}},
	}
}

func lineID(t *testing.T, pool *pgxpool.Pool, claimID uuid.UUID, label string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := pool.QueryRow(context.Background(), `SELECT id FROM line_items WHERE claim_id = $1 AND label = $2`,
		claimID, label).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func classifiedID(t *testing.T, pool *pgxpool.Pool, claimID uuid.UUID) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := pool.QueryRow(context.Background(), `SELECT line_classification_id FROM adjudications WHERE claim_id = $1 AND version = 1`,
		claimID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func approve(version int32, taskID uuid.UUID, reviewer string) claims.DecisionInput {
	return claims.DecisionInput{TaskID: taskID, Reviewer: reviewer, Outcome: "approve", Reasons: []string{"verified"}, ClaimVersion: version}
}

func countActions(t *testing.T, pool *pgxpool.Pool, claimID uuid.UUID, action string) int {
	t.Helper()
	return len(slices.DeleteFunc(actions(t, pool, claimID), func(a string) bool { return a != action }))
}

func TestLeaseTask(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	s, c, task := inReviewClaim(t, pool, 750000, true, "high_value")
	alice, bob := newPrincipal(), newPrincipal()
	now := time.Now()
	claims.SetNow(s, func() time.Time { return now })

	leased, err := s.LeaseTask(ctx, task.ID, alice)
	if err != nil || leased.Status != claims.TaskLeased || *leased.Assignee != alice ||
		!leased.LeaseExpiresAt.Equal(now.UTC().Truncate(time.Microsecond).Add(claims.LeaseDuration)) || *leased.AdjudicationVersion != 1 {
		t.Fatalf("lease: %+v, %v", leased, err)
	}
	for _, tt := range []struct {
		name     string
		after    time.Duration
		reviewer string
		want     error
	}{
		{"another reviewer while the lease runs", 29 * time.Minute, bob, claims.ErrTaskLeased},
		{"the holder renews", 29 * time.Minute, alice, nil},
		{"another reviewer before the renewed lease runs out", 58 * time.Minute, bob, claims.ErrTaskLeased},
		{"the claim's creator", 0, c.CreatedBy, claims.ErrOwnClaim},
		{"another reviewer once it has run out", 60 * time.Minute, bob, nil},
		{"the first reviewer, now that it is another's", 61 * time.Minute, alice, claims.ErrTaskLeased},
	} {
		t.Run(tt.name, func(t *testing.T) {
			claims.SetNow(s, func() time.Time { return now.Add(tt.after) })
			got, err := s.LeaseTask(ctx, task.ID, tt.reviewer)
			if !errors.Is(err, tt.want) {
				t.Fatalf("err %v, want %v", err, tt.want)
			}
			if err == nil && (*got.Assignee != tt.reviewer || got.Status != claims.TaskLeased) {
				t.Errorf("task %+v", got)
			}
		})
	}
	if _, err := s.LeaseTask(ctx, uuid.New(), alice); !errors.Is(err, claims.ErrTaskNotFound) {
		t.Errorf("no such task: %v", err)
	}
	if n := countActions(t, pool, c.ID, "review_task.leased"); n != 3 {
		t.Errorf("%d review_task.leased events, want 3 (a refused lease records nothing)", n)
	}
}

// TestDecideRefusesARepeatedLine: the engine doesn't run a line marked as a repeat of another
// (ADR 0022), so a change to it is refused before it can stop the claim's recompute.
func TestDecideRefusesARepeatedLine(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	s, id, doc := ledgerClaim(t, pool)
	row := draftRow(doc, "lines")
	repeat := row.Lines[0]
	repeat.Label, repeat.Candidates, repeat.Flags = "B2-L001", json.RawMessage(`{"duplicate_of":"B1-L001"}`), []string{"duplicate_line"}
	row.Lines = append(row.Lines, repeat)
	if _, _, err := s.SaveDraft(ctx, id, row); err != nil {
		t.Fatal(err)
	}
	task, _, err := s.SaveAdjudication(ctx, id, claims.Routed{Reasons: []string{"duplicate_line"}, AwaitsDecision: true,
		Adjudication: result(classify(t, s, id), 1000)})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	reviewer := newPrincipal()
	if _, err := s.LeaseTask(ctx, task.ID, reviewer); err != nil {
		t.Fatal(err)
	}
	d := approve(c.Version, task.ID, reviewer)
	line := lineID(t, pool, id, "B2-L001")
	d.Outcome, d.Reasons = "override", []string{"misread_amount"}
	d.Changes = []claims.ChangeInput{{LineItemID: &line, Field: "amountPaise", Value: "1"}}
	var lineErr *claims.LineError
	if _, err := s.Decide(ctx, d); !errors.As(err, &lineErr) || lineErr.Change != 0 {
		t.Errorf("err %v, want a LineError for change 0", err)
	}
}

func TestDecideRefuses(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	reviewer := newPrincipal()
	for _, tt := range []struct {
		name    string
		payable int64
		awaits  bool
		lease   bool
		edit    func(d *claims.DecisionInput, c claims.Claim)
		want    error
		// wantLine is the LineError's change when the refusal is one.
		wantLine int
	}{
		{"no lease", 1000, true, false, nil, claims.ErrTaskLeased, -1},
		{"another's lease", 1000, true, true, func(d *claims.DecisionInput, _ claims.Claim) { d.Reviewer = newPrincipal() }, claims.ErrTaskLeased, -1},
		{"the claim's creator", 1000, true, true, func(d *claims.DecisionInput, c claims.Claim) { d.Reviewer = c.CreatedBy }, claims.ErrOwnClaim, -1},
		{"no waiting workflow", 1000, false, true, nil, claims.ErrNoWaitingWorkflow, -1},
		{"a stale version", 1000, true, true, func(d *claims.DecisionInput, _ claims.Claim) { d.ClaimVersion-- }, claims.ErrStaleVersion, -1},
		{"nothing to approve", -1, true, true, nil, claims.ErrNothingToApprove, -1},
		{"a line the claim doesn't have", 1000, true, true, func(d *claims.DecisionInput, _ claims.Claim) {
			other := uuid.New()
			d.Outcome, d.Reasons = "override", []string{"misread_amount", "wrong_condition"}
			d.Changes = []claims.ChangeInput{{Field: "accident", Value: "true"}, {LineItemID: &other, Field: "amountPaise", Value: "1"}}
		}, nil, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, c, task := inReviewClaim(t, pool, tt.payable, tt.awaits, "high_value")
			if tt.lease {
				if _, err := s.LeaseTask(ctx, task.ID, reviewer); err != nil {
					t.Fatal(err)
				}
			}
			d := approve(c.Version, task.ID, reviewer)
			if tt.edit != nil {
				tt.edit(&d, c)
			}
			_, err := s.Decide(ctx, d)
			var lineErr *claims.LineError
			switch {
			case tt.wantLine >= 0:
				if !errors.As(err, &lineErr) || lineErr.Change != tt.wantLine {
					t.Fatalf("err %v, want a LineError for change %d", err, tt.wantLine)
				}
			case !errors.Is(err, tt.want):
				t.Fatalf("err %v, want %v", err, tt.want)
			}
			var decisions int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM review_decisions WHERE claim_id = $1`, c.ID).Scan(&decisions); err != nil || decisions != 0 {
				t.Errorf("%d decisions stored (%v), want none", decisions, err)
			}
		})
	}
}

type storedChange struct {
	label, field, value string
	model               *string
}

func readChanges(t *testing.T, pool *pgxpool.Pool, decision uuid.UUID) []storedChange {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT coalesce(l.label, ''), ic.field, ic.value, ic.model_value FROM input_changes ic
		LEFT JOIN line_items l ON l.id = ic.line_item_id WHERE ic.decision_id = $1 ORDER BY ic.seq`, decision)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (storedChange, error) {
		var c storedChange
		return c, r.Scan(&c.label, &c.field, &c.value, &c.model)
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func decisionOf(t *testing.T, pool *pgxpool.Pool, taskID uuid.UUID) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := pool.QueryRow(context.Background(), `SELECT id FROM review_decisions WHERE task_id = $1`, taskID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestDecideAndRecompute decides a correction, saves the recompute's version 2, and decides an
// override on it. Each decision is stored with its changes and the model's values, its task
// decided, review.decided appended and its signal queued; the changes read back in the order
// they were decided.
func TestDecideAndRecompute(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	s, c, task := inReviewClaim(t, pool, 750000, true, "high_value")
	reviewer := newPrincipal()
	if _, err := s.LeaseTask(ctx, task.ID, reviewer); err != nil {
		t.Fatal(err)
	}
	room := lineID(t, pool, c.ID, "B1-L001")
	visit := lineID(t, pool, c.ID, "B1-L002")
	note := "the bill prints ₹7,000"
	decided, err := s.Decide(ctx, claims.DecisionInput{TaskID: task.ID, Reviewer: reviewer, Outcome: "correct",
		Reasons: []string{"misread_amount"}, ClaimVersion: c.Version, Note: &note, Changes: []claims.ChangeInput{
			{LineItemID: &room, Field: "amountPaise", Value: "700000"},
			{LineItemID: &visit, Field: "amountPaise", Value: "50000"},
		}})
	if err != nil || decided.Status != claims.TaskDecided || *decided.Outcome != "correct" || decided.DecidedAt == nil {
		t.Fatalf("decide: %+v, %v", decided, err)
	}
	if _, err := s.Decide(ctx, approve(c.Version, task.ID, reviewer)); !errors.Is(err, claims.ErrTaskDecided) {
		t.Errorf("deciding again: %v, want ErrTaskDecided", err)
	}
	if _, err := s.LeaseTask(ctx, task.ID, newPrincipal()); !errors.Is(err, claims.ErrTaskDecided) {
		t.Errorf("leasing a decided task: %v, want ErrTaskDecided", err)
	}

	first := decisionOf(t, pool, task.ID)
	got := readChanges(t, pool, first)
	if len(got) != 2 || got[0].label != "B1-L001" || got[0].model == nil || *got[0].model != "800000" || got[1].model != nil || got[1].value != "50000" {
		t.Errorf("changes %+v: B1-L001's model value is the extraction's 800000, and B1-L002's amount was missing", got)
	}
	var payload []byte
	if err := pool.QueryRow(ctx, `SELECT payload FROM outbox WHERE claim_id = $1 AND name = 'reviewDecided'`, c.ID).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var signal struct {
		DecisionID uuid.UUID `json:"decisionId"`
	}
	if err := json.Unmarshal(payload, &signal); err != nil || signal.DecisionID != first {
		t.Errorf("signal payload %s, want decision %s", payload, first)
	}
	if n := countActions(t, pool, c.ID, "review.decided"); n != 1 {
		t.Errorf("%d review.decided events", n)
	}

	// The recompute's version 2, saved once however often it is asked, moves the claim's version.
	cid := classifiedID(t, pool, c.ID)
	v2, err := s.SaveVersion(ctx, c.ID, first, claims.Routed{Adjudication: result(cid, 700000), Reasons: []string{"high_value"}})
	if err != nil || *v2.AdjudicationVersion != 2 || !v2.AwaitsDecision || *v2.DecisionID != first || v2.Status != claims.TaskOpen {
		t.Fatalf("version 2: %+v, %v", v2, err)
	}
	again, err := s.SaveVersion(ctx, c.ID, first, claims.Routed{Adjudication: result(cid, 1), Reasons: []string{"x"}})
	if err != nil || again.ID != v2.ID {
		t.Fatalf("saving version 2 again: %+v, %v", again, err)
	}
	moved, err := s.Get(ctx, c.ID)
	if err != nil || moved.Version <= c.Version || moved.Status != claims.StatusInReview {
		t.Fatalf("claim %+v, %v", moved, err)
	}
	if _, err := s.LeaseTask(ctx, v2.ID, reviewer); err != nil {
		t.Fatal(err)
	}
	override := claims.DecisionInput{TaskID: v2.ID, Reviewer: reviewer, Outcome: "override",
		Reasons: []string{"wrong_category", "wrong_condition", "misread_amount"}, ClaimVersion: c.Version, Changes: []claims.ChangeInput{
			{LineItemID: &room, Field: "category", Value: "icu-charges"},
			{Field: "preExisting", Value: "false"},
			{LineItemID: &room, Field: "amountPaise", Value: "710000"},
		}}
	if _, err := s.Decide(ctx, override); !errors.Is(err, claims.ErrStaleVersion) {
		t.Errorf("deciding on the old version: %v, want ErrStaleVersion", err)
	}
	override.ClaimVersion = moved.Version
	if _, err := s.Decide(ctx, override); err != nil {
		t.Fatal(err)
	}
	second := decisionOf(t, pool, v2.ID)
	got = readChanges(t, pool, second)
	if len(got) != 3 || got[0].model == nil || *got[0].model != "room-rent" || got[1].model != nil || got[2].model == nil || *got[2].model != "800000" {
		t.Errorf("override's changes %+v: the model's values are version 1's category and the extraction's amount", got)
	}

	for _, tt := range []struct {
		through uuid.UUID
		want    []claims.StoredChange
	}{
		{first, []claims.StoredChange{{Label: "B1-L001", Field: "amountPaise", Value: "700000"}, {Label: "B1-L002", Field: "amountPaise", Value: "50000"}}},
		{second, []claims.StoredChange{{Label: "B1-L001", Field: "amountPaise", Value: "700000"}, {Label: "B1-L002", Field: "amountPaise", Value: "50000"},
			{Label: "B1-L001", Field: "category", Value: "icu-charges"}, {Field: "preExisting", Value: "false"},
			{Label: "B1-L001", Field: "amountPaise", Value: "710000"}}},
	} {
		changes, err := s.ChangesThrough(ctx, c.ID, tt.through)
		if err != nil || !slices.Equal(changes, tt.want) {
			t.Errorf("changes through %s: %+v, %v; want %+v", tt.through, changes, err, tt.want)
		}
	}
}

func TestListReviewTasks(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	// A reason no other test's task has, so the queue below is this test's tasks only.
	reason := "test_" + uuid.NewString()[:8]
	var ids, claimIDs []uuid.UUID
	var claimed []int64
	var versions []int32
	var s *claims.Store
	// Ahead of every claim's creation, which a submission can't precede.
	base := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	for i := range 4 {
		var c claims.Claim
		var task claims.ReviewTask
		s, c, task = inReviewClaim(t, pool, 1000, true, reason)
		// Submitted in the reverse of the order they were made: the queue follows submission.
		if _, err := pool.Exec(ctx, `UPDATE claims SET submitted_at = $2 WHERE id = $1`, c.ID, base.Add(time.Duration(-i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, task.ID)
		claimIDs = append(claimIDs, c.ID)
		claimed = append(claimed, c.ClaimedAmountPaise)
		versions = append(versions, c.Version+1) // the update above moved it
	}
	slices.Reverse(ids)
	slices.Reverse(claimIDs)
	slices.Reverse(claimed)
	slices.Reverse(versions)
	reviewer := newPrincipal()
	now := time.Now()
	claims.SetNow(s, func() time.Time { return now })
	// ids[1] is leased, ids[2] was leased and its lease ran out, ids[3] is decided.
	for _, id := range ids[1:] {
		if _, err := s.LeaseTask(ctx, id, reviewer); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Decide(ctx, approve(versions[3], ids[3], reviewer)); err != nil {
		t.Fatal(err)
	}
	claims.SetNow(s, func() time.Time { return now.Add(10 * time.Minute) })
	if _, err := pool.Exec(ctx, `UPDATE review_tasks SET lease_expires_at = $2 WHERE id = $1`, ids[2], now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	page := func(status, after string, limit int) ([]uuid.UUID, []string, string) {
		t.Helper()
		tasks, next, err := s.ListReviewTasks(ctx, claims.TaskFilter{Status: status, Reason: reason, After: after, Limit: limit})
		if err != nil {
			t.Fatal(err)
		}
		var got []uuid.UUID
		var statuses []string
		for _, task := range tasks {
			got = append(got, task.ID)
			statuses = append(statuses, task.Status)
		}
		return got, statuses, next
	}
	for _, tt := range []struct {
		status       string
		want         []uuid.UUID
		wantStatuses []string
	}{
		{"", ids[:3], []string{"open", "leased", "open"}},
		{"open", []uuid.UUID{ids[0], ids[2]}, []string{"open", "open"}},
		{"leased", ids[1:2], []string{"leased"}},
		{"decided", ids[3:], []string{"decided"}},
	} {
		got, statuses, next := page(tt.status, "", 10)
		if !slices.Equal(got, tt.want) || !slices.Equal(statuses, tt.wantStatuses) || next != "" {
			t.Errorf("status %q: %v %v (next %q), want %v %v", tt.status, got, statuses, next, tt.want, tt.wantStatuses)
		}
	}
	first, _, next := page("", "", 2)
	second, _, last := page("", next, 2)
	if !slices.Equal(first, ids[:2]) || !slices.Equal(second, ids[2:3]) || next == "" || last != "" {
		t.Errorf("pages %v then %v (cursors %q, %q)", first, second, next, last)
	}
	if _, _, err := s.ListReviewTasks(ctx, claims.TaskFilter{After: "not a cursor", Limit: 2}); !errors.Is(err, claims.ErrBadCursor) {
		t.Errorf("a bad cursor: %v", err)
	}

	// One claim's tasks, each with its claim's claimed amount.
	for i := range ids {
		tasks, next, err := s.ListReviewTasks(ctx, claims.TaskFilter{Status: claims.TaskDecided, ClaimID: &claimIDs[i], Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if i < 3 && (len(tasks) != 0 || next != "") {
			t.Errorf("claim %d's decided tasks are %+v, want none", i, tasks)
		}
		if all, _, err := s.ListReviewTasks(ctx, claims.TaskFilter{ClaimID: &claimIDs[i], Limit: 10}); err != nil {
			t.Fatal(err)
		} else if i < 3 && (len(all) != 1 || all[0].ID != ids[i] || all[0].ClaimedPaise != claimed[i]) {
			t.Errorf("claim %d's tasks are %+v, want task %s claiming %d", i, all, ids[i], claimed[i])
		}
		if i == 3 && (len(tasks) != 1 || tasks[0].ID != ids[3] || tasks[0].ClaimedPaise != claimed[3]) {
			t.Errorf("claim 3's decided tasks are %+v, want task %s claiming %d", tasks, ids[3], claimed[3])
		}
	}
}

// ledgerRun is a FinalizeRun whose engine pays payable while the year's earlier use is p0,
// and half of it once another claim has spent from the year.
func ledgerRun(cid uuid.UUID, p0 money.Paise, payable int64) claims.FinalizeRun {
	return func(_ rules.PolicyPeriod, cover rules.Cover) (claims.Routed, rules.Ledger, error) {
		pay := payable
		if cover.PaidThisYear != p0 {
			pay = payable / 2
		}
		return claims.Routed{Adjudication: result(cid, pay), Reasons: []string{"high_value"}},
			rules.Ledger{Paid: money.Paise(pay), CataractUsed: rules.EyeAmounts{Right: money.Paise(pay)}}, nil
	}
}

// approved is a ledger member's claim whose version 1, paying payable, a reviewer approved.
func approved(t *testing.T, pool *pgxpool.Pool, payable int64) (*claims.Store, claims.Claim, uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	s, c, task := inReviewClaim(t, pool, payable, true, "high_value")
	reviewer := newPrincipal()
	if _, err := s.LeaseTask(ctx, task.ID, reviewer); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Decide(ctx, approve(c.Version, task.ID, reviewer)); err != nil {
		t.Fatal(err)
	}
	return s, c, decisionOf(t, pool, task.ID)
}

// coverOf reads the claim's cover, and fails the test when the ledger test year is nearly spent.
func coverOf(t *testing.T, s *claims.Store, claimID uuid.UUID) rules.Cover {
	t.Helper()
	_, cover, err := s.Cover(context.Background(), claimID)
	if err != nil {
		t.Fatal(err)
	}
	if left := cover.Tranches[0].SumInsured - cover.PaidThisYear; left < 1000 {
		t.Fatalf("the ledger test year (SYN-AS-000002) has %d paise left: run `go run ./cmd/dev reset`", left)
	}
	return cover
}

func TestFinalize(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	s, c, decision := approved(t, pool, 100)
	before := coverOf(t, s, c.ID)
	run := ledgerRun(classifiedID(t, pool, c.ID), before.PaidThisYear, 100)

	for range 2 { // the second call finds the claim decided
		got, err := s.Finalize(ctx, c.ID, decision, run)
		if err != nil || !got.Decided || got.Task != nil {
			t.Fatalf("finalize: %+v, %v", got, err)
		}
	}
	after := coverOf(t, s, c.ID)
	if after.PaidThisYear-before.PaidThisYear < 100 || after.CataractUsed.Right-before.CataractUsed.Right < 100 {
		t.Errorf("cover before %+v, after %+v: the claim's 100 paise aren't in it", before, after)
	}
	decided, err := s.Get(ctx, c.ID)
	if err != nil || decided.Status != claims.StatusDecided || decided.DecidedAt == nil {
		t.Fatalf("claim %+v, %v", decided, err)
	}
	rows, err := pool.Query(ctx, `SELECT kind || ':' || amount_paise FROM ledger_entries WHERE claim_id = $1 ORDER BY kind`, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	kinds, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"cataract_right:100", "paid:100"}; !slices.Equal(kinds, want) {
		t.Errorf("entries %v, want %v (no row for a kind with nothing used)", kinds, want)
	}
	got := actions(t, pool, c.ID)
	if want := []string{"ledger.written", "claim.decided", "claim.status_changed"}; !slices.Equal(got[len(got)-3:], want) {
		t.Errorf("last events %v, want %v", got[len(got)-3:], want)
	}
	if ev := statusEvents(t, pool, c.ID); ev[len(ev)-1] != "in_review>decided " {
		t.Errorf("status events %q", ev)
	}
}

// TestFinalizeTwoClaimsOnOneYear finalizes two approved claims of one policy year at once, in
// both lock orders. The test holds the year's advisory lock, queues one finalize behind it,
// waits until Postgres reports it blocked, queues the other behind that one, and lets go, so
// each run has the order it was set up for. The first is decided on its approved payable. The
// second sees the first's entry, so its engine pays less, and it gets a version routed with
// balance_changed instead of being paid a different amount.
func TestFinalizeTwoClaimsOnOneYear(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	conn := func() *pgx.Conn {
		c, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close(context.Background()) })
		return c
	}
	holder, observer := conn(), conn()
	class, object := claims.YearLockKey(ledgerPeriod)

	for _, aFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("a first %v", aFirst), func(t *testing.T) {
			sa, a, da := approved(t, pool, 100)
			sb, b, db := approved(t, pool, 100)
			stores, ids, decisions := []*claims.Store{sa, sb}, []uuid.UUID{a.ID, b.ID}, []uuid.UUID{da, db}
			p0 := coverOf(t, sa, a.ID).PaidThisYear
			var results [2]claims.Finalized
			var errs [2]error
			finalize := func(i int) func() {
				run := ledgerRun(classifiedID(t, pool, ids[i]), p0, 100)
				return func() { results[i], errs[i] = stores[i].Finalize(ctx, ids[i], decisions[i], run) }
			}
			first, second := 0, 1
			if !aFirst {
				first, second = 1, 0
			}

			tx, err := holder.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var holderPID int32
			if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&holderPID); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, $2)`, class, object); err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			wg.Add(2)
			go func() { defer wg.Done(); finalize(first)() }()
			queued := waitForOneBlockedBy(t, observer, holderPID)
			go func() { defer wg.Done(); finalize(second)() }()
			waitForOneBlockedBy(t, observer, queued)
			if err := tx.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			wg.Wait()

			if errs[0] != nil || errs[1] != nil {
				t.Fatalf("finalize: %v, %v", errs[0], errs[1])
			}
			if !results[first].Decided || results[second].Decided || results[second].Task == nil {
				t.Fatalf("results %+v: want the first decided and the second given a new version", results)
			}
			task := results[second].Task
			if !slices.Contains(task.Reasons, "balance_changed") || *task.AdjudicationVersion != 2 || !task.AwaitsDecision {
				t.Errorf("the second's task %+v", task)
			}
			var paid int64
			var status string
			if err := pool.QueryRow(ctx, `
				SELECT c.status, coalesce((SELECT sum(amount_paise) FROM ledger_entries WHERE claim_id = c.id), 0)
				FROM claims c WHERE c.id = $1`, ids[second]).Scan(&status, &paid); err != nil {
				t.Fatal(err)
			}
			if status != "in_review" || paid != 0 {
				t.Errorf("the second claim is %s with %d paise in the ledger; want in_review with none", status, paid)
			}
			var payable int64
			if err := pool.QueryRow(ctx, `SELECT payable_paise FROM adjudications WHERE claim_id = $1 AND version = 2`, ids[second]).Scan(&payable); err != nil || payable != 50 {
				t.Errorf("the second's version 2 pays %d (%v), want 50", payable, err)
			}
			// Asked again, the second finds the version it made, and runs nothing.
			again, err := stores[second].Finalize(ctx, ids[second], decisions[second], nil)
			if err != nil || again.Task == nil || again.Task.ID != task.ID {
				t.Errorf("finalizing the second again: %+v, %v", again, err)
			}
		})
	}
}

// waitForOneBlockedBy waits until exactly one backend is blocked by the backend pid, and
// returns that backend's pid: how the test knows a finalize has reached the year's lock.
func waitForOneBlockedBy(t *testing.T, conn *pgx.Conn, pid int32) int32 {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		rows, err := conn.Query(context.Background(), `SELECT pid FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))`, pid)
		if err != nil {
			t.Fatal(err)
		}
		blocked, err := pgx.CollectRows(rows, pgx.RowTo[int32])
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case len(blocked) == 1:
			return blocked[0]
		case len(blocked) > 1:
			t.Fatalf("%d backends are blocked by backend %d, want one", len(blocked), pid)
		case time.Now().After(deadline):
			t.Fatalf("no finalize reached the year's lock within 30 seconds (backend %d holds it)", pid)
		}
		time.Sleep(2 * time.Millisecond)
	}
}
