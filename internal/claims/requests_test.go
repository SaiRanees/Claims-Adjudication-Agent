package claims_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
)

func TestRequestDocumentsAsksOnceAndMovesTheClaim(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	s, id := newSubmittedClaim(t, pool)

	if _, _, err := s.RequestDocuments(ctx, id, []string{"kyc"}, time.Hour); !errors.Is(err, claims.ErrBadTransition) {
		t.Fatalf("asking a submitted claim: %v, want ErrBadTransition", err)
	}
	if _, err := s.MoveStatus(ctx, id, claims.StatusValidating, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RequestDocuments(ctx, id, []string{"kyc"}, 0); !errors.Is(err, claims.ErrNoWait) {
		t.Fatalf("no wait: %v, want ErrNoWait", err)
	}

	first, created, err := s.RequestDocuments(ctx, id, []string{"claim_form", "kyc"}, 90*time.Second)
	if err != nil || !created {
		t.Fatalf("first ask: created %v, %v", created, err)
	}
	if first.WaitSeconds != 90 || !first.DueAt.Equal(first.CreatedAt.Add(90*time.Second)) || !slices.Equal(first.Types, []string{"claim_form", "kyc"}) {
		t.Errorf("request = %+v", first)
	}
	c, err := s.Get(ctx, id)
	if err != nil || c.Status != claims.StatusAwaitingDocuments {
		t.Fatalf("status %v, %v", c.Status, err)
	}

	// A retried step finds the stored ask, whatever it is now called with.
	again, created, err := s.RequestDocuments(ctx, id, []string{"discharge_summary"}, time.Hour)
	if err != nil || created || again.ID != first.ID || again.WaitSeconds != 90 {
		t.Fatalf("second ask: %+v created %v, %v", again, created, err)
	}
	got, ok, err := s.DocumentRequest(ctx, id)
	if err != nil || !ok || got.ID != first.ID || !got.DueAt.Equal(first.DueAt) {
		t.Fatalf("stored ask: %+v ok %v, %v", got, ok, err)
	}

	want := []string{"submitted>validating ", "validating>awaiting_documents "}
	if ev := statusEvents(t, pool, id); fmt.Sprint(ev) != fmt.Sprint(want) {
		t.Errorf("status events %q, want %q", ev, want)
	}
	var asked int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE claim_id = $1 AND action = 'documents.requested'`, id).Scan(&asked); err != nil || asked != 1 {
		t.Errorf("documents.requested events: %d, %v", asked, err)
	}

	// The deadline moves it on.
	if c, err := s.MoveStatus(ctx, id, claims.StatusValidating, ""); err != nil || c.Status != claims.StatusValidating {
		t.Fatalf("deadline move: %v, %v", c.Status, err)
	}
}

func TestRequestDocumentsRefusesTypesOutsideTheGatingList(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	s, id := newSubmittedClaim(t, pool)
	if _, err := s.MoveStatus(ctx, id, claims.StatusValidating, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RequestDocuments(ctx, id, []string{"photo_id"}, time.Hour); err == nil {
		t.Fatal("a type outside the gating list was accepted")
	}
	if _, _, err := s.RequestDocuments(ctx, id, nil, time.Hour); err == nil {
		t.Fatal("an empty ask was accepted")
	}
	if c, err := s.Get(ctx, id); err != nil || c.Status != claims.StatusValidating {
		t.Fatalf("a refused ask moved the claim: %v, %v", c.Status, err)
	}
}

func TestMarkDocumentsCompleteIsSetOnce(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	s, id := newSubmittedClaim(t, pool)

	if first, err := s.MarkDocumentsComplete(ctx, id, false); err != nil || !first {
		t.Fatalf("first mark: %v, %v", first, err)
	}
	var at time.Time
	if err := pool.QueryRow(ctx, `SELECT documents_complete_at FROM claims WHERE id = $1`, id).Scan(&at); err != nil {
		t.Fatal(err)
	}
	if again, err := s.MarkDocumentsComplete(ctx, id, true); err != nil || again {
		t.Fatalf("second mark: %v, %v", again, err)
	}
	var at2 time.Time
	if err := pool.QueryRow(ctx, `SELECT documents_complete_at FROM claims WHERE id = $1`, id).Scan(&at2); err != nil || !at2.Equal(at) {
		t.Fatalf("the time moved: %v then %v, %v", at, at2, err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE claim_id = $1 AND action = 'documents.complete'`, id).Scan(&n); err != nil || n != 1 {
		t.Errorf("documents.complete events: %d, %v", n, err)
	}
}

func TestResubmissionMovesAnAwaitingClaimBackToSubmitted(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	s := claims.NewStore(pool)
	principal := newPrincipal()
	res, err := s.Create(ctx, request(principal, "key-"+uuid.NewString(), "body", draft(), (&recorder{}).render))
	if err != nil {
		t.Fatal(err)
	}
	id := res.ClaimID
	acceptFile(t, pool, id, "a", 1)
	first, err := s.Submit(ctx, principal, id)
	if err != nil || first.Status != claims.StatusSubmitted {
		t.Fatalf("submit: %v, %v", first.Status, err)
	}
	for _, to := range []claims.Status{claims.StatusValidating} {
		if _, err := s.MoveStatus(ctx, id, to, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.RequestDocuments(ctx, id, []string{"kyc"}, time.Hour); err != nil {
		t.Fatal(err)
	}

	// Another caller can't resubmit it.
	if _, err := s.Submit(ctx, newPrincipal(), id); !errors.Is(err, claims.ErrNotFound) {
		t.Fatalf("another submitter: %v, want ErrNotFound", err)
	}

	acceptFile(t, pool, id, "b", 1)
	again, err := s.Submit(ctx, principal, id)
	if err != nil || again.Status != claims.StatusSubmitted {
		t.Fatalf("resubmit: %v, %v", again.Status, err)
	}
	if again.SubmittedAt == nil || first.SubmittedAt == nil || !again.SubmittedAt.Equal(*first.SubmittedAt) {
		t.Errorf("submitted_at moved: %v then %v", first.SubmittedAt, again.SubmittedAt)
	}
	var details []byte
	if err := pool.QueryRow(ctx, `
		SELECT details FROM audit_events WHERE claim_id = $1 AND action = 'claim.submitted' ORDER BY seq DESC LIMIT 1`, id).Scan(&details); err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	if err := json.Unmarshal(details, &d); err != nil || d["resubmission"] != "true" {
		t.Errorf("claim.submitted details %s, %v", details, err)
	}
	var signals int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE claim_id = $1 AND kind = 'workflow_signal' AND name = 'submitted'`, id).Scan(&signals); err != nil || signals != 2 {
		t.Errorf("submitted outbox rows: %d, %v", signals, err)
	}
}

func TestSavePartsAddsOnlyForFilesWithNone(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	s, id := newSubmittedClaim(t, pool)
	doc := acceptFile(t, pool, id, "a", 1)
	doc2 := acceptFile(t, pool, id, "b", 1)

	for i, d := range []uuid.UUID{doc, doc2} {
		if _, err := s.SavePages(ctx, id, d, []claims.PageRow{{
			PageNumber: 1, Fingerprint: fmt.Sprintf("%064x", i+1), Text: "p", Spans: json.RawMessage(`[]`)}}); err != nil {
			t.Fatal(err)
		}
	}
	p1, _ := uuid.NewV7()
	p2, _ := uuid.NewV7()
	p3, _ := uuid.NewV7()
	rows := []claims.PartRow{{ID: p1, DocumentID: doc, Type: "hospital_bill", FirstPage: 1, LastPage: 1}}
	if wrote, err := s.SaveParts(ctx, id, rows); err != nil || !wrote {
		t.Fatalf("first: %v, %v", wrote, err)
	}
	// Grouping again with a second file: the first file's parts stay as they were.
	changed := []claims.PartRow{
		{ID: p2, DocumentID: doc, Type: "other", FirstPage: 1, LastPage: 1},
		{ID: p3, DocumentID: doc2, Type: "kyc", FirstPage: 1, LastPage: 1},
	}
	if wrote, err := s.SaveParts(ctx, id, changed); err != nil || !wrote {
		t.Fatalf("second: %v, %v", wrote, err)
	}
	stored, err := s.Parts(ctx, id)
	if err != nil || len(stored) != 2 {
		t.Fatalf("parts: %v, %v", stored, err)
	}
	if stored[0].ID != p1 || stored[0].Type != "hospital_bill" || stored[1].Type != "kyc" {
		t.Errorf("parts = %+v", stored)
	}
}
