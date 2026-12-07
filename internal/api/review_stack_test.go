package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	evalext "github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/agent"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/api/apigen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/pipeline"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules/money"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/workflow"
)

// The session 5 and 6 acceptance test (docs/plan/week-6.md): uploadScenario's packet goes through
// the API, the relay and the workflow on a replay client to in_review. A reviewer takes the task
// and overrides one line's category; the workflow recomputes version 2 with no model call,
// on a new task, keeping the model's value beside the change. The reviewer approves version 2,
// and the workflow finalizes it: ledger entries, decided, and the audit chain. Every amount is
// compared with the engine run outside the stack on the eval's own draft and classification.
// The claim's member has a policy year of the run's own (freshCover), so the ledger entries
// never spend a seeded year and never pile up across runs.
func TestAReviewerDecidesAClaimThroughTheWorkflow(t *testing.T) {
	s, spec, packet, want := reviewStack(t)
	cover := newFreshCover(t, spec)

	claimID := submitThroughAPIFor(t, s, spec, packet, cover.Member)
	waitForReview(t, s.temporal, claimID, 3*time.Minute)

	// Version 1 is the eval's.
	v1 := s.adjudication(t, claimID)
	if v1.Version != 1 || v1.PayablePaise != int64(want.Outcome.Result.Payable) {
		t.Fatalf("version %d pays %d, want version 1 paying the eval's %d", v1.Version, v1.PayablePaise, want.Outcome.Result.Payable)
	}

	// The change: the implant becomes a road ambulance, which C.I.1.1(v) limits to ₹2,000.
	label := lineLabel(t, want, "implants-devices")
	change := review.Change{Label: label, Field: review.FieldCategory, Value: "road-ambulance"}
	wantV2 := withChanges(t, spec.Policy.WordingUIN, want, want.Cover, []review.Change{change})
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
	waitForDecided(t, s, claimID, 2, int64(wantV2.Result.Ledger.Paid))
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

// TestABalanceChangedClaimGoesBackToAPerson takes the workflow through finalize's
// balance_changed branch (ADR 0024) the way TestFinalizeTwoClaimsOnOneYear does in the store: two
// claims on one policy year, both adjudicated against the same cover, the second finalized after
// the first has paid. The year's earlier use (an opening entry) leaves room for one claim's
// payable and a half, so each claim's version 1 is the eval's figure, and once the first is paid
// the cover binds on the second. Its finalize writes version 2 routed with balance_changed on a
// new task and pays nothing; its approval pays version 2, the engine's figure on the cover left.
// The second claim's history is the branch's (ADR 0023).
func TestABalanceChangedClaimGoesBackToAPerson(t *testing.T) {
	s, spec, packet, want := reviewStack(t)
	cover := newFreshCover(t, spec)
	payable := int64(want.Outcome.Result.Payable)
	if want.Cover.PaidThisYear != 0 {
		t.Fatalf("%s already has earlier use; the opening entry below assumes none", spec.ID)
	}
	opening := cover.Cover - payable - payable/2
	cover.open(t, "paid", opening)

	first := submitThroughAPIFor(t, s, spec, packet, cover.Member)
	second := submitThroughAPIFor(t, s, spec, packet, cover.Member)
	for _, id := range []uuid.UUID{first, second} {
		waitForReview(t, s.temporal, id, 3*time.Minute)
		if v1 := s.adjudication(t, id); v1.Version != 1 || v1.PayablePaise != payable {
			t.Fatalf("claim %s's version %d pays %d, want version 1 paying the eval's %d: the opening entry bound early",
				id, v1.Version, v1.PayablePaise, payable)
		}
	}

	reviewer := s.token(t, platform.RoleReviewer, "test-reviewer-"+uuid.NewString())
	approve := func(claimID, taskID uuid.UUID) {
		s.lease(t, reviewer, taskID)
		s.decide(t, reviewer, claimID, taskID, apigen.ReviewDecisionRequest{
			Outcome: apigen.Approve, ReasonCodes: []apigen.DecisionReasonCode{apigen.Verified},
			ClaimVersion: s.claim(t, reviewer, claimID).Version,
		})
	}
	approve(first, openTask(t, s, first, 1))
	waitForDecided(t, s, first, 1, payable)

	// The second's finalize sees the first's entry: the cover left no longer holds version 1.
	approve(second, openTask(t, s, second, 1))
	task2 := openTask(t, s, second, 2)
	spent := want.Cover
	spent.PaidThisYear = money.Paise(opening + payable)
	wantV2 := withChanges(t, spec.Policy.WordingUIN, want, spent, nil)
	v2 := s.adjudication(t, second)
	if v2.Version != 2 || v2.PayablePaise != int64(wantV2.Result.Payable) || v2.PayablePaise >= payable {
		t.Errorf("version %d pays %d, want version 2 paying the engine's %d on the cover left, under version 1's %d",
			v2.Version, v2.PayablePaise, wantV2.Result.Payable, payable)
	}
	if !slices.Contains(v2.ReasonCodes, "balance_changed") {
		t.Errorf("version 2's reasons %v, want balance_changed among them", v2.ReasonCodes)
	}
	if got := queryStrings(t, s, `SELECT status || ' ' || coalesce((SELECT sum(amount_paise) FROM ledger_entries WHERE claim_id = c.id), 0)
		FROM claims c WHERE c.id = $1`, second); fmt.Sprint(got) != "[in_review 0]" {
		t.Errorf("after balance_changed the second claim is %v, want in_review with nothing in the ledger", got)
	}
	t.Logf("%s: each claim's version 1 pays %d; after the first is paid, the second's version 2 pays %d with %v",
		spec.ID, payable, v2.PayablePaise, v2.ReasonCodes)

	approve(second, task2)
	waitForDecided(t, s, second, 2, int64(wantV2.Result.Ledger.Paid))
	exportHistory(t, s, second, "single-balance-changed-"+spec.ID)
}

// reviewStack is the review tests' stack: the real workflow on its own task queue, with the
// pipeline in single mode and the model queue answered from the eval's cassettes, and
// uploadScenario's spec, packet and eval adjudication. An export run refuses a dirty tree here,
// before any worker starts.
func reviewStack(t *testing.T) (*stack, datagen.Spec, datagen.Packet, evalext.ClaimAdjudication) {
	t.Helper()
	return reviewStackWait(t, stackDocumentsWait)
}

// reviewStackWait is reviewStack with the pipeline's wait for requested documents set (ADR 0025).
func reviewStackWait(t *testing.T, wait time.Duration) (*stack, datagen.Spec, datagen.Packet, evalext.ClaimAdjudication) {
	t.Helper()
	return reviewStackFor(t, wait, uploadScenario)
}

// reviewStackFor is reviewStackWait for the named scenario.
func reviewStackFor(t *testing.T, wait time.Duration, scenario string) (*stack, datagen.Spec, datagen.Packet, evalext.ClaimAdjudication) {
	t.Helper()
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
	historyExporter(t)
	var evalPDFium *documents.PDFium
	s := newStackWith(t, func(a *uploadAPI, pdfium *documents.PDFium) (workflow.Steps, *workflow.ModelActivities) {
		evalPDFium = pdfium
		store := claims.NewStore(a.pool)
		steps := &pipeline.Pipeline{Store: store, Objects: a.objects, PDFium: pdfium, Config: cfg, AgentMode: pipeline.AgentModeSingle, DocumentsWait: wait}
		x := &pipeline.Extractor{Store: store, Objects: a.objects, Config: cfg, Model: replay}
		return steps, &workflow.ModelActivities{
			Classifier: &pipeline.Classifier{Store: store, Objects: a.objects, Config: cfg, Model: replay},
			Extractor:  x, Lines: x, Loop: x,
		}
	})
	spec, packet := seededPacketFor(t, s, scenario) // the hospital register comes from the scenario seed
	want := evalClaim(t, evalPDFium, replay, cfg, pipeline.AgentModeSingle, spec)
	if want.Outcome.Result == nil {
		t.Fatalf("the eval couldn't run the engine on %s", spec.ID)
	}
	return s, spec, packet, want
}

// waitForDecided waits for the claim's workflow to complete after an approval, and checks the
// claim is decided with one paid entry, of paid paise, from the approved version.
func waitForDecided(t *testing.T, s *stack, claimID uuid.UUID, version int, paid int64) {
	t.Helper()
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
		fmt.Sprintf("[paid %d %d]", paid, version) {
		t.Errorf("ledger entries %v, want version %d's paid %d alone", got, version, paid)
	}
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
// as the eval runs them (evals/extraction's AdjudicateMode), on the truth's pack and the cover
// given: the truth's, or the truth's with more of the year spent.
func withChanges(t *testing.T, uin string, want evalext.ClaimAdjudication, cover rules.Cover, changes []review.Change) agent.Outcome {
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
	o, err := agent.Adjudicate(want.Pack, cover, ix, rcfg, agent.Claim{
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
