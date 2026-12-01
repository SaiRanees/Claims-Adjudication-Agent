package api_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/workflow"
)

// The session 6 acceptance test (docs/plan/week-4.md): one dev packet goes through the public API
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
	var evalPDFium *documents.PDFium
	s := newStackWith(t, func(a *uploadAPI, pdfium *documents.PDFium) (workflow.Steps, workflow.Classifier) {
		evalPDFium = pdfium
		store := claims.NewStore(a.pool)
		return &pipeline.Pipeline{Store: store, Objects: a.objects, PDFium: pdfium},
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

	// The claim is validating, with one audit event for the move.
	var status string
	if err := s.pool.QueryRow(ctx, `SELECT status FROM claims WHERE id = $1`, claimID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != string(claims.StatusValidating) {
		t.Errorf("the claim is %s, want validating", status)
	}
	if got := queryStrings(t, s, `
		SELECT (details->>'from') || '>' || (details->>'to') FROM audit_events
		WHERE claim_id = $1 AND action = 'claim.status_changed' ORDER BY seq`, claimID); fmt.Sprint(got) != "[submitted>validating]" {
		t.Errorf("status events %v, want [submitted>validating]", got)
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

	// The model was asked once per page, though a worker was killed after storing a response
	// and before committing it, and no call was taken over or repeated.
	calls := model.calls()
	slices.Sort(calls)
	if len(calls) != len(wantHashes) || fmt.Sprint(slices.Compact(slices.Clone(calls))) != fmt.Sprint(wantHashes) {
		t.Errorf("%d model calls for %d pages (%d distinct): a page was asked twice or missed",
			len(calls), len(wantHashes), len(slices.Compact(slices.Clone(calls))))
	}
	mu.Lock()
	if killed != 1 || responses < len(wantHashes) {
		t.Errorf("killed %d times over %d stored responses; want once, and a response for every page", killed, responses)
	}
	mu.Unlock()
	if got := queryStrings(t, s, `SELECT count(*) || ' ' || max(attempts) FROM model_calls WHERE claim_id = $1 AND status = 'succeeded'`, claimID); fmt.Sprint(got) != fmt.Sprintf("[%d 1]", len(wantHashes)) {
		t.Errorf("model calls (count, most attempts) %v, want [%d 1]", got, len(wantHashes))
	}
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
