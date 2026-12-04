package pipeline_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents/fixtures"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/pipeline"
)

// The extraction steps, on the migrated database with PDFium and an in-memory object store: a
// request is asked once however often a step runs, a crash after a response costs nothing, a
// part that fails its schema after the re-ask is recorded and the claim goes on, and the
// checklist's event is written once.

// oneLine answers a line-items request with one line and no totals, which needs no re-extraction.
func oneLine(_ int, _ llm.Request) (llm.Response, error) {
	return llm.Response{
		Output: `{"bill":{"bill_number":"B-1","bill_date":null,"patient_name":null,"hospital_name":null,"gross_total":null,"discount":null,"net_total":null},` +
			`"lines":[{"page":"1","service_date":null,"description":"Room rent","quantity":"1","unit_price":"100.00","amount":"100.00"}],"instruction_like_text":[]}`,
		Stop: llm.StopEnd,
	}, nil
}

// notJSON never fits the schema, so a re-ask fails too.
func notJSON(_ int, _ llm.Request) (llm.Response, error) {
	return llm.Response{Output: `this is not json`, Stop: llm.StopEnd}, nil
}

// grouped is a claim of one one-page file whose page is a hospital bill, prepared, classified
// and grouped, and the ID of its one part.
func grouped(t *testing.T) (*claim, uuid.UUID) {
	t.Helper()
	return groupedFrom(t, newClaim(t, fixtures.TextPDF(1)))
}

// groupedFrom prepares, classifies and groups a claim made with one one-page file.
func groupedFrom(t *testing.T, c *claim) (*claim, uuid.UUID) {
	t.Helper()
	c = c.prepared()
	ctx := context.Background()
	if err := c.classifier(&fakeModel{answer: bill}).ClassifyFile(ctx, c.id, c.docs[0]); err != nil {
		t.Fatal(err)
	}
	if err := c.pipeline().GroupClaim(ctx, c.id); err != nil {
		t.Fatal(err)
	}
	parts, err := c.store.Parts(ctx, c.id)
	if err != nil || len(parts) != 1 || parts[0].Type != string(jobs.PageHospitalBill) {
		t.Fatalf("parts %v, error %v; want one hospital bill", parts, err)
	}
	return c, parts[0].ID
}

func (c *claim) extractor(model pipeline.ModelClient) *pipeline.Extractor {
	cfg, err := llm.DefaultConfig()
	if err != nil {
		c.t.Fatal(err)
	}
	return &pipeline.Extractor{Store: c.store, Objects: c.objects, Config: cfg, Model: model}
}

func (c *claim) withConfig() *pipeline.Pipeline {
	p := c.pipeline()
	cfg, err := llm.DefaultConfig()
	if err != nil {
		c.t.Fatal(err)
	}
	p.Config = cfg
	return p
}

func TestExtractBillAsksOnceStoresARowPerRequestAndIsIdempotent(t *testing.T) {
	c, part := grouped(t)
	ctx := context.Background()
	model := &fakeModel{answer: oneLine}
	x := c.extractor(model)

	for run := range 2 {
		if err := x.ExtractBill(ctx, c.id, part); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
	}
	if n := model.calls(); n != 1 {
		t.Errorf("the model was asked %d times over two runs, want once", n)
	}
	rows := c.count(`SELECT count(*) FROM extractions WHERE claim_id = $1 AND job = 'line_items'`)
	if rows != 1 {
		t.Errorf("%d line_items rows, want one", rows)
	}
	var schema, used, outcome string
	if err := c.pool.QueryRow(ctx, `
		SELECT schema_version, checks->>'used', checks->>'outcome' FROM extractions WHERE claim_id = $1 AND job = 'line_items'`,
		c.id).Scan(&schema, &used, &outcome); err != nil {
		t.Fatal(err)
	}
	if schema != "line_items.v1" || used != "true" || outcome != "ok" {
		t.Errorf("row is %s used %s outcome %s, want line_items.v1 used true outcome ok", schema, used, outcome)
	}
	if got := c.count(`SELECT count(*) FROM model_calls WHERE claim_id = $1 AND step = 'line_items' AND status = 'succeeded'`); got != 1 {
		t.Errorf("%d line_items model calls, want one", got)
	}

	// The draft is recomputed from the stored rows and holds the line, with no call to the model.
	pd, err := c.withConfig().Draft(ctx, c.id)
	if err != nil {
		t.Fatal(err)
	}
	if len(pd.Draft.Lines) != 1 || pd.Failed != 0 {
		t.Fatalf("draft has %d lines and %d failed parts; want the one line", len(pd.Draft.Lines), pd.Failed)
	}
	if pd.Draft.Lines[0].Label != "B1-L001" {
		t.Errorf("the line is labelled %q, want B1-L001", pd.Draft.Lines[0].Label)
	}
	if n := model.calls(); n != 1 {
		t.Errorf("recomputing the draft asked the model: %d calls", n)
	}
}

func TestACrashAfterAnExtractionResponseCostsNoSecondCall(t *testing.T) {
	c, part := grouped(t)
	ctx := context.Background()
	model := &fakeModel{answer: oneLine}
	x := c.extractor(model)
	killed := errors.New("the worker was killed")
	x.AfterResponse = func(context.Context, string) error { return killed }
	if err := x.ExtractBill(ctx, c.id, part); !errors.Is(err, killed) {
		t.Fatalf("the step ended with %v, want the kill", err)
	}
	if got := c.count(`SELECT count(*) FROM extractions WHERE claim_id = $1 AND job = 'line_items'`); got != 0 {
		t.Fatalf("%d rows were committed before the crash, want none", got)
	}

	x.AfterResponse = nil
	if err := x.ExtractBill(ctx, c.id, part); err != nil {
		t.Fatal(err)
	}
	if n := model.calls(); n != 1 {
		t.Errorf("the model was asked %d times across the crash, want once", n)
	}
	if got := c.count(`SELECT count(*) FROM extractions WHERE claim_id = $1 AND job = 'line_items'`); got != 1 {
		t.Errorf("%d rows after the retry, want one", got)
	}
}

func TestAPartThatFailsItsSchemaTwiceIsRecordedOnceAndTheClaimGoesOn(t *testing.T) {
	c, part := grouped(t)
	ctx := context.Background()
	model := &fakeModel{answer: notJSON}
	x := c.extractor(model)

	for run := range 2 {
		if err := x.ExtractBill(ctx, c.id, part); err != nil {
			t.Fatalf("run %d: a part that fails its schema is recorded, not an error: %v", run, err)
		}
	}
	if n := model.calls(); n != 2 {
		t.Errorf("%d model calls over two runs, want the request and its re-ask only", n)
	}
	rows := queryAll(t, c, `SELECT (checks->>'kind') || ' ' || (checks->>'outcome') || ' ' || (checks->>'used') FROM extractions
		WHERE claim_id = $1 AND job = 'line_items' ORDER BY first_page, created_at, id`)
	slices.Sort(rows)
	if fmt.Sprint(rows) != "[first schema_failure false schema_reask schema_failure false]" {
		t.Errorf("rows %v, want the request and its re-ask, both schema failures, neither used", rows)
	}
	events := queryAll(t, c, `SELECT (details->>'reason') || ' ' || (details->>'first_page') || '-' || (details->>'last_page')
		FROM audit_events WHERE claim_id = $1 AND action = 'extraction.failed'`)
	if fmt.Sprint(events) != "[schema 1-1]" {
		t.Errorf("failure events %v, want one with reason schema for pages 1-1", events)
	}

	// The draft leaves the part out and says so.
	pd, err := c.withConfig().Draft(ctx, c.id)
	if err != nil {
		t.Fatal(err)
	}
	if pd.Failed != 1 || len(pd.Draft.Lines) != 0 || !slices.Contains(pd.Draft.Flags, jobs.FlagPartNotExtracted) {
		t.Errorf("failed %d, lines %d, flags %v; want the part failed, no lines and %s", pd.Failed, len(pd.Draft.Lines), pd.Draft.Flags, jobs.FlagPartNotExtracted)
	}
}

func TestADraftNeverAsksTheModelForAPartNothingStored(t *testing.T) {
	c, _ := grouped(t)
	pd, err := c.withConfig().Draft(context.Background(), c.id)
	if err != nil {
		t.Fatal(err)
	}
	if pd.Failed != 1 || !slices.Contains(pd.Draft.Flags, jobs.FlagPartNotExtracted) {
		t.Errorf("failed %d, flags %v; want the unextracted part flagged", pd.Failed, pd.Draft.Flags)
	}
}

func TestTheChecklistEventIsWrittenOnce(t *testing.T) {
	c, part := grouped(t)
	ctx := context.Background()
	if err := c.extractor(&fakeModel{answer: oneLine}).ExtractBill(ctx, c.id, part); err != nil {
		t.Fatal(err)
	}
	p := c.withConfig()
	if _, err := p.CheckPacket(ctx, c.id); !errors.Is(err, claims.ErrNoDraft) {
		t.Fatalf("the checklist ran with no stored draft: %v", err)
	}
	if _, err := p.NormalizeClaim(ctx, c.id); err != nil {
		t.Fatal(err)
	}
	var first pipeline.PacketSummary
	for run := range 2 {
		s, err := p.CheckPacket(ctx, c.id)
		if err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if run == 0 {
			first = s
		}
	}
	// A hospital bill alone: the claim form, the discharge summary and the receipt are missing,
	// and KYC because the claim is over ₹1 lakh.
	if got := strings.Join(first.Missing, ","); got != "claim_form,discharge_summary,payment_receipt,kyc" {
		t.Errorf("missing %s", got)
	}
	events := queryAll(t, c, `SELECT (details->>'missing') || '|' || (details->>'missing_count')
		FROM audit_events WHERE claim_id = $1 AND action = 'packet.checked'`)
	if fmt.Sprint(events) != "[claim_form,discharge_summary,payment_receipt,kyc|4]" {
		t.Errorf("packet.checked events %v, want exactly one", events)
	}
}

// TestNormalizeStoresTheDraftOnce: NormalizeClaim writes the draft and its lines once, a second
// run writes nothing, and the stored draft reads back as the one recomputed from the responses,
// with no call to the model.
func TestNormalizeStoresTheDraftOnce(t *testing.T) {
	c, part := grouped(t)
	ctx := context.Background()
	model := &fakeModel{answer: oneLine}
	if err := c.extractor(model).ExtractBill(ctx, c.id, part); err != nil {
		t.Fatal(err)
	}
	p := c.withConfig()
	for run := range 2 {
		s, err := p.NormalizeClaim(ctx, c.id)
		if err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if s.Lines != 1 {
			t.Errorf("run %d: %d lines, want 1", run, s.Lines)
		}
	}
	if got := c.count(`SELECT count(*) FROM claim_drafts WHERE claim_id = $1`); got != 1 {
		t.Errorf("%d drafts, want one", got)
	}
	if got := c.count(`SELECT count(*) FROM line_items WHERE claim_id = $1`); got != 1 {
		t.Errorf("%d lines, want one", got)
	}
	stored, err := p.StoredDraft(ctx, c.id)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := p.Draft(ctx, c.id)
	if err != nil {
		t.Fatal(err)
	}
	sj, _ := json.Marshal(jobs.ClassifierInputOf(stored.Draft))
	fj, _ := json.Marshal(jobs.ClassifierInputOf(fresh.Draft))
	if string(sj) != string(fj) || stored.Context != fresh.Context || len(stored.Parts) != len(fresh.Parts) {
		t.Errorf("the stored draft differs from the recomputed one:\n %s\n %s", sj, fj)
	}
	if n := model.calls(); n != 1 {
		t.Errorf("%d model calls, want the extraction's one", n)
	}
}

// noLines answers a line classifier request for a claim with no lines.
func noLines(_ int, _ llm.Request) (llm.Response, error) {
	return llm.Response{
		Output: `{"condition":{"item_id":null,"pre_existing":"unknown","accident":"unknown","confidence":50},"lines":[],"instruction_like_text":[]}`,
		Stop:   llm.StopEnd,
	}, nil
}

// TestAClaimTheEngineCannotRunIsRoutedNotFailed: a claim whose only bill failed extraction has a
// draft the engine can't run. The line classifier still answers, once however often its step
// runs, and AdjudicateClaim moves the claim to in_review with a task, its reasons and no
// adjudication (ADR 0022; week 5, session 3). A second run writes nothing.
func TestAClaimTheEngineCannotRunIsRoutedNotFailed(t *testing.T) {
	c, part := grouped(t)
	ctx := context.Background()
	if err := c.extractor(&fakeModel{answer: notJSON}).ExtractBill(ctx, c.id, part); err != nil {
		t.Fatal(err)
	}
	p := c.withConfig()
	for _, step := range []func(context.Context, uuid.UUID) error{p.BeginValidation, p.BeginExtraction, p.BeginAdjudication} {
		if err := step(ctx, c.id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.NormalizeClaim(ctx, c.id); err != nil {
		t.Fatal(err)
	}
	if _, err := p.AdjudicateClaim(ctx, c.id, false); !errors.Is(err, claims.ErrNoClassification) {
		t.Fatalf("adjudicated with no classification: %v", err)
	}
	model := &fakeModel{answer: noLines}
	x := c.extractor(model)
	for run := range 2 {
		if err := x.ClassifyLines(ctx, c.id); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
	}
	if n := model.calls(); n != 1 {
		t.Errorf("the classifier was asked %d times over two runs, want once", n)
	}
	if got := queryAll(t, c, `SELECT (checks->>'outcome') || ' ' || (checks->>'decisive') || ' ' || validity
		FROM line_classifications WHERE claim_id = $1`); fmt.Sprint(got) != "[ok true valid]" {
		t.Errorf("classifier rows %v, want one deciding valid row", got)
	}

	var first pipeline.AdjudicationSummary
	for run := range 2 {
		s, err := p.AdjudicateClaim(ctx, c.id, false)
		if err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if run == 0 {
			first = s
		}
	}
	if first.Computed || !slices.Contains(first.Reasons, "not_computable") || !slices.Contains(first.Reasons, "part_not_extracted") {
		t.Errorf("summary %+v, want not computed and routed with not_computable and part_not_extracted", first)
	}
	var status string
	if err := c.pool.QueryRow(ctx, `SELECT status FROM claims WHERE id = $1`, c.id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != string(claims.StatusInReview) {
		t.Errorf("the claim is %s, want in_review", status)
	}
	if got := c.count(`SELECT count(*) FROM adjudications WHERE claim_id = $1`); got != 0 {
		t.Errorf("%d adjudications for a claim the engine can't run, want none", got)
	}
	if got := queryAll(t, c, `SELECT array_to_string(reason_codes, ',') || '|' || (adjudication_id IS NULL) FROM review_tasks
		WHERE claim_id = $1`); fmt.Sprint(got) != fmt.Sprintf("[%s|true]", strings.Join(first.Reasons, ",")) {
		t.Errorf("review tasks %v, want one with reasons %v and no adjudication", got, first.Reasons)
	}
	if got := queryAll(t, c, `SELECT action FROM audit_events WHERE claim_id = $1
		AND action IN ('adjudication.created', 'review_task.opened') ORDER BY seq`); fmt.Sprint(got) != "[review_task.opened]" {
		t.Errorf("events %v, want one review_task.opened and no adjudication.created", got)
	}
}

// TestAClaimOutsideEveryPolicyYearIsRoutedNotFailed: a claim admitted before the seeded member's
// only policy year has no rule pack. The line classifier isn't asked (no vocabulary, no call, no
// row), and AdjudicateClaim moves the claim to in_review with outside_policy_period beside
// not_computable, one task and no adjudication; nothing says the classification was invalid,
// since there is none (ADR 0022, amended 2 December). A second run of either step writes nothing.
func TestAClaimOutsideEveryPolicyYearIsRoutedNotFailed(t *testing.T) {
	c, part := groupedFrom(t, newUncoveredClaim(t, fixtures.TextPDF(1)))
	ctx := context.Background()
	if err := c.extractor(&fakeModel{answer: oneLine}).ExtractBill(ctx, c.id, part); err != nil {
		t.Fatal(err)
	}
	p := c.withConfig()
	for _, step := range []func(context.Context, uuid.UUID) error{p.BeginValidation, p.BeginExtraction, p.BeginAdjudication} {
		if err := step(ctx, c.id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.NormalizeClaim(ctx, c.id); err != nil {
		t.Fatal(err)
	}
	model := &fakeModel{answer: noLines}
	x := c.extractor(model)
	var summaries []pipeline.AdjudicationSummary
	for run := range 2 {
		if err := x.ClassifyLines(ctx, c.id); err != nil {
			t.Fatalf("run %d: classifying: %v", run, err)
		}
		s, err := p.AdjudicateClaim(ctx, c.id, false)
		if err != nil {
			t.Fatalf("run %d: adjudicating: %v", run, err)
		}
		summaries = append(summaries, s)
	}
	if n := model.calls(); n != 0 {
		t.Errorf("the classifier was asked %d times about a claim no policy year covers, want never", n)
	}
	if got := c.count(`SELECT count(*) FROM line_classifications WHERE claim_id = $1`); got != 0 {
		t.Errorf("%d classifier rows, want none", got)
	}
	first := summaries[0]
	if first.Computed || !slices.Contains(first.Reasons, "not_computable") || !slices.Contains(first.Reasons, "outside_policy_period") ||
		slices.Contains(first.Reasons, "classification_invalid") {
		t.Errorf("summary %+v, want not computed, routed with not_computable and outside_policy_period, and no classification_invalid", first)
	}
	if !slices.Equal(summaries[1].Reasons, first.Reasons) || summaries[1].Computed {
		t.Errorf("the second run's summary %+v differs from the first's %+v", summaries[1], first)
	}
	var status string
	if err := c.pool.QueryRow(ctx, `SELECT status FROM claims WHERE id = $1`, c.id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != string(claims.StatusInReview) {
		t.Errorf("the claim is %s, want in_review", status)
	}
	if got := c.count(`SELECT count(*) FROM adjudications WHERE claim_id = $1`); got != 0 {
		t.Errorf("%d adjudications for a claim no policy year covers, want none", got)
	}
	if got := queryAll(t, c, `SELECT array_to_string(reason_codes, ',') || '|' || (adjudication_id IS NULL) FROM review_tasks
		WHERE claim_id = $1`); fmt.Sprint(got) != fmt.Sprintf("[%s|true]", strings.Join(first.Reasons, ",")) {
		t.Errorf("review tasks %v, want one with the summary's reasons and no adjudication", got)
	}
	if got := c.count(`SELECT count(*) FROM audit_events WHERE claim_id = $1 AND action = 'review_task.opened'`); got != 1 {
		t.Errorf("%d review_task.opened events, want one", got)
	}
}

func TestTheStatusMovesFollowTheWorkflow(t *testing.T) {
	c, _ := grouped(t)
	ctx := context.Background()
	p := c.pipeline()
	if err := p.BeginAdjudication(ctx, c.id); !errors.Is(err, claims.ErrBadTransition) {
		t.Fatalf("a claim that isn't extracting moved to adjudicating: %v", err)
	}
	for _, step := range []func(context.Context, uuid.UUID) error{p.BeginValidation, p.BeginExtraction, p.BeginExtraction, p.BeginAdjudication} {
		if err := step(ctx, c.id); err != nil {
			t.Fatal(err)
		}
	}
	got := queryAll(t, c, `SELECT (details->>'from') || '>' || (details->>'to') FROM audit_events
		WHERE claim_id = $1 AND action = 'claim.status_changed' ORDER BY seq`)
	if fmt.Sprint(got) != "[submitted>validating validating>extracting extracting>adjudicating]" {
		t.Errorf("status events %v, want one for each status", got)
	}
}

func queryAll(t *testing.T, c *claim, sql string) []string {
	t.Helper()
	rows, err := c.pool.Query(context.Background(), sql, c.id)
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
