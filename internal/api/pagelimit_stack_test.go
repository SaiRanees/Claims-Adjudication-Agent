package api_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/api"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/api/apigen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents/fixtures"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
)

// The 300-page limit (docs/plan/week-4.md, session 5): submit adds up the accepted files' pages
// under the claim's lock and refuses a packet of more. The limit is about the day's model quota,
// not about any one file, which can hold up to 500 pages.

// acceptPages marks an uploaded file accepted with n pages, as the worker's check would.
func acceptPages(t *testing.T, pool *pgxpool.Pool, documentID uuid.UUID, pages int) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `
		UPDATE documents SET status = 'accepted', checked_at = now(), page_count = $2, pdf_sha256 = sha256('x')
		WHERE id = $1`, documentID, pages); err != nil {
		t.Fatal(err)
	}
}

// The boundary, with the files accepted directly: 300 pages in all submit, 301 are refused with
// the claim left a draft and nothing queued for its workflow.
func TestSubmitPageLimit(t *testing.T) {
	a := newUploadAPI(t, api.NewRateLimiter(1000, time.Millisecond, time.Now))
	alice := a.token(t, platform.RoleSubmitter, "test-"+uuid.NewString())
	tests := []struct {
		name  string
		pages []int
		ok    bool
	}{
		{"300 pages in one file", []int{300}, true},
		{"300 pages in two files", []int{150, 150}, true},
		{"301 pages in one file", []int{301}, false},
		{"301 pages in two files", []int{150, 151}, false},
		{"301 pages in three files", []int{100, 100, 101}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			claimID := a.newClaim(t, alice)
			for i, n := range tt.pages {
				file := synthetic(fmt.Sprintf("%s, file %d", tt.name, i))
				up := a.registerNew(t, alice, claimID, pdf(t, fmt.Sprintf("file-%d.pdf", i), file))
				if code := putFile(t, up.Upload, file); code != http.StatusOK {
					t.Fatalf("uploading: %d", code)
				}
				a.completeAs(t, alice, claimID, up.Document.ID, apigen.DocumentStatusUploaded, "")
				acceptPages(t, a.pool, up.Document.ID, n)
			}
			rec := submitClaim(a.h, alice, claimID)
			status, signals := claimState(t, a.pool, claimID)
			if tt.ok {
				if rec.Code != http.StatusAccepted || status != "submitted" || signals != 1 {
					t.Fatalf("submit: %d, status %s, %d submitted signals; body %s", rec.Code, status, signals, rec.Body)
				}
				return
			}
			problemOf(t, rec, http.StatusConflict, "too_many_pages")
			if status != "draft" || signals != 0 {
				t.Errorf("a refused claim is %s with %d submitted signals, want draft with none", status, signals)
			}
		})
	}
}

// claimState reads a claim's status and how many submitted signals its outbox holds.
func claimState(t *testing.T, pool *pgxpool.Pool, claimID uuid.UUID) (status string, signals int) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), `
		SELECT c.status, (SELECT count(*) FROM outbox WHERE claim_id = c.id AND name = $2)
		FROM claims c WHERE c.id = $1`, claimID, claims.SignalSubmitted).Scan(&status, &signals); err != nil {
		t.Fatal(err)
	}
	return status, signals
}

// A real 301-page PDF, through the worker's check, is accepted as a file and refused as a packet.
func TestA301PagePacketIsRefused(t *testing.T) {
	s := newStack(t)
	alice := s.token(t, platform.RoleSubmitter, "test-"+uuid.NewString())
	claimID := s.newClaim(t, alice)
	s.deliver(t, claimID) // starts claim-<id>
	t.Cleanup(func() {
		// The workflow waits for a submission that never comes; end it so it doesn't linger.
		_ = s.temporal.TerminateWorkflow(context.Background(), "claim-"+claimID.String(), "", "the test is over")
	})

	up := s.upload(t, alice, claimID, "big.pdf", "application/pdf", fixtures.TextPDF(301))
	s.deliver(t, claimID) // the documentUploaded signal
	byID := waitForChecks(t, s, alice, claimID, 1)
	d := byID[up.Document.ID]
	if d.Status != apigen.DocumentStatusAccepted || d.PageCount == nil || *d.PageCount != 301 {
		t.Fatalf("the file is %s with %v pages, want accepted with 301", d.Status, d.PageCount)
	}

	problemOf(t, submitClaim(s.h, alice, claimID), http.StatusConflict, "too_many_pages")
	if c := s.claim(t, alice, claimID); c.Status != apigen.ClaimStatusDraft || c.SubmittedAt != nil {
		t.Fatalf("the refused claim is %s, submittedAt %v", c.Status, c.SubmittedAt)
	}
}
