package claims_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
)

// newSubmittedClaim creates a claim and moves it to submitted, as Submit would.
func newSubmittedClaim(t *testing.T, pool *pgxpool.Pool) (*claims.Store, uuid.UUID) {
	t.Helper()
	s := claims.NewStore(pool)
	rec := &recorder{}
	res, err := s.Create(context.Background(), request(newPrincipal(), "key-"+uuid.NewString(), "body", draft(), rec.render))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(),
		`UPDATE claims SET status = 'submitted', submitted_at = now() WHERE id = $1`, res.ClaimID); err != nil {
		t.Fatal(err)
	}
	return s, res.ClaimID
}

// acceptFile adds an accepted file to the claim, as the worker's check would leave it, and
// returns its ID.
func acceptFile(t *testing.T, pool *pgxpool.Pool, claimID uuid.UUID, content string, pages int) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	id, err := uuid.NewV7()
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(content))
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO documents (id, claim_id, file_name, content_type, size_bytes, sha256, object_key)
		  VALUES ($1, $2, 'bill.pdf', 'application/pdf', 10, $3, $4)`, []any{id, claimID, sum[:], "quarantine/" + id.String()}},
		{`UPDATE documents SET status = 'uploaded', uploaded_at = now() WHERE id = $1`, []any{id}},
		{`UPDATE documents SET status = 'accepted', checked_at = now(), page_count = $2, pdf_sha256 = $3 WHERE id = $1`,
			[]any{id, pages, sum[:]}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("%.40s: %v", q.sql, err)
		}
	}
	return id
}

// statusEvents lists the claim's status-change audit events as "from>to reason".
func statusEvents(t *testing.T, pool *pgxpool.Pool, claimID uuid.UUID) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT (details->>'from') || '>' || (details->>'to') || ' ' || coalesce(details->>'reason', '')
		FROM audit_events WHERE claim_id = $1 AND action = 'claim.status_changed' ORDER BY seq`, claimID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func TestMoveStatusRecordsEachMoveOnce(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	s, id := newSubmittedClaim(t, pool)

	for range 2 { // the second is a retried step: it changes and records nothing
		c, err := s.MoveStatus(ctx, id, claims.StatusValidating, "")
		if err != nil || c.Status != claims.StatusValidating {
			t.Fatalf("to validating: %v, %v", c.Status, err)
		}
	}
	for range 2 {
		if c, err := s.MoveStatus(ctx, id, claims.StatusFailed, claims.FailedStalled); err != nil || c.Status != claims.StatusFailed {
			t.Fatalf("to failed: %v, %v", c.Status, err)
		}
	}
	// Failed is final here: nothing moves a failed claim back.
	if _, err := s.MoveStatus(ctx, id, claims.StatusValidating, ""); !errors.Is(err, claims.ErrBadTransition) {
		t.Errorf("failed to validating: %v, want ErrBadTransition", err)
	}
	got := statusEvents(t, pool, id)
	want := []string{"submitted>validating ", "validating>failed stalled"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("status events %q, want %q", got, want)
	}
}

func TestMoveStatusRefusesADraftAndAMissingClaim(t *testing.T) {
	pool := connect(t)
	s := claims.NewStore(pool)
	res, err := s.Create(context.Background(), request(newPrincipal(), "key-"+uuid.NewString(), "body", draft(), (&recorder{}).render))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.MoveStatus(context.Background(), res.ClaimID, claims.StatusValidating, ""); !errors.Is(err, claims.ErrBadTransition) {
		t.Errorf("draft to validating: %v, want ErrBadTransition", err)
	}
	if _, err := s.MoveStatus(context.Background(), uuid.New(), claims.StatusValidating, ""); !errors.Is(err, claims.ErrNotFound) {
		t.Errorf("no such claim: %v, want ErrNotFound", err)
	}
}

func TestSavePagesAndPartsWriteOnce(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	s, id := newSubmittedClaim(t, pool)
	doc := acceptFile(t, pool, id, "a", 2)

	pages := []claims.PageRow{
		{PageNumber: 1, Fingerprint: fmt.Sprintf("%064x", 1), HasTextLayer: true, Text: "page one", Spans: json.RawMessage(`[]`)},
		{PageNumber: 2, Fingerprint: fmt.Sprintf("%064x", 2), HasTextLayer: true, Text: "page two", Spans: json.RawMessage(`[]`)},
	}
	if wrote, err := s.SavePages(ctx, id, doc, pages); err != nil || !wrote {
		t.Fatalf("first save: wrote %v, %v", wrote, err)
	}
	if wrote, err := s.SavePages(ctx, id, doc, pages); err != nil || wrote {
		t.Fatalf("second save: wrote %v, %v; want nothing written", wrote, err)
	}
	got, err := s.Pages(ctx, id, doc)
	if err != nil || len(got) != 2 || got[1].Text != "page two" {
		t.Fatalf("pages: %v, %v", got, err)
	}

	// A second file whose first page repeats the first file's.
	doc2 := acceptFile(t, pool, id, "b", 1)
	rep := 1
	if _, err := s.SavePages(ctx, id, doc2, []claims.PageRow{{
		PageNumber: 1, Fingerprint: fmt.Sprintf("%064x", 1), Spans: json.RawMessage(`[]`),
		RepeatsDocumentID: &doc, RepeatsPage: &rep,
	}}); err != nil {
		t.Fatal(err)
	}
	before, err := s.EarlierPageFingerprints(ctx, id, doc2)
	if err != nil || len(before) != 2 || before[0].DocumentID != doc || before[1].PageNumber != 2 {
		t.Fatalf("pages before the second file: %v, %v", before, err)
	}
	if none, err := s.EarlierPageFingerprints(ctx, id, doc); err != nil || len(none) != 0 {
		t.Fatalf("pages before the first file: %v, %v", none, err)
	}

	pid1, _ := uuid.NewV7()
	pid2, _ := uuid.NewV7()
	num := "B-1"
	parts := []claims.PartRow{
		{ID: pid1, DocumentID: doc, Type: "hospital_bill", FirstPage: 1, LastPage: 2, DocumentNumber: &num},
		{ID: pid2, DocumentID: doc2, Type: "other", FirstPage: 1, LastPage: 1, Relabelled: []int32{1}},
	}
	if wrote, err := s.SaveParts(ctx, id, parts); err != nil || !wrote {
		t.Fatalf("first parts: wrote %v, %v", wrote, err)
	}
	if wrote, err := s.SaveParts(ctx, id, parts); err != nil || wrote {
		t.Fatalf("second parts: wrote %v, %v; want nothing written", wrote, err)
	}
	stored, err := s.Parts(ctx, id)
	if err != nil || len(stored) != 2 || stored[0].ID != pid1 || stored[1].Type != "other" {
		t.Fatalf("parts: %v, %v", stored, err)
	}
}

func TestSaveExtractionIsIdempotentOnTheRequestHash(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	s, id := newSubmittedClaim(t, pool)
	doc := acceptFile(t, pool, id, "c", 1)
	if _, err := s.SavePages(ctx, id, doc, []claims.PageRow{
		{PageNumber: 1, Fingerprint: fmt.Sprintf("%064x", 7), Spans: json.RawMessage(`[]`)}}); err != nil {
		t.Fatal(err)
	}
	key := claims.ModelCallKey{ClaimID: id, Step: "page_classification", RequestHash: sha256.Sum256([]byte("r")),
		Provider: "gemini", Model: "m", PromptHash: sha256.Sum256([]byte("p"))}
	call, disp, err := s.ClaimModelCall(ctx, key, time.Minute)
	if err != nil || disp != claims.CallOwned {
		t.Fatalf("claim: %v, %v", disp, err)
	}
	if _, _, err := s.CompleteModelCall(ctx, id, call.ID, claims.ModelCallDone{ResponseKey: "k"}); err != nil {
		t.Fatal(err)
	}
	row := claims.ExtractionRow{
		ClaimID: id, DocumentID: doc, Job: "page_classification", SchemaVersion: "page_classification.v1",
		RequestHash: key.RequestHash, ModelCallID: call.ID, FirstPage: 1, LastPage: 1,
		Output: json.RawMessage(`{"page_type":"other"}`), Checks: json.RawMessage(`{"decoded":true}`),
	}
	if added, err := s.SaveExtraction(ctx, row); err != nil || !added {
		t.Fatalf("first: added %v, %v", added, err)
	}
	if added, err := s.SaveExtraction(ctx, row); err != nil || added {
		t.Fatalf("second: added %v, %v; want the same answer left alone", added, err)
	}
	got, err := s.Extractions(ctx, id, doc, "page_classification")
	if err != nil || len(got) != 1 || got[0].RequestHash != key.RequestHash {
		t.Fatalf("extractions: %+v, %v", got, err)
	}
}

func TestModelCallStates(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	s, id := newSubmittedClaim(t, pool)
	key := claims.ModelCallKey{ClaimID: id, Step: "page_classification", RequestHash: sha256.Sum256([]byte("one")),
		Provider: "gemini", Model: "m", PromptHash: sha256.Sum256([]byte("p"))}

	// A new request: this attempt owns the call.
	call, disp, err := s.ClaimModelCall(ctx, key, time.Hour)
	if err != nil || disp != claims.CallOwned || call.Attempts != 1 || call.Status != claims.CallStarted {
		t.Fatalf("first claim: %+v, %v, %v", call, disp, err)
	}
	// Another attempt a moment later: the call may still be running.
	if _, _, err := s.ClaimModelCall(ctx, key, time.Hour); !errors.Is(err, claims.ErrCallInFlight) {
		t.Fatalf("a fresh started call: %v, want ErrCallInFlight", err)
	}
	// A call the owner released is taken over at once, with attempts raised.
	if err := s.ReleaseModelCall(ctx, call.ID, call.Attempts, "rate_limited"); err != nil {
		t.Fatal(err)
	}
	call, disp, err = s.ClaimModelCall(ctx, key, time.Hour)
	if err != nil || disp != claims.CallOwned || call.Attempts != 2 {
		t.Fatalf("after a release: %+v, %v, %v", call, disp, err)
	}
	// A releaser that was taken over leaves the new owner's row alone.
	if err := s.ReleaseModelCall(ctx, call.ID, 1, "late"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ClaimModelCall(ctx, key, time.Hour); !errors.Is(err, claims.ErrCallInFlight) {
		t.Fatalf("after a stale release: %v, want ErrCallInFlight", err)
	}
	// A started call older than the stale interval is taken over.
	call, disp, err = s.ClaimModelCall(ctx, key, 0)
	if err != nil || disp != claims.CallOwned || call.Attempts != 3 {
		t.Fatalf("a stale call: %+v, %v, %v", call, disp, err)
	}
	// Completing records the response; a second attempt's completion loses.
	done, won, err := s.CompleteModelCall(ctx, id, call.ID, claims.ModelCallDone{ResponseKey: "first", InputTokens: 10, OutputTokens: 5})
	if err != nil || !won || done.Status != claims.CallSucceeded {
		t.Fatalf("complete: %+v, %v, %v", done, won, err)
	}
	other, won, err := s.CompleteModelCall(ctx, id, call.ID, claims.ModelCallDone{ResponseKey: "second"})
	if err != nil || won || other.ResponseKey == nil || *other.ResponseKey != "first" {
		t.Fatalf("a second completion: %+v, %v, %v", other, won, err)
	}
	// And now every attempt reuses the stored response.
	stored, disp, err := s.ClaimModelCall(ctx, key, 0)
	if err != nil || disp != claims.CallStored || *stored.ResponseKey != "first" {
		t.Fatalf("after success: %+v, %v, %v", stored, disp, err)
	}
	// A completed call is never released.
	if err := s.ReleaseModelCall(ctx, call.ID, call.Attempts, "late"); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM model_calls WHERE id = $1`, call.ID).Scan(&status); err != nil || status != "succeeded" {
		t.Fatalf("status %q, %v; want succeeded", status, err)
	}
}
