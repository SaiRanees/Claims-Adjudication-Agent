package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	evalext "github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/agent"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/api/apigen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/pipeline"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/workflow"
)

// reviewMember is db/seed/dev.sql's member for this test: seeded-surgery-implant-03's policy year,
// sum insured and continuous cover, on a policy of its own, so the ledger entries a decided claim
// writes never touch the seeded scenarios' years (ADR 0024).
var reviewMember = uuid.MustParse("01930000-0000-7000-8000-000000000203")

// The session 5 and 6 acceptance test (docs/plan/week-6.md): uploadScenario's packet goes through
// the API, the relay and the workflow on a replay client to in_review. A reviewer takes the task
// and overrides one line's category; the workflow recomputes version 2 with no model call,
// on a new task, keeping the model's value beside the change. The reviewer approves version 2,
// and the workflow finalizes it: ledger entries, decided, and the audit chain. Every amount is
// compared with the engine run outside the stack on the eval's own draft and classification.
func TestAReviewerDecidesAClaimThroughTheWorkflow(t *testing.T) {
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	replay, err := llm.NewClient(llm.Options{
		Mode: llm.ModeReplay, Cassettes: llm.NewCassetteStore("../../evals/extraction/cassettes"), Config: cfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	historyExporter(t) // an export run refuses a dirty tree before any worker starts
	var evalPDFium *documents.PDFium
	s := newStackWith(t, func(a *uploadAPI, pdfium *documents.PDFium) (workflow.Steps, *workflow.ModelActivities) {
		evalPDFium = pdfium
		store := claims.NewStore(a.pool)
		steps := &pipeline.Pipeline{Store: store, Objects: a.objects, PDFium: pdfium, Config: cfg, AgentMode: pipeline.AgentModeSingle}
		x := &pipeline.Extractor{Store: store, Objects: a.objects, Config: cfg, Model: replay}
		return steps, &workflow.ModelActivities{
			Classifier: &pipeline.Classifier{Store: store, Objects: a.objects, Config: cfg, Model: replay},
			Extractor:  x, Lines: x, Loop: x,
		}
	})
	spec, packet := seededPacket(t, s)
	if got := queryStrings(t, s, `SELECT count(*)::text FROM members WHERE id = $1`, reviewMember); fmt.Sprint(got) != "[1]" {
		const msg = "dev.sql's review member isn't loaded: run go run ./cmd/dev seed"
		if os.Getenv("TEST_S3_REQUIRED") != "" {
			t.Fatal(msg)
		}
		t.Skip(msg)
	}
	want := evalClaim(t, evalPDFium, replay, cfg, pipeline.AgentModeSingle, spec)
	if want.Outcome.Result == nil {
		t.Fatalf("the eval couldn't run the engine on %s", spec.ID)
	}

	claimID := submitThroughAPIFor(t, s, spec, packet, reviewMember)
	waitForReview(t, s.temporal, claimID, 3*time.Minute)

	// Version 1 is the eval's.
	v1 := s.adjudication(t, claimID)
	if v1.Version != 1 || v1.PayablePaise != int64(want.Outcome.Result.Payable) {
		t.Fatalf("version %d pays %d, want version 1 paying the eval's %d", v1.Version, v1.PayablePaise, want.Outcome.Result.Payable)
	}

	// The change: the implant becomes a road ambulance, which C.I.1.1(v) limits to ₹2,000.
	label := lineLabel(t, want, "implants-devices")
	change := review.Change{Label: label, Field: review.FieldCategory, Value: "road-ambulance"}
	wantV2 := withChanges(t, spec.Policy.WordingUIN, want, []review.Change{change})
	if int64(wantV2.Result.Payable) >= v1.PayablePaise {
		t.Fatalf("the change pays %d, not less than version 1's %d: pick a line it moves", wantV2.Result.Payable, v1.PayablePaise)
	}

	reviewer := s.token(t, platform.RoleReviewer, "test-reviewer-"+uuid.NewString())
	task1 := openTask(t, s, claimID, 1)
	lineID := uuid.MustParse(queryStrings(t, s, `SELECT id::text FROM line_items WHERE claim_id = $1 AND label = $2`, claimID, label)[0])
	s.lease(t, reviewer, task1)
	s.decide(t, reviewer, claimID, task1, apigen.ReviewDecisionRequest{
		Outcome: apigen.Override, ReasonCodes: []apigen.DecisionReasonCode{apigen.WrongCategory},
		ClaimVersion: s.claim(t, reviewer, claimID).Version,
		Changes:      &[]apigen.InputChange{{Field: apigen.InputField(change.Field), LineItemID: &lineID, Value: change.Value}},
	})

	// Version 2 is the engine's on the changed input, on a new task, with the model's value kept.
	task2 := openTask(t, s, claimID, 2)
	v2 := s.adjudication(t, claimID)
	if v2.Version != 2 || v2.PayablePaise != int64(wantV2.Result.Payable) {
		t.Errorf("version %d pays %d, want version 2 paying the engine's %d", v2.Version, v2.PayablePaise, wantV2.Result.Payable)
	}
	t.Logf("%s: version 1 pays %d; with %s's category overridden, version 2 pays %d", spec.ID, v1.PayablePaise, label, v2.PayablePaise)
	if got := queryStrings(t, s, `SELECT field || ' ' || coalesce(model_value, 'NULL') || ' -> ' || value FROM input_changes ic
		JOIN review_decisions d ON d.id = ic.decision_id WHERE d.claim_id = $1`, claimID); fmt.Sprint(got) != "[category implants-devices -> road-ambulance]" {
		t.Errorf("the stored change %v, want the category from the model's implants-devices to road-ambulance", got)
	}
	if got := queryStrings(t, s, `SELECT a.version || ' ' || al.category FROM adjudication_lines al
		JOIN adjudications a ON a.id = al.adjudication_id WHERE a.claim_id = $1 AND al.line_item_id = $2 ORDER BY a.version`,
		claimID, lineID); fmt.Sprint(got) != "[1 implants-devices 2 road-ambulance]" {
		t.Errorf("the line's category by version %v, want implants-devices in 1 and road-ambulance in 2", got)
	}

	// The approval of version 2 is paid.
	s.lease(t, reviewer, task2)
	s.decide(t, reviewer, claimID, task2, apigen.ReviewDecisionRequest{
		Outcome: apigen.Approve, ReasonCodes: []apigen.DecisionReasonCode{apigen.Verified},
		ClaimVersion: s.claim(t, reviewer, claimID).Version,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := s.temporal.GetWorkflow(ctx, "claim-"+claimID.String(), "").Get(ctx, nil); err != nil {
		t.Fatalf("the claim's workflow: %v", err)
	}
	if got := queryStrings(t, s, `SELECT status || ' ' || (decided_at IS NOT NULL) FROM claims WHERE id = $1`, claimID); fmt.Sprint(got) != "[decided true]" {
		t.Errorf("the claim is %v, want decided with decided_at", got)
	}
	if got := queryStrings(t, s, `SELECT kind || ' ' || amount_paise || ' ' || a.version FROM ledger_entries l
		JOIN adjudications a ON a.id = l.adjudication_id WHERE l.claim_id = $1 ORDER BY kind`, claimID); fmt.Sprint(got) !=
		fmt.Sprintf("[paid %d 2]", wantV2.Result.Ledger.Paid) {
		t.Errorf("ledger entries %v, want version 2's paid %d alone", got, wantV2.Result.Ledger.Paid)
	}
	counts := map[string]int{}
	for _, a := range queryStrings(t, s, `SELECT action FROM audit_events WHERE claim_id = $1`, claimID) {
		counts[a]++
	}
	for action, n := range map[string]int{
		"review_task.opened": 2, "review_task.leased": 2, "review.decided": 2, "ledger.written": 1, "claim.decided": 1,
	} {
		if counts[action] != n {
			t.Errorf("%d %s events, want %d", counts[action], action, n)
		}
	}
	exportHistory(t, s, claimID, "single-review-"+spec.ID)
}

// lineLabel is the label of the eval draft's first line the classifier put in category.
func lineLabel(t *testing.T, want evalext.ClaimAdjudication, category string) string {
	t.Helper()
	var labels []string
	for _, l := range want.Classification.Lines {
		if string(l.Category) == category {
			labels = append(labels, l.Label)
		}
	}
	if len(labels) == 0 {
		t.Fatalf("no line in %s", category)
	}
	return labels[0]
}

// withChanges is the engine and routing on the eval's draft and classification with the changes,
// as the eval runs them (evals/extraction's AdjudicateMode), on the truth's pack and cover.
func withChanges(t *testing.T, uin string, want evalext.ClaimAdjudication, changes []review.Change) agent.Outcome {
	t.Helper()
	ix, err := policy.ForWording(uin)
	if err != nil {
		t.Fatal(err)
	}
	rcfg, err := review.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	pd := want.Draft
	var missing []string
	for _, m := range jobs.Missing(jobs.Checklist(jobs.PartTypes(pd.Input.Parts), pd.Context)) {
		missing = append(missing, string(m))
	}
	o, err := agent.Adjudicate(want.Pack, want.Cover, ix, rcfg, agent.Claim{
		ClaimedPaise: pd.Input.Claim.ClaimedPaise, Draft: pd.Draft, Classification: want.Classification,
		Source: review.SourceSingle, MissingDocuments: missing,
		PagesInstructionText: slices.Contains(want.Outcome.Reasons, "instruction_text"),
		Changes:              changes,
	})
	if err != nil {
		t.Fatal(err)
	}
	if o.Result == nil {
		t.Fatalf("the engine couldn't run with %v: %v", changes, o.NotComputable)
	}
	return o
}

// openTask waits for the claim's undecided task on the given adjudication version.
func openTask(t *testing.T, s *stack, claimID uuid.UUID, version int) uuid.UUID {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for {
		got := queryStrings(t, s, `SELECT t.id::text FROM review_tasks t JOIN adjudications a ON a.id = t.adjudication_id
			WHERE t.claim_id = $1 AND a.version = $2 AND t.decided_at IS NULL`, claimID, version)
		if len(got) == 1 {
			return uuid.MustParse(got[0])
		}
		if time.Now().After(deadline) {
			t.Fatalf("no open task on version %d after a minute (%v)", version, got)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (s *stack) adjudication(t *testing.T, claimID uuid.UUID) apigen.Adjudication {
	t.Helper()
	tok := s.token(t, platform.RoleReviewer, "test-reader-"+uuid.NewString())
	rec := do(s.h, call{method: http.MethodGet, path: "/v1/claims/" + claimID.String() + "/adjudication", auth: "Bearer " + tok})
	if rec.Code != http.StatusOK {
		t.Fatalf("reading the adjudication: %d %s", rec.Code, rec.Body)
	}
	return decode[apigen.Adjudication](t, rec)
}

func (s *stack) lease(t *testing.T, tok string, taskID uuid.UUID) {
	t.Helper()
	rec := do(s.h, call{method: http.MethodPost, path: "/v1/review-tasks/" + taskID.String() + "/claim", auth: "Bearer " + tok})
	if rec.Code != http.StatusOK {
		t.Fatalf("taking task %s: %d %s", taskID, rec.Code, rec.Body)
	}
}

// decide records the decision on a task the caller holds, and delivers the claim's outbox.
func (s *stack) decide(t *testing.T, tok string, claimID, taskID uuid.UUID, body apigen.ReviewDecisionRequest) {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	rec := do(s.h, call{method: http.MethodPost, path: "/v1/review-tasks/" + taskID.String() + "/decision",
		auth: "Bearer " + tok, body: string(b)})
	if rec.Code != http.StatusOK {
		t.Fatalf("deciding task %s: %d %s", taskID, rec.Code, strings.TrimSpace(rec.Body.String()))
	}
	if v := decode[apigen.ReviewTask](t, rec); v.Status != apigen.ReviewTaskStatusDecided {
		t.Fatalf("task %s is %s after the decision", taskID, v.Status)
	}
	s.deliver(t, claimID) // the reviewDecided signal, as the relay would
}
