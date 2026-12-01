package api_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	evalext "github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/pipeline"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/workflow"
)

// The session 6 and 7 acceptance test (docs/plan/week-4.md): one dev packet goes through the public API
// into SeaweedFS, and its claim's workflow, on a real Temporal, moves it to validating, prepares
// every file, classifies every page and groups the pages into parts. The activities are the
// worker's own, with a replay client over the eval's committed cassettes in place of the live one.
//
// It checks that the workflow reads the packet as the eval does: the same request for every page
// (by hash), the same page types, the same parts and the same repeats. And that killing
// ClassifyFile between a response and its commit costs no second model call.

// countingModel is a replay client that records the hash of every call it answers: the calls the
// provider would have been paid for.
type countingModel struct {
	client *llm.Client
	mu     sync.Mutex
	hashes []string
}

func (c *countingModel) Call(ctx context.Context, req llm.Request) (llm.Result, error) {
	res, err := c.client.Call(ctx, req)
	if err != nil {
		return res, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hashes = append(c.hashes, res.Hash)
	return res, nil
}

func (c *countingModel) calls() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.hashes)
}

// evalPacket prepares a rendered packet as the eval's PreparePackets does.
func evalPacket(t *testing.T, spec datagen.Spec, p datagen.Packet, pdfium *documents.PDFium) evalext.Packet {
	t.Helper()
	pk := evalext.Packet{ID: spec.ID, Group: evalext.GroupSeeded, Truth: p.Truth}
	for _, f := range p.Files {
		sum := sha256.Sum256(f.Data)
		pages, err := documents.Prepare(context.Background(), pdfium, f.Data)
		if err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		for _, pg := range pages {
			pk.Pages = append(pk.Pages, jobs.PageInput{
				ID: documents.PageID{File: f.Name, Page: pg.Number}, FileSHA256: hex.EncodeToString(sum[:]), Page: pg,
			})
		}
	}
	return pk
}

func TestThePipelineReadsAPacketAsTheEvalDoes(t *testing.T) {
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

	// Kill ClassifyFile once, after the second response it stores and before it commits that
	// page's answer: the point a crash must survive.
	var (
		mu        sync.Mutex
		responses int
		killed    int
	)
	errKilled := errors.New("the worker was killed")
	// The same kill for the extraction: ExtractBill or ExtractFacts is killed once, after the
	// second response it stores and before its rows are committed.
	var (
		extracted    int
		extractKills int
	)
	var evalPDFium *documents.PDFium
	var steps *pipeline.Pipeline
	s := newStackWith(t, func(a *uploadAPI, pdfium *documents.PDFium) (workflow.Steps, workflow.Classifier, workflow.Extractor) {
		evalPDFium = pdfium
		store := claims.NewStore(a.pool)
		steps = &pipeline.Pipeline{Store: store, Objects: a.objects, PDFium: pdfium, Config: cfg}
		return steps,
			&pipeline.Classifier{
				Store: store, Objects: a.objects, Config: cfg, Model: model,
				AfterResponse: func(context.Context, string) error {
					mu.Lock()
					defer mu.Unlock()
					responses++
					if responses == 2 {
						killed++
						return errKilled
					}
					return nil
				},
			},
			&pipeline.Extractor{
				Store: store, Objects: a.objects, Config: cfg, Model: model,
				AfterResponse: func(context.Context, string) error {
					mu.Lock()
					defer mu.Unlock()
					extracted++
					if extracted == 2 {
						extractKills++
						return errKilled
					}
					return nil
				},
			}
	})

	memberID := datagen.MemberID(uploadScenario)
	var members int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM members WHERE id = $1`, memberID).Scan(&members); err != nil {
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
	var spec datagen.Spec
	for _, sp := range specs {
		if sp.ID == uploadScenario {
			spec = sp
		}
	}
	if spec.ID == "" {
		t.Fatalf("no spec for %s", uploadScenario)
	}
	packet, err := datagen.Render(spec)
	if err != nil {
		t.Fatal(err)
	}

	// What the eval makes of the same packet, from the same cassettes.
	want, err := evalext.ClassifyPacket(context.Background(), replay, cfg, evalPacket(t, spec, packet, evalPDFium))
	if err != nil {
		t.Fatal(err)
	}
	if !want.Complete() || len(want.Hashes) == 0 {
		t.Fatalf("the eval's own replay of %s has %d misses; record it first", spec.ID, len(want.Misses))
	}
	// And what the eval makes of its bills and discharge summary, the draft and the checklist.
	wantExtract := evalExtraction(t, replay, cfg, spec, want)

	srv := httptest.NewServer(s.h)
	defer srv.Close()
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
		id := <-deliverIn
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
	claimID := res.ClaimID
	s.deliver(t, claimID) // the submitted signal, queued as the upload ended

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := s.temporal.GetWorkflow(ctx, "claim-"+claimID.String(), "").Get(ctx, nil); err != nil {
		t.Fatalf("the claim's workflow: %v", err)
	}

	// The claim is adjudicating, with one audit event for each status it passed through.
	var status string
	if err := s.pool.QueryRow(ctx, `SELECT status FROM claims WHERE id = $1`, claimID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != string(claims.StatusAdjudicating) {
		t.Errorf("the claim is %s, want adjudicating", status)
	}
	if got := queryStrings(t, s, `
		SELECT (details->>'from') || '>' || (details->>'to') FROM audit_events
		WHERE claim_id = $1 AND action = 'claim.status_changed' ORDER BY seq`, claimID); fmt.Sprint(got) != "[submitted>validating validating>extracting extracting>adjudicating]" {
		t.Errorf("status events %v, want [submitted>validating validating>extracting extracting>adjudicating]", got)
	}

	// Every page was stored, with the eval's fingerprint, text layer and repeat.
	wantPages := map[string]string{}
	for i, in := range want.Packet.Pages {
		rep := "-"
		if r := want.Pages[i].RepeatOf; r != nil {
			rep = fmt.Sprintf("%s#%d", r.File, r.Page)
		}
		wantPages[fmt.Sprintf("%s#%d", in.ID.File, in.ID.Page)] = fmt.Sprintf("%s %v %s", in.Page.Fingerprint, in.Page.HasTextLayer, rep)
	}
	gotPages := queryStrings(t, s, `
		SELECT d.file_name || '#' || p.page_number || '|' || p.fingerprint || ' ' || p.has_text_layer || ' ' ||
		       coalesce(rd.file_name || '#' || p.repeats_page_number, '-')
		FROM document_pages p JOIN documents d ON d.id = p.document_id
		LEFT JOIN documents rd ON rd.id = p.repeats_document_id WHERE d.claim_id = $1`, claimID)
	if len(gotPages) != len(wantPages) {
		t.Errorf("%d pages stored, the eval has %d", len(gotPages), len(wantPages))
	}
	for _, g := range gotPages {
		key, val, _ := strings.Cut(g, "|")
		if wantPages[key] != val {
			t.Errorf("page %s stored as %q, the eval reads %q", key, val, wantPages[key])
		}
	}

	// Every request hash is the eval's, and each page's stored type is the eval's.
	gotHashes := queryStrings(t, s, `SELECT encode(request_hash, 'hex') FROM extractions WHERE claim_id = $1 AND job = 'page_classification'`, claimID)
	wantHashes := slices.Clone(want.Hashes)
	slices.Sort(gotHashes)
	slices.Sort(wantHashes)
	if fmt.Sprint(gotHashes) != fmt.Sprint(wantHashes) {
		t.Errorf("the stored request hashes (%d) differ from the eval's (%d)", len(gotHashes), len(wantHashes))
	}
	wantTypes := map[string]string{}
	for _, c := range want.Pages {
		wantTypes[fmt.Sprintf("%s#%d", c.ID.File, c.ID.Page)] = string(c.Type)
	}
	gotTypes := queryStrings(t, s, `
		SELECT d.file_name || '#' || e.first_page || '|' ||
		       CASE WHEN e.checks->>'decoded' = 'true' THEN e.output->>'page_type' ELSE 'other' END
		FROM extractions e JOIN documents d ON d.id = e.document_id
		WHERE e.claim_id = $1 AND e.job = 'page_classification'`, claimID)
	for _, g := range gotTypes {
		key, typ, _ := strings.Cut(g, "|")
		if wantTypes[key] != typ {
			t.Errorf("page %s is stored as %s, the eval has %s", key, typ, wantTypes[key])
		}
	}

	// The parts, in claim order.
	var wantParts []string
	for _, p := range want.Parts {
		num := "-"
		if p.DocumentNumber != nil {
			num = *p.DocumentNumber
		}
		relabelled := "[]"
		if len(p.Relabelled) > 0 {
			relabelled = fmt.Sprint(p.Relabelled)
		}
		wantParts = append(wantParts, fmt.Sprintf("%s %s %d-%d %s %s", p.File, p.Type, p.FirstPage, p.LastPage, num, relabelled))
	}
	gotParts := queryStrings(t, s, `
		SELECT d.file_name || ' ' || p.type || ' ' || p.first_page || '-' || p.last_page || ' ' ||
		       coalesce(p.document_number, '-') || ' [' || array_to_string(p.relabelled_pages, ' ') || ']'
		FROM document_parts p JOIN documents d ON d.id = p.document_id WHERE d.claim_id = $1
		ORDER BY d.created_at, d.id, p.first_page`, claimID)
	if fmt.Sprint(gotParts) != fmt.Sprint(wantParts) {
		t.Errorf("parts\n got %q\nwant %q", gotParts, wantParts)
	}

	// The model was asked once per request, for every page and every extraction request, though
	// a worker was killed after storing a response and before committing it (once in the
	// classification and once in the extraction), and no call was taken over or repeated.
	wantAll := append(slices.Clone(wantHashes), wantExtract.hashes...)
	slices.Sort(wantAll)
	calls := model.calls()
	slices.Sort(calls)
	if fmt.Sprint(calls) != fmt.Sprint(wantAll) {
		t.Errorf("%d model calls (%d distinct) for %d requests: a request was asked twice or missed",
			len(calls), len(slices.Compact(slices.Clone(calls))), len(wantAll))
	}
	mu.Lock()
	if killed != 1 || responses < len(wantHashes) {
		t.Errorf("killed %d times over %d stored responses; want once, and a response for every page", killed, responses)
	}
	if extractKills != 1 || extracted < len(wantExtract.hashes) {
		t.Errorf("killed the extraction %d times over %d responses; want once, and a response for every request", extractKills, extracted)
	}
	mu.Unlock()
	if got := queryStrings(t, s, `SELECT count(*) || ' ' || max(attempts) FROM model_calls WHERE claim_id = $1 AND status = 'succeeded'`, claimID); fmt.Sprint(got) != fmt.Sprintf("[%d 1]", len(wantAll)) {
		t.Errorf("model calls (count, most attempts) %v, want [%d 1]", got, len(wantAll))
	}

	// Session 7: every extraction request's hash is the eval's, and each stored extraction is
	// the request the eval made: its kind, its pages and its outcome.
	gotExtractHashes := queryStrings(t, s, `SELECT encode(request_hash, 'hex') FROM extractions WHERE claim_id = $1 AND job IN ('line_items', 'claim_facts')`, claimID)
	wantExtractHashes := slices.Clone(wantExtract.hashes)
	slices.Sort(gotExtractHashes)
	slices.Sort(wantExtractHashes)
	if fmt.Sprint(gotExtractHashes) != fmt.Sprint(wantExtractHashes) {
		t.Errorf("the stored extraction hashes (%d) differ from the eval's (%d)", len(gotExtractHashes), len(wantExtractHashes))
	}
	gotAttempts := queryStrings(t, s, `
		SELECT encode(request_hash, 'hex') || ' ' || (checks->>'kind') || ' ' || first_page || '-' || last_page || ' ' || (checks->>'outcome')
		FROM extractions WHERE claim_id = $1 AND job IN ('line_items', 'claim_facts')`, claimID)
	slices.Sort(gotAttempts)
	slices.Sort(wantExtract.attempts)
	if fmt.Sprint(gotAttempts) != fmt.Sprint(wantExtract.attempts) {
		t.Errorf("stored attempts\n got %q\nwant %q", gotAttempts, wantExtract.attempts)
	}

	// The draft recomputed from the stored rows is the eval's, line for line (a file is named
	// by its ID here and by its name there), and so is the checklist's result.
	names := map[string]string{}
	for _, d := range queryStrings(t, s, `SELECT id || '|' || file_name FROM documents WHERE claim_id = $1`, claimID) {
		id, name, _ := strings.Cut(d, "|")
		names[id] = name
	}
	got, err := steps.Draft(ctx, claimID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range got.Draft.Lines {
		got.Draft.Lines[i].File = names[got.Draft.Lines[i].File]
	}
	gotDraft, _ := json.Marshal(got.Draft)
	wantDraft, _ := json.Marshal(wantExtract.draft.Draft)
	if string(gotDraft) != string(wantDraft) {
		t.Errorf("the recomputed draft differs from the eval's\n got %s\nwant %s", gotDraft, wantDraft)
	}
	if len(got.Draft.Lines) == 0 || got.Failed != 0 {
		t.Errorf("the draft has %d lines and %d failed parts", len(got.Draft.Lines), got.Failed)
	}
	if got.Context != wantExtract.draft.Context {
		t.Errorf("the checklist's context is %+v, the eval's %+v", got.Context, wantExtract.draft.Context)
	}
	if got := queryStrings(t, s, `
		SELECT (details->>'missing') || '|' || (details->>'missing_count') FROM audit_events
		WHERE claim_id = $1 AND action = 'packet.checked'`, claimID); fmt.Sprint(got) != fmt.Sprintf("[%s|%d]", strings.Join(wantExtract.missing, ","), len(wantExtract.missing)) {
		t.Errorf("packet.checked events %v, want exactly one with missing %v", got, wantExtract.missing)
	}
}

// evalExtracted is what the eval makes of a classified packet's bills, discharge summary and
// checklist, from the same cassettes.
type evalExtracted struct {
	hashes   []string // every extraction request's hash
	attempts []string // "hash kind pages outcome", one for each request
	draft    evalext.PacketDraft
	missing  []string
}

func evalExtraction(t *testing.T, replay *llm.Client, cfg llm.Config, spec datagen.Spec, c evalext.ClassifiedPacket) evalExtracted {
	t.Helper()
	ctx := context.Background()
	bills, err := evalext.Bills(c)
	if err != nil {
		t.Fatal(err)
	}
	billRun, err := evalext.ExtractBills(ctx, replay, cfg, bills)
	if err != nil {
		t.Fatal(err)
	}
	items, err := evalext.FactsItems(c)
	if err != nil {
		t.Fatal(err)
	}
	factsRun, err := evalext.ExtractAllFacts(ctx, replay, cfg, items)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(billRun.Misses) + len(factsRun.Misses) + billRun.Failed + factsRun.Failed; n != 0 || len(billRun.Results) == 0 || len(factsRun.Results) == 0 {
		t.Fatalf("the eval's own replay of %s's extraction: %d misses or failures, %d bills, %d summaries; record it first",
			spec.ID, n, len(billRun.Results), len(factsRun.Results))
	}
	var out evalExtracted
	var gotBills []jobs.ExtractedBill
	var gotFacts []jobs.ExtractedFacts
	note := func(attempts []jobs.Attempt) {
		for _, a := range attempts {
			out.hashes = append(out.hashes, a.Hash)
			out.attempts = append(out.attempts, fmt.Sprintf("%s %s %d-%d %s", a.Hash, a.Kind, a.First, a.Last, a.Outcome))
		}
	}
	for _, r := range billRun.Results {
		gotBills = append(gotBills, r.Got)
		note(r.Got.Attempts)
	}
	for _, r := range factsRun.Results {
		gotFacts = append(gotFacts, r.Got)
		note(r.Got.Attempts)
	}
	register, err := evalext.RegisterOf([]datagen.Spec{spec})
	if err != nil {
		t.Fatal(err)
	}
	idx, err := policy.ForWording("GODHLIP24179V022324")
	if err != nil {
		t.Fatal(err)
	}
	out.draft, err = evalext.NormalizePacket(c.Packet, c.Pages, c.Parts, gotBills, gotFacts, register, idx)
	if err != nil {
		t.Fatal(err)
	}
	out.missing = []string{}
	for _, m := range jobs.Missing(jobs.Checklist(jobs.PartTypes(c.Parts), out.draft.Context)) {
		out.missing = append(out.missing, string(m))
	}
	return out
}

func queryStrings(t *testing.T, s *stack, sql string, args ...any) []string {
	t.Helper()
	rows, err := s.pool.Query(context.Background(), sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
