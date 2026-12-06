package api_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/api/apigen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
)

// stackDocumentsWait is the wait for requested documents that the stack tests give the pipeline
// (DOCUMENTS_WAIT, ADR 0025). A packet that lacks something on the gating list waits this long
// and then goes on to routing with incomplete_packet, as it did before the ask existed; the
// default of 15 days would stop every such test.
const stackDocumentsWait = 5 * time.Second

// documentsScenario is the packet the ask's acceptance tests use: it prints a claim form, KYC and
// every other document of the gating list, so a withheld claim form is the only thing missing.
const documentsScenario = "seeded-medical-09"

// claimFormFile is the types that make up seeded-medical-09's claim-form.pdf: the claim form with the
// ID, KYC and bank details printed behind it. Withholding them holds that whole file back.
var claimFormFile = []datagen.DocumentType{datagen.DocClaimForm, datagen.DocPhotoID, datagen.DocKYC, datagen.DocBankDetails}

// The session 2 acceptance tests (docs/plan/week-7.md, ADR 0025): a packet missing a whole file
// goes through the API, the relay and the workflow on a replay client. The claim is asked for it
// and waits in awaiting_documents; its submitter sends the file and submits again, and the claim
// reaches in_review with the eval's own adjudication, with no second ask and no model request
// asked twice.
func TestAClaimMissingAFileIsAskedForItAndResubmitted(t *testing.T) {
	s, spec, packet, want := reviewStackFor(t, 3*time.Minute, documentsScenario)
	cover := newFreshCover(t, spec)
	held := claimFormFile
	files := packet.FilesOfTypes(held...)
	if len(files) != 1 {
		t.Fatalf("%s has %d files made of only %v, want 1", spec.ID, len(files), held)
	}

	claimID := submitThroughAPIWith(t, s, spec, packet, cover.Member, held)
	waitForClaimStatus(t, s, claimID, "awaiting_documents", 2*time.Minute)

	// The ask: the page types the gating list found missing, a due time, and one audit event.
	if got := queryStrings(t, s, `SELECT array_to_string(types, ',') || ' ' || wait_seconds FROM document_requests WHERE claim_id = $1`, claimID); fmt.Sprint(got) != "[claim_form 180]" {
		t.Errorf("the request %v, want claim_form with a wait of 180 seconds", got)
	}
	submitter := queryStrings(t, s, `SELECT created_by FROM claims WHERE id = $1`, claimID)[0]
	tok := s.token(t, platform.RoleSubmitter, submitter)
	view := s.claim(t, tok, claimID)
	if view.Status != apigen.ClaimStatusAwaitingDocuments || view.DocumentRequest == nil ||
		len(view.DocumentRequest.Types) != 1 || view.DocumentRequest.Types[0] != apigen.ClaimForm ||
		!view.DocumentRequest.DueAt.After(view.DocumentRequest.RequestedAt) {
		t.Fatalf("the claim as its submitter sees it: %+v", view)
	}
	if got := queryStrings(t, s, `SELECT (documents_complete_at IS NULL)::text FROM claims WHERE id = $1`, claimID); fmt.Sprint(got) != "[true]" {
		t.Errorf("documents_complete_at is set while a document is missing: %v", got)
	}

	// Another submitter can't answer the ask.
	other := s.token(t, platform.RoleSubmitter, "test-other-"+uuid.NewString())
	problemOf(t, submitClaim(s.h, other, claimID), 404, "not_found")

	// The submitter sends the file and submits again; the relay delivers the signals meanwhile.
	srv := httptest.NewServer(s.h)
	t.Cleanup(srv.Close)
	stop := s.deliverUntilStopped(claimID)
	up := &datagen.Uploader{BaseURL: srv.URL, Token: tok, HTTP: srv.Client(), PollEvery: 100 * time.Millisecond, CheckTimeout: 3 * time.Minute}
	res, err := up.Resubmit(context.Background(), claimID, files)
	if err != nil {
		stop()
		t.Fatalf("resubmitting: %v", err)
	}
	if res.Status != apigen.ClaimStatusSubmitted {
		t.Errorf("the claim is %s after resubmitting, want submitted", res.Status)
	}
	waitForReview(t, s.temporal, claimID, 3*time.Minute)
	stop()

	v1 := s.adjudication(t, claimID)
	if v1.Version != 1 || v1.PayablePaise != int64(want.Outcome.Result.Payable) {
		t.Errorf("version %d pays %d, want version 1 paying the eval's %d", v1.Version, v1.PayablePaise, want.Outcome.Result.Payable)
	}
	if !slices.Equal(v1.ReasonCodes, reasonStrings(want.Outcome.Reasons)) {
		t.Errorf("reasons %v, want the eval's %v", v1.ReasonCodes, want.Outcome.Reasons)
	}

	// One ask, one resubmission, the status chain of ADR 0025, and the documents marked complete
	// only once the claim form arrived.
	if got := queryStrings(t, s, `SELECT (details->>'from') || '>' || (details->>'to') FROM audit_events
		WHERE claim_id = $1 AND action = 'claim.status_changed' ORDER BY seq`, claimID); fmt.Sprint(got) !=
		"[submitted>validating validating>awaiting_documents submitted>validating validating>extracting extracting>adjudicating adjudicating>in_review]" {
		t.Errorf("status changes %v", got)
	}
	counts := map[string]int{}
	for _, a := range queryStrings(t, s, `SELECT action FROM audit_events WHERE claim_id = $1`, claimID) {
		counts[a]++
	}
	for action, n := range map[string]int{"documents.requested": 1, "documents.complete": 1, "claim.submitted": 2} {
		if counts[action] != n {
			t.Errorf("%d %s events, want %d", counts[action], action, n)
		}
	}
	if got := queryStrings(t, s, `SELECT details->>'afterResubmission' FROM audit_events WHERE claim_id = $1 AND action = 'documents.complete'`, claimID); fmt.Sprint(got) != "[true]" {
		t.Errorf("documents.complete %v, want after a resubmission", got)
	}
	if got := queryStrings(t, s, `SELECT (documents_complete_at IS NOT NULL)::text || ' ' || (documents_complete_at >= submitted_at)::text FROM claims WHERE id = $1`, claimID); fmt.Sprint(got) != "[true true]" {
		t.Errorf("documents_complete_at %v, want set, and not before the first submission", got)
	}
	approveVersionOne(t, s, claimID, v1.PayablePaise)
	exportHistory(t, s, claimID, "single-missing-documents-resubmitted-"+spec.ID)
}

// A claim whose submitter never answers goes on at the deadline: the claim is asked once, waits
// its wait, and reaches in_review with incomplete_packet, nothing closed or rejected, and its
// documents never marked complete.
func TestAClaimNeverAnsweredGoesOnAtTheDeadline(t *testing.T) {
	s, spec, packet, want := reviewStackFor(t, 10*time.Second, documentsScenario)
	cover := newFreshCover(t, spec)
	held := claimFormFile

	claimID := submitThroughAPIWith(t, s, spec, packet, cover.Member, held)
	stop := s.deliverUntilStopped(claimID)
	defer stop()
	waitForReview(t, s.temporal, claimID, 3*time.Minute)

	v1 := s.adjudication(t, claimID)
	if v1.Version != 1 || !slices.Contains(v1.ReasonCodes, "incomplete_packet") {
		t.Errorf("version %d with reasons %v, want version 1 with incomplete_packet", v1.Version, v1.ReasonCodes)
	}
	if v1.PayablePaise != int64(want.Outcome.Result.Payable) {
		t.Logf("the claim form is not read for money: version 1 pays %d, the eval's full packet %d", v1.PayablePaise, want.Outcome.Result.Payable)
	}
	if got := queryStrings(t, s, `SELECT (details->>'from') || '>' || (details->>'to') FROM audit_events
		WHERE claim_id = $1 AND action = 'claim.status_changed' ORDER BY seq`, claimID); fmt.Sprint(got) !=
		"[submitted>validating validating>awaiting_documents awaiting_documents>validating validating>extracting extracting>adjudicating adjudicating>in_review]" {
		t.Errorf("status changes %v", got)
	}
	if got := queryStrings(t, s, `SELECT count(*)::text FROM audit_events WHERE claim_id = $1 AND action IN ('documents.complete', 'claim.submitted')`, claimID); fmt.Sprint(got) != "[1]" {
		t.Errorf("%v documents.complete or resubmission events, want only the first claim.submitted", got)
	}
	if got := queryStrings(t, s, `SELECT (documents_complete_at IS NULL)::text FROM claims WHERE id = $1`, claimID); fmt.Sprint(got) != "[true]" {
		t.Errorf("documents_complete_at is set though the claim form never came: %v", got)
	}
	approveVersionOne(t, s, claimID, v1.PayablePaise)
	exportHistory(t, s, claimID, "single-missing-documents-deadline-"+spec.ID)
}

// waitForClaimStatus polls the claim's status until it is the one given.
func waitForClaimStatus(t *testing.T, s *stack, claimID uuid.UUID, status string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		got := queryStrings(t, s, `SELECT status FROM claims WHERE id = $1`, claimID)
		if len(got) == 1 && got[0] == status {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the claim is %v after %v, want %s", got, timeout, status)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// deliverUntilStopped delivers the claim's outbox as the relay would, until the returned stop is
// called.
func (s *stack) deliverUntilStopped(claimID uuid.UUID) (stop func()) {
	done := make(chan struct{})
	var wg sync.WaitGroup
	var once sync.Once
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			_ = s.deliverOnce(context.Background(), claimID)
			select {
			case <-done:
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}()
	return func() { once.Do(func() { close(done); wg.Wait() }) }
}

func reasonStrings(rs []string) []string {
	out := slices.Clone(rs)
	slices.Sort(out)
	return out
}

// approveVersionOne has a reviewer take the claim's first task and approve it, so the workflow
// finalizes the claim and completes (ADR 0024): only a completed workflow's history can be
// exported (ADR 0023). It checks the claim is decided with its payable paid.
func approveVersionOne(t *testing.T, s *stack, claimID uuid.UUID, paid int64) {
	t.Helper()
	reviewer := s.token(t, platform.RoleReviewer, "test-reviewer-"+uuid.NewString())
	task := openTask(t, s, claimID, 1)
	s.lease(t, reviewer, task)
	s.decide(t, reviewer, claimID, task, apigen.ReviewDecisionRequest{
		Outcome: apigen.Approve, ReasonCodes: []apigen.DecisionReasonCode{apigen.Verified},
		ClaimVersion: s.claim(t, reviewer, claimID).Version,
	})
	waitForDecided(t, s, claimID, 1, paid)
}
