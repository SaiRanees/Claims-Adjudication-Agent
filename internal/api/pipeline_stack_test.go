package api_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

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
	pk := evalext.Packet{ID: spec.ID, Group: evalext.GroupSeeded, Truth: p.Truth, Member: spec.Insured.Name}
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
	// And the line classifier (session 3): killed once, after its first stored response and
	// before its rows are committed.
	var (
		classified int
		lineKills  int
	)
	var evalPDFium *documents.PDFium
	var steps *pipeline.Pipeline
	s := newStackWith(t, func(a *uploadAPI, pdfium *documents.PDFium) (workflow.Steps, *workflow.ModelActivities) {
		evalPDFium = pdfium
		store := claims.NewStore(a.pool)
		steps = &pipeline.Pipeline{Store: store, Objects: a.objects, PDFium: pdfium, Config: cfg, DocumentsWait: stackDocumentsWait}
		lines := &pipeline.Extractor{
			Store: store, Objects: a.objects, Config: cfg, Model: model,
			AfterResponse: func(context.Context, string) error {
				mu.Lock()
				defer mu.Unlock()
				classified++
				if classified == 1 {
					lineKills++
					return errKilled
				}
				return nil
			},
		}
		return steps, &workflow.ModelActivities{
			Lines: lines,
			Classifier: &pipeline.Classifier{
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
			Extractor: &pipeline.Extractor{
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
	// And what the eval makes of its lines, through the engine on the truth's cover and routing.
	wantCls, wantOutcome := evalAdjudication(t, replay, cfg, packet, want, wantExtract)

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

	waitForReview(t, s.temporal, claimID, 3*time.Minute)
	ctx := context.Background()

	// The claim is in review, with one audit event for each status it passed through. The packet
	// claims over ₹1 lakh and prints no KYC form, so it was asked for one and, with the stack's
	// short wait, went on without it (ADR 0025).
	var status string
	if err := s.pool.QueryRow(ctx, `SELECT status FROM claims WHERE id = $1`, claimID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != string(claims.StatusInReview) {
		t.Errorf("the claim is %s, want in_review", status)
	}
	if got := queryStrings(t, s, `
		SELECT (details->>'from') || '>' || (details->>'to') FROM audit_events
		WHERE claim_id = $1 AND action = 'claim.status_changed' ORDER BY seq`, claimID); fmt.Sprint(got) != "[submitted>validating validating>awaiting_documents awaiting_documents>validating validating>extracting extracting>adjudicating adjudicating>in_review]" {
		t.Errorf("status events %v, want [submitted>validating validating>awaiting_documents awaiting_documents>validating validating>extracting extracting>adjudicating adjudicating>in_review]", got)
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
	for _, a := range wantCls.Attempts {
		wantAll = append(wantAll, a.Hash)
	}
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
	if lineKills != 1 || classified < len(wantCls.Attempts) {
		t.Errorf("killed the line classifier %d times over %d responses; want once, and a response for every request", lineKills, classified)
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

	// Each stored row decodes to what the eval decodes. An answer that decoded is stored as the
	// job's own type, equal to the committed cassette's output decoded the same way (the
	// cassette is the eval's raw answer, which nothing here wrote), and a row that built a
	// result carries the checks the eval computes for it.
	// The rows are read in full before any is checked, so a failed check can't leave a query
	// holding a connection and hang the pool's close.
	stored, err := s.pool.Query(ctx, `
		SELECT job, encode(request_hash, 'hex'), checks->>'outcome', checks->>'used', output, checks->'assembled'
		FROM extractions WHERE claim_id = $1 AND job IN ('line_items', 'claim_facts')`, claimID)
	if err != nil {
		t.Fatal(err)
	}
	type storedRow struct {
		job, hash, outcome, used string
		output, assembled        []byte
	}
	storedRows, err := pgx.CollectRows(stored, func(row pgx.CollectableRow) (storedRow, error) {
		var r storedRow
		err := row.Scan(&r.job, &r.hash, &r.outcome, &r.used, &r.output, &r.assembled)
		return r, err
	})
	if err != nil {
		t.Fatal(err)
	}
	decodedRows, usedRows := 0, 0
	for _, r := range storedRows {
		if r.outcome == "ok" {
			raw, err := os.ReadFile(filepath.Join("../../evals/extraction/cassettes", r.job, r.hash+".json"))
			if err != nil {
				t.Fatalf("the eval's cassette for %s %s: %v", r.job, r.hash, err)
			}
			var cassette struct {
				Output string `json:"output"`
			}
			if err := json.Unmarshal(raw, &cassette); err != nil {
				t.Fatal(err)
			}
			want, got := roundTripAs(t, r.job, []byte(cassette.Output)), roundTripAs(t, r.job, r.output)
			if got != want || len(got) < 100 {
				t.Errorf("%s %s: the stored output decodes to\n %s\nwant the cassette's\n %s", r.job, r.hash, got, want)
			}
			decodedRows++
		}
		if r.used == "true" {
			if want, got := wantExtract.assembled[r.hash], roundTripAssembled(t, r.job, r.assembled); got != want {
				t.Errorf("%s %s: the stored checks are\n %s\nwant the eval's\n %s", r.job, r.hash, got, want)
			}
			usedRows++
		}
	}
	if decodedRows != wantExtract.ok || decodedRows == 0 || usedRows < 3 {
		t.Errorf("%d decoded rows (want %d) and %d rows that built a result (want at least 3: two bills and a summary)",
			decodedRows, wantExtract.ok, usedRows)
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

	// Session 3: the stored draft is the eval's, line for line, and is what every step after
	// normalisation read.
	sd, err := steps.StoredDraft(ctx, claimID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range sd.Draft.Lines {
		sd.Draft.Lines[i].File = names[sd.Draft.Lines[i].File]
	}
	if g, w := canonDraft(t, sd.Draft), canonDraft(t, wantExtract.draft.Draft); g != w {
		t.Errorf("the stored draft differs from the eval's\n got %s\nwant %s", g, w)
	}

	// The line classifier's rows: one for each request the eval made, by hash, the last one
	// deciding and holding the eval's classification.
	var wantClsRows []string
	for i, a := range wantCls.Attempts {
		last := i == len(wantCls.Attempts)-1
		validity := "invalid"
		if last && wantCls.Valid {
			validity = "valid"
		}
		wantClsRows = append(wantClsRows, fmt.Sprintf("%s %s %v %s", a.Hash, a.Outcome, last, validity))
	}
	gotClsRows := queryStrings(t, s, `
		SELECT encode(request_hash, 'hex') || ' ' || (checks->>'outcome') || ' ' || (checks->>'decisive') || ' ' || validity
		FROM line_classifications WHERE claim_id = $1 AND source = 'single'`, claimID)
	slices.Sort(wantClsRows)
	slices.Sort(gotClsRows)
	if fmt.Sprint(gotClsRows) != fmt.Sprint(wantClsRows) || len(wantClsRows) == 0 {
		t.Errorf("classifier rows\n got %q\nwant %q", gotClsRows, wantClsRows)
	}
	var storedOutput []byte
	if err := s.pool.QueryRow(ctx, `SELECT output FROM line_classifications WHERE claim_id = $1 AND checks->>'decisive' = 'true'`,
		claimID).Scan(&storedOutput); err != nil {
		t.Fatal(err)
	}
	var storedCls jobs.Classification
	if err := json.Unmarshal(storedOutput, &storedCls); err != nil {
		t.Fatal(err)
	}
	gc, _ := json.Marshal(storedCls)
	wc, _ := json.Marshal(wantCls)
	if string(gc) != string(wc) {
		t.Errorf("the stored classification differs from the eval's\n got %s\nwant %s", gc, wc)
	}

	// The stored adjudication, its lines and adjustments are the in-process result's.
	if wantOutcome.Result == nil {
		t.Fatalf("the eval doesn't compute %s: %v", spec.ID, wantOutcome)
	}
	wantRow, err := pipeline.AdjudicationRowOf(uuid.Nil, wantExtract.draft.Input.Claim.ClaimedPaise, wantCls, wantOutcome)
	if err != nil {
		t.Fatal(err)
	}
	adj, err := claims.NewStore(s.pool).LatestAdjudication(ctx, claimID)
	if err != nil {
		t.Fatal(err)
	}
	if adj.ClaimedPaise != wantRow.ClaimedPaise || adj.BilledPaise != wantRow.BilledPaise || adj.PayablePaise != wantRow.PayablePaise ||
		adj.Version != 1 || adj.RulePack != wantRow.RulePack {
		t.Errorf("adjudication claimed %d billed %d payable %d version %d pack %s; want %d, %d, %d, 1, %s",
			adj.ClaimedPaise, adj.BilledPaise, adj.PayablePaise, adj.Version, adj.RulePack,
			wantRow.ClaimedPaise, wantRow.BilledPaise, wantRow.PayablePaise, wantRow.RulePack)
	}
	if fmt.Sprint(adj.Reasons) != fmt.Sprint(wantOutcome.Reasons) {
		t.Errorf("reasons %v, want %v", adj.Reasons, wantOutcome.Reasons)
	}
	if g, w := roundTripJSON(t, adj.Flags), roundTripJSON(t, wantRow.Flags); g != w {
		t.Errorf("engine flags %s, want %s", g, w)
	}
	var wantLines []string
	for _, l := range wantRow.Lines {
		wantLines = append(wantLines, fmt.Sprintf("%s %s %s %s %s %d %v %d %d", l.Label, l.Category, l.ItemList, l.Treatment, l.Eye,
			l.Confidence, l.ClauseIDs, l.BilledPaise, l.PayablePaise))
	}
	gotLines := queryStrings(t, s, `
		SELECT l.label || ' ' || al.category || ' ' || coalesce(al.item_list, '') || ' ' || coalesce(al.treatment, '') || ' ' ||
		       coalesce(al.eye, '') || ' ' || al.confidence || ' [' || array_to_string(al.clause_ids, ' ') || '] ' ||
		       al.billed_paise || ' ' || al.payable_paise
		FROM adjudication_lines al JOIN line_items l ON l.id = al.line_item_id WHERE al.claim_id = $1`, claimID)
	slices.Sort(wantLines)
	slices.Sort(gotLines)
	if fmt.Sprint(gotLines) != fmt.Sprint(wantLines) || len(wantLines) == 0 {
		t.Errorf("adjudication lines\n got %q\nwant %q", gotLines, wantLines)
	}
	var wantAdjustments []string
	for _, a := range wantRow.Adjustments {
		wantAdjustments = append(wantAdjustments, fmt.Sprintf("%s|%s|%s|%d|%s|%s", a.Label, a.RuleID, a.ClauseID, a.DeductedPaise,
			roundTripJSON(t, a.Inputs), a.Explanation))
	}
	gotAdjustments := queryStrings(t, s, `
		SELECT coalesce(l.label, '') || '|' || a.rule_id || '|' || a.clause_id || '|' || a.deducted_paise || '|' || a.inputs::text || '|' || a.explanation
		FROM adjustments a LEFT JOIN line_items l ON l.id = a.line_item_id WHERE a.claim_id = $1 ORDER BY a.seq`, claimID)
	for i, g := range gotAdjustments {
		// The database writes jsonb its own way; compare the inputs as decoded JSON.
		if parts := strings.SplitN(g, "|", 6); len(parts) == 6 {
			parts[4] = roundTripJSON(t, []byte(parts[4]))
			gotAdjustments[i] = strings.Join(parts, "|")
		}
	}
	if fmt.Sprint(gotAdjustments) != fmt.Sprint(wantAdjustments) {
		t.Errorf("adjustments\n got %q\nwant %q", gotAdjustments, wantAdjustments)
	}

	// The API gives the same adjudication to the submitter who created the claim.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/claims/"+claimID.String()+"/adjudication", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		ClaimedPaise int64    `json:"claimedPaise"`
		PayablePaise int64    `json:"payablePaise"`
		ReasonCodes  []string `json:"reasonCodes"`
		LineItems    []struct {
			Label        string `json:"label"`
			Category     string `json:"category"`
			PayablePaise int64  `json:"payablePaise"`
		} `json:"lineItems"`
		Adjustments []struct {
			RuleID        string `json:"ruleId"`
			DeductedPaise int64  `json:"deductedPaise"`
			Explanation   string `json:"explanation"`
		} `json:"adjustments"`
	}
	err = json.NewDecoder(resp.Body).Decode(&body)
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET adjudication: %d, %v", resp.StatusCode, err)
	}
	if body.PayablePaise != wantRow.PayablePaise || body.ClaimedPaise != wantRow.ClaimedPaise ||
		fmt.Sprint(body.ReasonCodes) != fmt.Sprint(wantOutcome.Reasons) || len(body.LineItems) != len(wantRow.Lines) ||
		len(body.Adjustments) != len(wantRow.Adjustments) {
		t.Errorf("the API gives payable %d claimed %d reasons %v, %d lines and %d adjustments; want %d, %d, %v, %d and %d",
			body.PayablePaise, body.ClaimedPaise, body.ReasonCodes, len(body.LineItems), len(body.Adjustments),
			wantRow.PayablePaise, wantRow.ClaimedPaise, wantOutcome.Reasons, len(wantRow.Lines), len(wantRow.Adjustments))
	}
	apiLines := map[string]string{}
	for _, l := range body.LineItems {
		apiLines[l.Label] = fmt.Sprintf("%s %d", l.Category, l.PayablePaise)
	}
	for _, l := range wantRow.Lines {
		if w := fmt.Sprintf("%s %d", l.Category, l.PayablePaise); apiLines[l.Label] != w {
			t.Errorf("the API gives line %s as %q, want %q", l.Label, apiLines[l.Label], w)
		}
	}
	for i, a := range body.Adjustments {
		if i < len(wantRow.Adjustments) {
			w := wantRow.Adjustments[i]
			if a.RuleID != w.RuleID || a.DeductedPaise != w.DeductedPaise || a.Explanation != w.Explanation {
				t.Errorf("the API's adjustment %d is %s %d %q, want %s %d %q", i, a.RuleID, a.DeductedPaise, a.Explanation,
					w.RuleID, w.DeductedPaise, w.Explanation)
			}
		}
	}

	// The claim's timeline lists every status it passed through, from its audit events, and only
	// the current status carries the claim's version (week 6, session 3).
	creq, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/claims/"+claimID.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	creq.Header.Set("Authorization", "Bearer "+tok)
	cresp, err := srv.Client().Do(creq)
	if err != nil {
		t.Fatal(err)
	}
	var claimBody struct {
		Version  int32 `json:"version"`
		Timeline []struct {
			Status  string `json:"status"`
			Version *int32 `json:"version"`
		} `json:"timeline"`
	}
	err = json.NewDecoder(cresp.Body).Decode(&claimBody)
	_ = cresp.Body.Close()
	if err != nil || cresp.StatusCode != http.StatusOK {
		t.Fatalf("GET claim: %d, %v", cresp.StatusCode, err)
	}
	var timeline []string
	for i, e := range claimBody.Timeline {
		timeline = append(timeline, e.Status)
		if last := i == len(claimBody.Timeline)-1; (e.Version != nil) != last || (last && *e.Version != claimBody.Version) {
			t.Errorf("timeline event %d (%s) has version %v; only the last carries the claim's %d", i, e.Status, e.Version, claimBody.Version)
		}
	}
	if want := "[draft submitted validating awaiting_documents validating extracting adjudicating in_review]"; fmt.Sprint(timeline) != want {
		t.Errorf("the timeline is %v, want %s", timeline, want)
	}

	// One review task, open, with the reasons and the adjudication, and one event for each.
	if got := queryStrings(t, s, `
		SELECT array_to_string(reason_codes, ',') || '|' || status || '|' || (adjudication_id IS NOT NULL)
		FROM review_tasks WHERE claim_id = $1`, claimID); fmt.Sprint(got) != fmt.Sprintf("[%s|open|true]", strings.Join(wantOutcome.Reasons, ",")) {
		t.Errorf("review tasks %v, want one open task with reasons %v and the adjudication", got, wantOutcome.Reasons)
	}
	if got := queryStrings(t, s, `
		SELECT action FROM audit_events WHERE claim_id = $1 AND action IN ('adjudication.created', 'review_task.opened') ORDER BY seq`,
		claimID); fmt.Sprint(got) != "[adjudication.created review_task.opened]" {
		t.Errorf("audit events %v, want one adjudication.created and one review_task.opened", got)
	}
	t.Logf("%s: payable %d of %d billed, reasons %v", spec.ID, adj.PayablePaise, adj.BilledPaise, adj.Reasons)
}

// evalAdjudication is what the eval makes of a packet's lines from the same cassettes: the
// classifier's answer on the eval's draft, and the engine and routing on the truth's cover and
// pack, as evals/extraction's AdjudicateAll runs them. Nothing here reads the database, so the
// workflow's result is compared with an independent one.
func evalAdjudication(t *testing.T, replay *llm.Client, cfg llm.Config, p datagen.Packet, c evalext.ClassifiedPacket,
	x evalExtracted) (jobs.Classification, agent.Outcome) {
	t.Helper()
	vocab, _, err := evalext.ClassifierVocabulary()
	if err != nil {
		t.Fatal(err)
	}
	cls, err := jobs.ClassifyLines(context.Background(), replay, cfg, jobs.ClassifierJob{Input: jobs.ClassifierInputOf(x.draft.Draft), Vocab: vocab})
	if err != nil {
		t.Fatalf("the eval's own replay of the line classifier: %v; record it first", err)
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
	rcfg, err := review.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	o, err := agent.Adjudicate(pack, cover, ix, rcfg, agent.Claim{
		ClaimedPaise: x.draft.Input.Claim.ClaimedPaise, Draft: x.draft.Draft, Classification: &cls, Source: review.SourceSingle,
		MissingDocuments: x.missing,
		PagesInstructionText: slices.ContainsFunc(c.Pages, func(pg jobs.ClassifiedPage) bool {
			return len(pg.CodeInstructionLike) > 0 || len(pg.ModelInstructionLike) > 0
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	return cls, o
}

// canonDraft encodes a draft with every line's flags and item candidates as lists, never null,
// as the stored rows give them back.
func canonDraft(t *testing.T, d jobs.Draft) string {
	t.Helper()
	d.Lines = slices.Clone(d.Lines)
	for i := range d.Lines {
		if d.Lines[i].Flags == nil {
			d.Lines[i].Flags = []string{}
		}
		if d.Lines[i].Items == nil {
			d.Lines[i].Items = []jobs.ItemCandidate{}
		}
	}
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// roundTripJSON decodes JSON and encodes it again, so two encodings compare whatever the key
// order or spacing.
func roundTripJSON(t *testing.T, b []byte) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("decoding %s: %v", b, err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// evalExtracted is what the eval makes of a classified packet's bills, discharge summary and
// checklist, from the same cassettes.
type evalExtracted struct {
	hashes   []string // every extraction request's hash
	attempts []string // "hash kind pages outcome", one for each request
	// assembled maps each request's hash to the checks of the bill or summary it was made for,
	// as JSON: what a row that built that result stores.
	assembled map[string]string
	ok        int // the requests whose answer decoded
	draft     evalext.PacketDraft
	missing   []string
}

// roundTripAs decodes an extraction's JSON into the job's own type and encodes it again, so two
// encodings of the same answer compare equal whatever order a store keeps the keys in.
func roundTripAs(t *testing.T, job string, b []byte) string {
	t.Helper()
	var v any = &jobs.ClaimFacts{}
	if job == jobs.JobLineItems {
		v = &jobs.LineItems{}
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("decoding a %s answer: %v", job, err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// assembledChecks is what a bill's rows keep of its checks, and a summary's rows keep of its
// checks and flags.
type assembledChecks struct {
	Checks []jobs.Check `json:"checks"`
	Flags  []string     `json:"flags,omitempty"`
}

// roundTripAssembled reads a row's stored checks as the fields the eval's result has.
func roundTripAssembled(t *testing.T, job string, b []byte) string {
	t.Helper()
	if len(b) == 0 || string(b) == "null" {
		return "(no checks stored)"
	}
	var a assembledChecks
	if err := json.Unmarshal(b, &a); err != nil {
		t.Fatalf("decoding the stored checks of a %s row: %v", job, err)
	}
	out, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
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
	out := evalExtracted{assembled: map[string]string{}}
	var gotBills []jobs.ExtractedBill
	var gotFacts []jobs.ExtractedFacts
	note := func(attempts []jobs.Attempt, checks assembledChecks) {
		want, err := json.Marshal(checks)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range attempts {
			out.hashes = append(out.hashes, a.Hash)
			out.attempts = append(out.attempts, fmt.Sprintf("%s %s %d-%d %s", a.Hash, a.Kind, a.First, a.Last, a.Outcome))
			out.assembled[a.Hash] = string(want)
			if a.Outcome == "ok" {
				out.ok++
			}
		}
	}
	for _, r := range billRun.Results {
		gotBills = append(gotBills, r.Got)
		note(r.Got.Attempts, assembledChecks{Checks: r.Got.Checks})
	}
	for _, r := range factsRun.Results {
		gotFacts = append(gotFacts, r.Got)
		note(r.Got.Attempts, assembledChecks{Checks: r.Got.Checks, Flags: r.Got.Flags})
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
