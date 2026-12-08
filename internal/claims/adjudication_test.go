package claims_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
)

// adjudicatingClaim is a claim at adjudicating with one accepted file of two
// pages, as the workflow leaves it before AdjudicateClaim.
func adjudicatingClaim(t *testing.T, pool *pgxpool.Pool) (*claims.Store, uuid.UUID, uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	s, id := newSubmittedClaim(t, pool)
	doc := acceptFile(t, pool, id, "bill-"+uuid.NewString(), 2)
	var pages []claims.PageRow
	for n := 1; n <= 2; n++ {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s-%d", doc, n)))
		pages = append(pages, claims.PageRow{PageNumber: n, Fingerprint: fmt.Sprintf("%x", sum), HasTextLayer: true, Text: "text", Spans: json.RawMessage(`[]`)})
	}
	if _, err := s.SavePages(ctx, id, doc, pages); err != nil {
		t.Fatal(err)
	}
	for _, to := range []claims.Status{claims.StatusValidating, claims.StatusExtracting, claims.StatusAdjudicating} {
		if _, err := s.MoveStatus(ctx, id, to, ""); err != nil {
			t.Fatal(err)
		}
	}
	return s, id, doc
}

func i64(v int64) *int64 { return &v }

func draftRow(doc uuid.UUID, lines string) claims.DraftRow {
	return claims.DraftRow{
		Header:      json.RawMessage(`{"admission":"2026-10-01","discharge":"2026-10-05"}`),
		LinesSHA256: sha256.Sum256([]byte(lines)),
		Lines: []claims.LineItemRow{
			{Label: "B1-L001", DocumentID: doc, Page: 1, BillType: "hospital_bill", Description: "Room Rent",
				Quantity: i64(4), UnitPricePaise: i64(200000), AmountPaise: i64(800000), Candidates: json.RawMessage(`{}`)},
			{Label: "B1-L002", DocumentID: doc, Page: 2, BillType: "hospital_bill", Description: "Consultant Visit",
				Quantity: i64(1), UnitPricePaise: nil, AmountPaise: nil, Candidates: json.RawMessage(`{}`), Flags: []string{"line_value_missing"}},
		},
	}
}

// classify stores a valid classification for the claim, on a model call of
// its own.
func classify(t *testing.T, s *claims.Store, id uuid.UUID) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	hash := sha256.Sum256([]byte("classify-" + id.String()))
	call, _, err := s.ClaimModelCall(ctx, claims.ModelCallKey{ClaimID: id, Step: "line_classifier", RequestHash: hash,
		Provider: "gemini", Model: "m", PromptHash: sha256.Sum256([]byte("p"))}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	row := claims.ClassificationRow{Source: "single", SchemaVersion: "line_classifier.v1", RequestHash: hash, ModelCallID: call.ID,
		Output: json.RawMessage(`{"valid":true}`), Checks: json.RawMessage(`{}`), Valid: true}
	cid, wrote, err := s.SaveClassification(ctx, id, row)
	if err != nil || !wrote {
		t.Fatalf("first save: %v, %v", wrote, err)
	}
	again, wrote, err := s.SaveClassification(ctx, id, row)
	if err != nil || wrote || again != cid {
		t.Fatalf("second save: %v, %v, %v (want the first row, unwritten)", again, wrote, err)
	}
	return cid
}

func actions(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT action FROM audit_events WHERE claim_id = $1 ORDER BY seq`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

func TestSaveDraftWritesOnce(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	s, id, doc := adjudicatingClaim(t, pool)

	ids, wrote, err := s.SaveDraft(ctx, id, draftRow(doc, "lines-a"))
	if err != nil || !wrote || len(ids) != 2 {
		t.Fatalf("first save: %v, %v, %v", ids, wrote, err)
	}
	again, wrote, err := s.SaveDraft(ctx, id, draftRow(doc, "lines-a"))
	if err != nil || wrote || again["B1-L001"] != ids["B1-L001"] {
		t.Fatalf("the same draft again: %v, %v, %v", again, wrote, err)
	}
	if _, _, err := s.SaveDraft(ctx, id, draftRow(doc, "lines-b")); !errors.Is(err, claims.ErrDraftDiffers) {
		t.Errorf("a different draft: %v, want ErrDraftDiffers", err)
	}
}

func TestSaveAdjudication(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	s, id, doc := adjudicatingClaim(t, pool)
	if _, _, err := s.SaveDraft(ctx, id, draftRow(doc, "lines")); err != nil {
		t.Fatal(err)
	}
	cid := classify(t, s, id)
	r := claims.Routed{
		Adjudication: &claims.AdjudicationRow{
			ClassificationID: cid, RulePack: "arogya-sanjeevani/godigit-2024@1", EngineVersion: "0.1.0",
			ClaimedPaise: 12500000, BilledPaise: 800000, PayablePaise: 750000, Flags: json.RawMessage(`[{"code":"bill_discount","figurePaise":0}]`),
			Lines: []claims.AdjudicationLineRow{{Label: "B1-L001", Category: "room-rent", Confidence: 95, ClauseIDs: []string{"C.I.1"}, BilledPaise: 800000, PayablePaise: 750000}},
			Adjustments: []claims.AdjustmentRow{{Label: "B1-L001", RuleID: "daily-cap-room", ClauseID: "C.I.1(i)", DeductedPaise: 50000,
				Inputs: json.RawMessage(`[]`), Explanation: "Room charges above the daily room cap (C.I.1(i)): ₹500.00 deducted from B1-L001."}},
		},
		Reasons: []string{"claimed_amount_mismatch", "high_value"},
	}
	task, wrote, err := s.SaveAdjudication(ctx, id, r)
	if err != nil || !wrote || task.AdjudicationID == nil || !slices.Equal(task.Reasons, r.Reasons) || task.Status != "open" {
		t.Fatalf("save: %+v, %v, %v", task, wrote, err)
	}
	// A retried step finds its task and writes nothing.
	again, wrote, err := s.SaveAdjudication(ctx, id, r)
	if err != nil || wrote || again.ID != task.ID {
		t.Fatalf("second save: %+v, %v, %v", again, wrote, err)
	}
	c, err := s.Get(ctx, id)
	if err != nil || c.Status != claims.StatusInReview {
		t.Fatalf("claim %v, %v; want in_review", c.Status, err)
	}
	got := actions(t, pool, id)
	tail := got[len(got)-3:]
	if want := []string{"adjudication.created", "review_task.opened", "claim.status_changed"}; !slices.Equal(tail, want) {
		t.Errorf("last audit events %v, want %v", tail, want)
	}
	if ev := statusEvents(t, pool, id); ev[len(ev)-1] != "adjudicating>in_review " {
		t.Errorf("status events %q", ev)
	}

	a, err := s.LatestAdjudication(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if a.Version != 1 || a.PayablePaise != 750000 || len(a.Lines) != 1 || a.Lines[0].Label != "B1-L001" || a.Lines[0].Page != 1 ||
		len(a.Adjustments) != 1 || a.Adjustments[0].LineItemID == nil || !slices.Equal(a.Reasons, r.Reasons) {
		t.Errorf("latest %+v", a)
	}
	rv, err := s.ReviewOf(ctx, id)
	if err != nil || !rv.HasTask || !rv.HasTotals || rv.PayablePaise != 750000 || rv.DeductedPaise != 50000 || rv.ClaimedPaise != 12500000 {
		t.Errorf("review %+v, %v", rv, err)
	}
}

// TestLatestAdjudicationListsExcludedDuplicates: a line the draft marked as a repeat of an
// earlier bill's isn't one of the adjudication's lines, and is listed beside them with the line
// it repeats.
func TestLatestAdjudicationListsExcludedDuplicates(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	s, id, doc := adjudicatingClaim(t, pool)
	d := draftRow(doc, "lines-with-a-repeat")
	d.Lines = append(d.Lines, claims.LineItemRow{
		Label: "B2-L001", DocumentID: doc, Page: 2, BillType: "pharmacy_bill", Description: "Room Rent",
		Quantity: i64(4), UnitPricePaise: i64(200000), AmountPaise: i64(800000),
		Candidates: json.RawMessage(`{"duplicate_of":"B1-L001"}`), Flags: []string{"duplicate_line"},
	})
	ids, _, err := s.SaveDraft(ctx, id, d)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SaveAdjudication(ctx, id, claims.Routed{
		Adjudication: &claims.AdjudicationRow{
			ClassificationID: classify(t, s, id), RulePack: "arogya-sanjeevani/godigit-2024@1", EngineVersion: "0.1.0",
			ClaimedPaise: 800000, BilledPaise: 800000, PayablePaise: 800000, Flags: json.RawMessage(`[]`),
			Lines: []claims.AdjudicationLineRow{{Label: "B1-L001", Category: "room-rent", Confidence: 95, BilledPaise: 800000, PayablePaise: 800000}},
		},
		Reasons: []string{"duplicate_line"},
	}); err != nil {
		t.Fatal(err)
	}
	a, err := s.LatestAdjudication(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	want := []claims.ExcludedLine{{
		LineItemID: ids["B2-L001"], Label: "B2-L001", DocumentID: doc, Page: 2, Description: "Room Rent",
		AmountPaise: 800000, DuplicateOf: "B1-L001",
	}}
	if !slices.Equal(a.Excluded, want) {
		t.Errorf("excluded %+v, want %+v", a.Excluded, want)
	}
	if len(a.Lines) != 1 || a.Lines[0].Label != "B1-L001" {
		t.Errorf("lines %+v, want only B1-L001", a.Lines)
	}
}

// TestSaveAdjudicationWithoutAnEngineRun: a claim the engine can't run gets
// its task and its reasons, moves to in_review, and has no adjudication.
func TestSaveAdjudicationWithoutAnEngineRun(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	s, id, _ := adjudicatingClaim(t, pool)
	task, wrote, err := s.SaveAdjudication(ctx, id, claims.Routed{Reasons: []string{"no_stay", "not_computable"}})
	if err != nil || !wrote || task.AdjudicationID != nil {
		t.Fatalf("save: %+v, %v, %v", task, wrote, err)
	}
	if _, err := s.LatestAdjudication(ctx, id); !errors.Is(err, claims.ErrNoAdjudication) {
		t.Errorf("latest: %v, want ErrNoAdjudication", err)
	}
	rv, err := s.ReviewOf(ctx, id)
	if err != nil || rv.HasTotals || !slices.Equal(rv.Reasons, []string{"no_stay", "not_computable"}) {
		t.Errorf("review %+v, %v", rv, err)
	}
	if got := actions(t, pool, id); slices.Contains(got, "adjudication.created") || !slices.Contains(got, "review_task.opened") {
		t.Errorf("audit events %v", got)
	}
}

func TestSaveAdjudicationNeedsAdjudicating(t *testing.T) {
	pool := connect(t)
	s, id := newSubmittedClaim(t, pool)
	if _, _, err := s.SaveAdjudication(context.Background(), id, claims.Routed{}); !errors.Is(err, claims.ErrBadTransition) {
		t.Errorf("a submitted claim: %v, want ErrBadTransition", err)
	}
	if _, _, err := s.SaveAdjudication(context.Background(), uuid.New(), claims.Routed{}); !errors.Is(err, claims.ErrNotFound) {
		t.Errorf("no such claim: %v, want ErrNotFound", err)
	}
}

// TestCover reads the seeded member's cover: dev.sql's year from 1 April 2026
// with ₹5,00,000 and no bonus, continuous since 1 April 2023.
func TestCover(t *testing.T) {
	pool := connect(t)
	s, id := newSubmittedClaim(t, pool)
	period, cover, err := s.Cover(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if period.Start.String() != "2026-04-01" || period.End.String() != "2027-03-31" || period.WordingUIN == "" {
		t.Errorf("period %+v", period)
	}
	if len(cover.Tranches) != 1 || cover.Tranches[0].SumInsured != 50000000 || cover.Tranches[0].ContinuousSince.String() != "2023-04-01" ||
		cover.CumulativeBonus != 0 || cover.PaidThisYear != 0 {
		t.Errorf("cover %+v", cover)
	}
}
