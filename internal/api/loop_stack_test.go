package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	evalext "github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/agent"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/pipeline"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/workflow"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

// The week 5, session 6 acceptance test (docs/plan/week-5.md): with AGENT_MODE=loop, the same
// dev packet goes through the public API and its workflow runs the agent loop in place of the
// single classifier call, a turn at a time on the model queue and a tool answer at a time on the
// claims queue, to in_review. The loop's turns come from the committed cassettes on a replay
// client, so no live call is made.
//
// It checks that the workflow's run is the eval's RunLoop on the same draft: the same turns by
// hash, the same classification, the same adjudication. And that killing AgentTurn between a
// response and its commit costs no second model call.
func TestTheLoopTakesAPacketToReview(t *testing.T) {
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
	model := &countingModel{client: replay}

	// Kill AgentTurn once, after the second turn's response is stored and before the turn's
	// message is committed.
	var (
		mu     sync.Mutex
		turns  int
		killed int
	)
	errKilled := errors.New("the worker was killed")
	var evalPDFium *documents.PDFium
	s := newStackWith(t, func(a *uploadAPI, pdfium *documents.PDFium) (workflow.Steps, *workflow.ModelActivities) {
		evalPDFium = pdfium
		store := claims.NewStore(a.pool)
		steps := &pipeline.Pipeline{Store: store, Objects: a.objects, PDFium: pdfium, Config: cfg, AgentMode: pipeline.AgentModeLoop, DocumentsWait: stackDocumentsWait}
		extractor := &pipeline.Extractor{Store: store, Objects: a.objects, Config: cfg, Model: model}
		return steps, &workflow.ModelActivities{
			Classifier: &pipeline.Classifier{Store: store, Objects: a.objects, Config: cfg, Model: model},
			Extractor:  extractor,
			Lines:      extractor,
			Loop: &pipeline.Extractor{
				Store: store, Objects: a.objects, Config: cfg, Model: model,
				AfterResponse: func(context.Context, string) error {
					mu.Lock()
					defer mu.Unlock()
					turns++
					if turns == 2 {
						killed++
						return errKilled
					}
					return nil
				},
			},
		}
	})
	spec, packet := seededPacket(t, s)

	// What the eval makes of the same packet, from the same cassettes: its pages and parts, its
	// draft, and the loop's run on that draft with the truth's cover, under the workflow's limits.
	want, err := evalext.ClassifyPacket(context.Background(), replay, cfg, evalPacket(t, spec, packet, evalPDFium))
	if err != nil {
		t.Fatal(err)
	}
	if !want.Complete() {
		t.Fatalf("the eval's own replay of %s has %d misses; record it first", spec.ID, len(want.Misses))
	}
	x := evalExtraction(t, replay, cfg, spec, want)
	run, wantOutcome := evalLoop(t, replay, cfg, packet, want, x)
	if run.End != agent.LoopSubmitted || len(run.Hashes) < 2 {
		t.Fatalf("the eval's run ended %s after %d turns; this test needs a submission after two turns or more", run.End, len(run.Hashes))
	}

	claimID := submitThroughAPI(t, s, spec, packet)
	waitForReview(t, s.temporal, claimID, 3*time.Minute)
	ctx := context.Background()
	var status string
	if err := s.pool.QueryRow(ctx, `SELECT status FROM claims WHERE id = $1`, claimID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != string(claims.StatusInReview) {
		t.Errorf("the claim is %s, want in_review", status)
	}

	// One run, with the limits the eval ran under, and a model message for each of the eval's
	// turns, by hash, in order, each followed by its tool answers.
	if got := queryStrings(t, s, `SELECT max_turns || ' ' || token_budget FROM agent_runs WHERE claim_id = $1`, claimID); fmt.Sprint(got) !=
		fmt.Sprintf("[%d %d]", agent.DefaultLimits.MaxTurns, agent.DefaultLimits.TokenBudget) {
		t.Errorf("agent runs %v, want one with %d turns and a budget of %d", got, agent.DefaultLimits.MaxTurns, agent.DefaultLimits.TokenBudget)
	}
	gotTurns := queryStrings(t, s, `
		SELECT encode(c.request_hash, 'hex') FROM agent_messages m JOIN model_calls c ON c.id = m.model_call_id
		WHERE m.claim_id = $1 AND m.role = 'model' ORDER BY m.turn`, claimID)
	if fmt.Sprint(gotTurns) != fmt.Sprint(run.Hashes) {
		t.Errorf("the stored turns\n got %q\nwant %q", gotTurns, run.Hashes)
	}
	var wantTools int
	for _, tr := range run.Turns {
		wantTools += len(tr.Results)
	}
	if got := queryStrings(t, s, `SELECT count(*)::text FROM agent_messages WHERE claim_id = $1 AND role = 'tool'`, claimID); fmt.Sprint(got) != fmt.Sprintf("[%d]", wantTools) {
		t.Errorf("tool messages %v, want %d", got, wantTools)
	}

	// The model was asked once per turn, though a worker was killed after storing a turn's
	// response and before committing it, and the page, bill and facts requests once each too:
	// no request was asked twice.
	calls := model.calls()
	if len(calls) != len(slices.Compact(slices.Sorted(slices.Values(calls)))) {
		t.Errorf("%d model calls, %d distinct: a request was asked twice", len(calls), len(slices.Compact(slices.Sorted(slices.Values(calls)))))
	}
	for _, h := range run.Hashes {
		if !slices.Contains(calls, h) {
			t.Errorf("turn %s was never asked", h)
		}
	}
	mu.Lock()
	if killed != 1 || turns < len(run.Hashes) {
		t.Errorf("killed AgentTurn %d times over %d responses; want once, and a response for each of %d turns", killed, turns, len(run.Hashes))
	}
	mu.Unlock()
	if got := queryStrings(t, s, `SELECT count(*) || ' ' || max(attempts) FROM model_calls WHERE claim_id = $1 AND step = $2 AND status = 'succeeded'`,
		claimID, agent.JobAgentLoop); fmt.Sprint(got) != fmt.Sprintf("[%d 1]", len(run.Hashes)) {
		t.Errorf("loop model calls (count, most attempts) %v, want [%d 1]", got, len(run.Hashes))
	}

	// No single-call classification, and one loop classification holding the eval's, tied to
	// the run.
	if got := queryStrings(t, s, `SELECT source || ' ' || (agent_run_id IS NOT NULL) || ' ' || validity FROM line_classifications WHERE claim_id = $1`,
		claimID); fmt.Sprint(got) != "[loop true valid]" {
		t.Errorf("line classifications %v, want one valid loop row tied to the run", got)
	}
	var storedOutput []byte
	if err := s.pool.QueryRow(ctx, `SELECT output FROM line_classifications WHERE claim_id = $1`, claimID).Scan(&storedOutput); err != nil {
		t.Fatal(err)
	}
	var storedCls jobs.Classification
	if err := json.Unmarshal(storedOutput, &storedCls); err != nil {
		t.Fatal(err)
	}
	gc, _ := json.Marshal(storedCls)
	wc, _ := json.Marshal(run.Classification)
	if string(gc) != string(wc) {
		t.Errorf("the stored classification differs from the eval's run\n got %s\nwant %s", gc, wc)
	}

	// The adjudication and its routing are the eval's, with the loop's floor.
	if wantOutcome.Result == nil {
		t.Fatalf("the eval doesn't compute %s: %v", spec.ID, wantOutcome)
	}
	wantRow, err := pipeline.AdjudicationRowOf(uuid.Nil, x.draft.Input.Claim.ClaimedPaise, run.Classification, wantOutcome)
	if err != nil {
		t.Fatal(err)
	}
	adj, err := claims.NewStore(s.pool).LatestAdjudication(ctx, claimID)
	if err != nil {
		t.Fatal(err)
	}
	if adj.PayablePaise != wantRow.PayablePaise || adj.BilledPaise != wantRow.BilledPaise || fmt.Sprint(adj.Reasons) != fmt.Sprint(wantOutcome.Reasons) {
		t.Errorf("adjudication billed %d payable %d reasons %v; want %d, %d, %v",
			adj.BilledPaise, adj.PayablePaise, adj.Reasons, wantRow.BilledPaise, wantRow.PayablePaise, wantOutcome.Reasons)
	}
	if got := queryStrings(t, s, `SELECT status FROM review_tasks WHERE claim_id = $1`, claimID); fmt.Sprint(got) != "[open]" {
		t.Errorf("review tasks %v, want one open", got)
	}
	t.Logf("%s: %d turns, %d tool answers, payable %d of %d billed, reasons %v", spec.ID, len(run.Hashes), wantTools,
		adj.PayablePaise, adj.BilledPaise, adj.Reasons)
}

// seededPacket renders uploadScenario, skipping (or failing in CI) when its seed isn't loaded.
func seededPacket(t *testing.T, s *stack) (datagen.Spec, datagen.Packet) {
	t.Helper()
	return seededPacketFor(t, s, uploadScenario)
}

// seededPacketFor is seededPacket for the named scenario.
func seededPacketFor(t *testing.T, s *stack, scenario string) (datagen.Spec, datagen.Packet) {
	t.Helper()
	var members int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM members WHERE id = $1`, datagen.MemberID(scenario)).Scan(&members); err != nil {
		t.Fatal(err)
	}
	if members != 1 {
		const msg = "the scenario seed isn't loaded: run go run ./cmd/dev seed"
		if os.Getenv("TEST_S3_REQUIRED") != "" {
			t.Fatal(msg)
		}
		t.Skip(msg)
	}
	specs, err := datagen.LoadSpecs(os.DirFS("../../evals/extraction/scenarios"))
	if err != nil {
		t.Fatal(err)
	}
	for _, sp := range specs {
		if sp.ID == scenario {
			packet, err := datagen.Render(sp)
			if err != nil {
				t.Fatal(err)
			}
			return sp, packet
		}
	}
	t.Fatalf("no spec for %s", scenario)
	return datagen.Spec{}, datagen.Packet{}
}

// submitThroughAPI uploads and submits a packet through the public API as a new submitter,
// delivering the claim's outbox as the relay would while the upload runs, and returns the claim.
func submitThroughAPI(t *testing.T, s *stack, spec datagen.Spec, packet datagen.Packet) uuid.UUID {
	t.Helper()
	return submitThroughAPIFor(t, s, spec, packet, uuid.Nil)
}

// submitThroughAPIFor is submitThroughAPI for the given member, or the scenario's seeded one when
// member is uuid.Nil.
func submitThroughAPIFor(t *testing.T, s *stack, spec datagen.Spec, packet datagen.Packet, member uuid.UUID) uuid.UUID {
	t.Helper()
	return submitThroughAPIWith(t, s, spec, packet, member, nil)
}

// submitThroughAPIWith is submitThroughAPIFor holding back the files of the given document types,
// as a submitter who forgot them would (ADR 0025).
func submitThroughAPIWith(t *testing.T, s *stack, spec datagen.Spec, packet datagen.Packet, member uuid.UUID, withhold []datagen.DocumentType) uuid.UUID {
	t.Helper()
	srv := httptest.NewServer(s.h)
	t.Cleanup(srv.Close)
	tok := s.token(t, platform.RoleSubmitter, "test-"+uuid.NewString())
	var (
		wg        sync.WaitGroup
		stop      = make(chan struct{})
		deliverIn = make(chan uuid.UUID, 1)
		failures  = make(chan error, 1)
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		var id uuid.UUID
		select {
		case id = <-deliverIn:
		case <-stop:
			return
		}
		for {
			if err := s.deliverOnce(context.Background(), id); err != nil {
				select {
				case failures <- err:
				default:
				}
				return
			}
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}()
	var once sync.Once
	up := &datagen.Uploader{
		BaseURL: srv.URL, Token: tok, HTTP: srv.Client(), PollEvery: 100 * time.Millisecond, CheckTimeout: 3 * time.Minute,
		Member:   member,
		Withhold: withhold,
		Progress: func(e datagen.UploadEvent) { once.Do(func() { deliverIn <- e.ClaimID }) },
	}
	res, err := up.Upload(context.Background(), spec, packet)
	close(stop)
	wg.Wait()
	select {
	case ferr := <-failures:
		t.Fatalf("delivering the outbox: %v", ferr)
	default:
	}
	if err != nil {
		t.Fatalf("uploading %s: %v", spec.ID, err)
	}
	s.deliver(t, res.ClaimID) // the submitted signal, queued as the upload ended
	return res.ClaimID
}

// evalLoop is the eval's loop on the packet's draft, from the same cassettes, under the workflow's
// limits, and the engine and routing on its classification with the truth's cover and pack, as
// evalAdjudication does for the single call. Nothing here reads the database.
func evalLoop(t *testing.T, replay *llm.Client, cfg llm.Config, p datagen.Packet, c evalext.ClassifiedPacket,
	x evalExtracted) (agent.LoopRun, agent.Outcome) {
	t.Helper()
	vocab, _, err := evalext.ClassifierVocabulary()
	if err != nil {
		t.Fatal(err)
	}
	e := p.Truth.Engine
	period, cover, facts, err := datagen.EngineInput(e.Policy, e.Cover, e.Facts)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := rulepacks.Registry()
	if err != nil {
		t.Fatal(err)
	}
	pack, err := reg.Select(period, facts.Admission)
	if err != nil {
		t.Fatal(err)
	}
	ix, err := policy.ForWording(period.WordingUIN)
	if err != nil {
		t.Fatal(err)
	}
	run, err := agent.RunLoop(context.Background(), replay, cfg,
		agent.LoopJob{Draft: x.draft.Draft, Vocab: vocab, Index: ix, Pack: pack, Cover: cover}, agent.DefaultLimits)
	if err != nil {
		t.Fatalf("the eval's own replay of the loop: %v; record it first", err)
	}
	rcfg, err := review.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	o, err := agent.Adjudicate(pack, cover, ix, rcfg, agent.Claim{
		ClaimedPaise: x.draft.Input.Claim.ClaimedPaise, Draft: x.draft.Draft, Classification: &run.Classification, Source: review.SourceLoop,
		MissingDocuments: x.missing,
		PagesInstructionText: slices.ContainsFunc(c.Pages, func(pg jobs.ClassifiedPage) bool {
			return len(pg.CodeInstructionLike) > 0 || len(pg.ModelInstructionLike) > 0
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	return run, o
}

// A run that reaches its turn limit goes through the real steps to review with step_limit and
// no adjudication: FinishAgent stores the run's end in the classification's checks, and
// AdjudicateClaim reads it back and routes without the engine. With a limit of one turn the
// run is the recorded first turn, so the replay needs nothing new.
func TestALoopAtItsTurnLimitRoutesWithStepLimit(t *testing.T) {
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
	historyExporter(t) // an export run refuses a dirty tree before anything runs
	limits := agent.LoopLimits{MaxTurns: 1, TokenBudget: agent.DefaultLimits.TokenBudget}
	s := newStackWith(t, func(a *uploadAPI, pdfium *documents.PDFium) (workflow.Steps, *workflow.ModelActivities) {
		store := claims.NewStore(a.pool)
		steps := &pipeline.Pipeline{Store: store, Objects: a.objects, PDFium: pdfium, Config: cfg,
			AgentMode: pipeline.AgentModeLoop, AgentLimits: limits, DocumentsWait: stackDocumentsWait}
		x := &pipeline.Extractor{Store: store, Objects: a.objects, Config: cfg, Model: replay}
		return steps, &workflow.ModelActivities{
			Classifier: &pipeline.Classifier{Store: store, Objects: a.objects, Config: cfg, Model: replay},
			Extractor:  x, Lines: x, Loop: x,
		}
	})
	spec, packet := seededPacket(t, s)
	claimID := submitThroughAPI(t, s, spec, packet)
	waitForReview(t, s.temporal, claimID, 3*time.Minute)
	if got := queryStrings(t, s, `SELECT status FROM claims WHERE id = $1`, claimID); fmt.Sprint(got) != "[in_review]" {
		t.Errorf("the claim is %v, want in_review", got)
	}
	if got := queryStrings(t, s, `SELECT max_turns || ' ' || (SELECT count(*) FROM agent_messages m WHERE m.run_id = r.id AND m.role = 'model')
		FROM agent_runs r WHERE r.claim_id = $1`, claimID); fmt.Sprint(got) != "[1 1]" {
		t.Errorf("runs (limit, turns) %v, want [1 1]", got)
	}
	if got := queryStrings(t, s, `SELECT source || ' ' || validity || ' ' || (checks->>'outcome') FROM line_classifications WHERE claim_id = $1`,
		claimID); fmt.Sprint(got) != "[loop invalid turn_limit]" {
		t.Errorf("line classifications %v, want one invalid loop row ended at the turn limit", got)
	}
	if got := queryStrings(t, s, `SELECT count(*)::text FROM adjudications WHERE claim_id = $1`, claimID); fmt.Sprint(got) != "[0]" {
		t.Errorf("adjudications %v, want none: the engine doesn't run on a run at its limit", got)
	}
	reasons := queryStrings(t, s, `SELECT unnest(reason_codes) FROM review_tasks WHERE claim_id = $1`, claimID)
	if !slices.Contains(reasons, review.ReasonStepLimit) || !slices.Contains(reasons, review.ReasonNotComputable) {
		t.Errorf("review reasons %v, want step_limit beside not_computable", reasons)
	}
	exportHistory(t, s, claimID, "loop-step-limit-"+spec.ID)
}
