package pipeline_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents/fixtures"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/pipeline"
)

// These tests run the steps against the migrated, seeded database, with PDFium and an
// in-memory object store, and a fake model that counts its calls. The acceptance test in
// internal/api runs the same steps through Temporal, SeaweedFS and the committed cassettes.

var seededMember = uuid.MustParse("01930000-0000-7000-8000-000000000201")

func connect(t testing.TB) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set; these tests need the migrated, seeded database")
	}
	pool, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatalf("connecting: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

var (
	pdfiumOnce sync.Once
	pdfiumInst *documents.PDFium
	pdfiumErr  error
)

// sharedPDFium starts PDFium's sandbox once for the package: compiling it takes seconds.
// The process ends with the tests, which closes it.
func sharedPDFium(t testing.TB) *documents.PDFium {
	t.Helper()
	pdfiumOnce.Do(func() { pdfiumInst, pdfiumErr = documents.NewPDFium(documents.DefaultPDFiumConfig) })
	if pdfiumErr != nil {
		t.Fatal(pdfiumErr)
	}
	return pdfiumInst
}

// memObjects is an in-memory object store.
type memObjects struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (o *memObjects) Open(_ context.Context, key string) (io.ReadCloser, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	b, ok := o.m[key]
	if !ok {
		return nil, fmt.Errorf("no object %s", key)
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (o *memObjects) Put(_ context.Context, key, _ string, body io.Reader, _ int64) error {
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.m[key] = b
	return nil
}

// fakeModel answers each classification request through answer, and records the hash of
// each call it gets.
type fakeModel struct {
	mu     sync.Mutex
	hashes []string
	answer func(call int, req llm.Request) (llm.Response, error)
}

func (f *fakeModel) Call(_ context.Context, req llm.Request) (llm.Result, error) {
	hash, err := llm.RequestHash(req)
	if err != nil {
		return llm.Result{}, err
	}
	f.mu.Lock()
	f.hashes = append(f.hashes, hash)
	n := len(f.hashes)
	f.mu.Unlock()
	resp, err := f.answer(n, req)
	if err != nil {
		return llm.Result{}, err
	}
	return llm.Result{Response: resp, Hash: hash}, nil
}

func (f *fakeModel) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.hashes)
}

// bill answers every page as a page of one hospital bill.
func bill(_ int, _ llm.Request) (llm.Response, error) {
	return llm.Response{
		Output: `{"page_type":"hospital_bill","patient_name":null,"document_number":"B-1","document_date":null,"page_marker":null,"instruction_like_text":[]}`,
		Stop:   llm.StopEnd,
	}, nil
}

// claim is a claim with accepted files whose PDFs are in the object store.
type claim struct {
	t       testing.TB
	pool    *pgxpool.Pool
	store   *claims.Store
	objects *memObjects
	pdfium  *documents.PDFium
	id      uuid.UUID
	docs    []uuid.UUID
}

func newClaim(t testing.TB, pdfs ...[]byte) *claim {
	t.Helper()
	pool := connect(t)
	ctx := context.Background()
	c := &claim{t: t, pool: pool, store: claims.NewStore(pool), objects: &memObjects{m: map[string][]byte{}}, pdfium: sharedPDFium(t)}
	res, err := c.store.Create(ctx, claims.CreateRequest{
		Principal: "test-" + uuid.NewString(), IdempotencyKey: "key-" + uuid.NewString(),
		RequestHash: sha256.Sum256([]byte("pipeline")),
		Draft: claims.Draft{
			MemberID: seededMember, AdmittedOn: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
			DischargedOn: time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC), HospitalName: "Synthetic Test Hospital",
			ClaimedAmountPaise: 12500000,
		},
		Render: func(c claims.Claim) (claims.Response, error) {
			return claims.Response{Status: 201, Body: fmt.Appendf(nil, `{"id":%q}`, c.ID)}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	c.id = res.ClaimID
	return c.submitted(pdfs...)
}

// newUncoveredClaim is newClaim for a claim admitted on 1 October 2025, before the seeded
// member's only policy year (1 April 2026 to 31 March 2027). Create refuses such a claim
// (no_policy_year), so the row is inserted as it would stand had the policy's years been
// corrected after the claim was made: directly, as claims_app may.
func newUncoveredClaim(t testing.TB, pdfs ...[]byte) *claim {
	t.Helper()
	pool := connect(t)
	c := &claim{t: t, pool: pool, store: claims.NewStore(pool), objects: &memObjects{m: map[string][]byte{}}, pdfium: sharedPDFium(t)}
	id, err := uuid.NewV7()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO claims (id, member_id, admitted_on, discharged_on, hospital_name, claimed_amount_paise, workflow_id, created_by)
		VALUES ($1, $2, DATE '2025-10-01', DATE '2025-10-05', 'Synthetic Test Hospital', 12500000, $3, $4)`,
		id, seededMember, "claim-"+id.String(), "test-"+uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	c.id = id
	return c.submitted(pdfs...)
}

// submitted moves the new claim to submitted and adds its accepted PDFs.
func (c *claim) submitted(pdfs ...[]byte) *claim {
	c.t.Helper()
	if _, err := c.pool.Exec(context.Background(), `UPDATE claims SET status = 'submitted', submitted_at = now() WHERE id = $1`, c.id); err != nil {
		c.t.Fatal(err)
	}
	for _, pdf := range pdfs {
		c.accept(pdf)
	}
	return c
}

// accept adds an accepted PDF to the claim, as the worker's check would leave it.
func (c *claim) accept(pdf []byte) uuid.UUID {
	c.t.Helper()
	ctx := context.Background()
	id, err := uuid.NewV7()
	if err != nil {
		c.t.Fatal(err)
	}
	sum := sha256.Sum256(pdf)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO documents (id, claim_id, file_name, content_type, size_bytes, sha256, object_key)
		  VALUES ($1, $2, 'bill.pdf', 'application/pdf', $3, $4, $5)`, []any{id, c.id, len(pdf), sum[:], "quarantine/" + id.String()}},
		{`UPDATE documents SET status = 'uploaded', uploaded_at = now() WHERE id = $1`, []any{id}},
		{`UPDATE documents SET status = 'accepted', checked_at = now(), page_count = 1, pdf_sha256 = $2 WHERE id = $1`, []any{id, sum[:]}},
	} {
		if _, err := c.pool.Exec(ctx, q.sql, q.args...); err != nil {
			c.t.Fatalf("%.40s: %v", q.sql, err)
		}
	}
	c.objects.m[documents.OriginalKey(c.id, id)] = pdf
	c.docs = append(c.docs, id)
	return id
}

func (c *claim) pipeline() *pipeline.Pipeline {
	return &pipeline.Pipeline{Store: c.store, Objects: c.objects, PDFium: c.pdfium}
}

func (c *claim) classifier(model pipeline.ModelClient) *pipeline.Classifier {
	cfg, err := llm.DefaultConfig()
	if err != nil {
		c.t.Fatal(err)
	}
	return &pipeline.Classifier{Store: c.store, Objects: c.objects, Config: cfg, Model: model}
}

// prepared prepares every file in claim order.
func (c *claim) prepared() *claim {
	c.t.Helper()
	for _, d := range c.docs {
		if err := c.pipeline().PrepareFile(context.Background(), c.id, d); err != nil {
			c.t.Fatal(err)
		}
	}
	return c
}

func (c *claim) count(sql string, args ...any) int {
	c.t.Helper()
	var n int
	if err := c.pool.QueryRow(context.Background(), sql, append([]any{c.id}, args...)...).Scan(&n); err != nil {
		c.t.Fatal(err)
	}
	return n
}

func (c *claim) extractions() int {
	return c.count(`SELECT count(*) FROM extractions WHERE claim_id = $1`)
}

func TestPrepareFileStoresEachPageOnceAndMarksRepeats(t *testing.T) {
	repeated := fixtures.LinesPDF("SYNTHETIC TEST repeated line", "SYNTHETIC TEST repeated line", "SYNTHETIC TEST another line")
	// The same pages in a file with different bytes, so the claim can hold both.
	again := append(append([]byte(nil), repeated...), '\n')
	c := newClaim(t, repeated, again)
	ctx := context.Background()

	for range 2 { // the second run is a retry: the file is prepared, so nothing changes
		for _, d := range c.docs {
			if err := c.pipeline().PrepareFile(ctx, c.id, d); err != nil {
				t.Fatal(err)
			}
		}
	}
	if n := c.count(`SELECT count(*) FROM document_pages p JOIN documents d ON d.id = p.document_id WHERE d.claim_id = $1`); n != 6 {
		t.Fatalf("%d pages stored, want 6", n)
	}
	first, err := c.store.Pages(ctx, c.id, c.docs[0])
	if err != nil {
		t.Fatal(err)
	}
	if first[0].RepeatsPage != nil || first[1].RepeatsPage == nil || *first[1].RepeatsPage != 1 || *first[1].RepeatsDocumentID != c.docs[0] || first[2].RepeatsPage != nil {
		t.Errorf("the first file's repeats: %+v", first)
	}
	second, err := c.store.Pages(ctx, c.id, c.docs[1])
	if err != nil {
		t.Fatal(err)
	}
	if second[0].RepeatsDocumentID == nil || *second[0].RepeatsDocumentID != c.docs[0] || *second[0].RepeatsPage != 1 {
		t.Errorf("the second file's first page should repeat the first file's page 1: %+v", second[0])
	}
	if !first[0].HasTextLayer {
		t.Error("a page with a line of text should have a text layer")
	}
}

func TestClassifyThenGroupWritesEachOnce(t *testing.T) {
	c := newClaim(t, fixtures.TextPDF(3)).prepared()
	ctx := context.Background()
	model := &fakeModel{answer: bill}
	cl := c.classifier(model)

	for range 2 {
		if err := cl.ClassifyFile(ctx, c.id, c.docs[0]); err != nil {
			t.Fatal(err)
		}
	}
	if model.calls() != 3 || c.extractions() != 3 {
		t.Fatalf("%d calls, %d answers stored; want 3 and 3 (a retry asks nothing)", model.calls(), c.extractions())
	}
	if n := c.count(`SELECT count(*) FROM model_calls WHERE claim_id = $1 AND status = 'succeeded' AND response_object_key IS NOT NULL`); n != 3 {
		t.Errorf("%d succeeded model calls with a response, want 3", n)
	}
	for range 2 {
		if err := c.pipeline().GroupClaim(ctx, c.id); err != nil {
			t.Fatal(err)
		}
	}
	parts, err := c.store.Parts(ctx, c.id)
	if err != nil || len(parts) != 1 || parts[0].Type != "hospital_bill" || parts[0].FirstPage != 1 || parts[0].LastPage != 3 ||
		parts[0].DocumentNumber == nil || *parts[0].DocumentNumber != "B-1" {
		t.Fatalf("parts %+v, %v; want one hospital bill on pages 1 to 3", parts, err)
	}
}

func TestACrashAfterTheResponseCostsNoSecondCall(t *testing.T) {
	c := newClaim(t, fixtures.TextPDF(3)).prepared()
	ctx := context.Background()
	model := &fakeModel{answer: bill}
	cl := c.classifier(model)
	crash := errors.New("the worker was killed")
	crashed := false
	cl.AfterResponse = func(context.Context, string) error {
		// The second page's response is stored, then the step dies before committing it.
		if !crashed && model.calls() == 2 {
			crashed = true
			return crash
		}
		return nil
	}
	if err := cl.ClassifyFile(ctx, c.id, c.docs[0]); !errors.Is(err, crash) {
		t.Fatalf("the first attempt: %v, want the crash", err)
	}
	if c.extractions() != 1 {
		t.Fatalf("%d answers committed before the crash, want 1", c.extractions())
	}
	// The retry commits page 2 from its stored response and asks for page 3 only.
	if err := cl.ClassifyFile(ctx, c.id, c.docs[0]); err != nil {
		t.Fatal(err)
	}
	if model.calls() != 3 || c.extractions() != 3 {
		t.Fatalf("%d calls and %d answers, want 3 and 3: the stored response should have been reused", model.calls(), c.extractions())
	}
}

// clock is a fake clock whose sleep moves it.
type clock struct {
	mu     sync.Mutex
	now    time.Time
	sleeps []time.Duration
}

func (k *clock) Now() time.Time {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.now
}

func (k *clock) Sleep(_ context.Context, d time.Duration) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.sleeps = append(k.sleeps, d)
	k.now = k.now.Add(d)
	return nil
}

func TestARateLimitIsWaitedOutWithBackoff(t *testing.T) {
	c := newClaim(t, fixtures.TextPDF(1)).prepared()
	k := &clock{now: time.Now()}
	model := &fakeModel{answer: func(n int, req llm.Request) (llm.Response, error) {
		switch n {
		case 1:
			return llm.Response{}, fmt.Errorf("%w (429)", llm.ErrRateLimited)
		case 2:
			return llm.Response{}, fmt.Errorf("%w (503)", llm.ErrUnavailable)
		}
		return bill(n, req)
	}}
	cl := c.classifier(model)
	cl.Now, cl.Sleep = k.Now, k.Sleep
	if err := cl.ClassifyFile(context.Background(), c.id, c.docs[0]); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(k.sleeps) != fmt.Sprint([]time.Duration{2 * time.Second, 4 * time.Second}) {
		t.Errorf("waits %v, want 2s then 4s", k.sleeps)
	}
	if n := c.count(`SELECT attempts FROM model_calls WHERE claim_id = $1`); n != 3 {
		t.Errorf("the call's attempts are %d, want 3", n)
	}
	if c.extractions() != 1 {
		t.Errorf("%d answers stored, want 1", c.extractions())
	}
}

func TestAStalledClassificationGivesUpAfterTheBudgetAndResumes(t *testing.T) {
	c := newClaim(t, fixtures.TextPDF(2)).prepared()
	k := &clock{now: time.Now()}
	down := true
	model := &fakeModel{answer: func(n int, req llm.Request) (llm.Response, error) {
		if down {
			return llm.Response{}, fmt.Errorf("%w (503)", llm.ErrUnavailable)
		}
		return bill(n, req)
	}}
	cl := c.classifier(model)
	cl.Now, cl.Sleep, cl.StallBudget = k.Now, k.Sleep, 20*time.Minute

	err := cl.ClassifyFile(context.Background(), c.id, c.docs[0])
	if !errors.Is(err, pipeline.ErrStalled) || !errors.Is(err, llm.ErrUnavailable) {
		t.Fatalf("got %v, want ErrStalled wrapping the outage", err)
	}
	var slept time.Duration
	for _, d := range k.sleeps {
		if d > pipeline.MaxBackoff {
			t.Errorf("a wait of %v is over the %v cap", d, pipeline.MaxBackoff)
		}
		slept += d
	}
	if slept < 20*time.Minute || slept > 20*time.Minute+pipeline.MaxBackoff {
		t.Errorf("waited %v, want about the 20-minute budget", slept)
	}
	if c.extractions() != 0 {
		t.Errorf("%d answers stored, want none", c.extractions())
	}
	// The provider comes back: a later attempt takes the released call over and finishes.
	down = false
	if err := cl.ClassifyFile(context.Background(), c.id, c.docs[0]); err != nil {
		t.Fatal(err)
	}
	if c.extractions() != 2 {
		t.Errorf("%d answers stored after the outage, want 2", c.extractions())
	}
}

func TestTheDaysLimitIsNotWaitedOut(t *testing.T) {
	c := newClaim(t, fixtures.TextPDF(1)).prepared()
	k := &clock{now: time.Now()}
	model := &fakeModel{answer: func(int, llm.Request) (llm.Response, error) {
		return llm.Response{}, fmt.Errorf("%w: 500 of 500", llm.ErrDailyLimit)
	}}
	cl := c.classifier(model)
	cl.Now, cl.Sleep = k.Now, k.Sleep
	if err := cl.ClassifyFile(context.Background(), c.id, c.docs[0]); !errors.Is(err, llm.ErrDailyLimit) {
		t.Fatalf("got %v, want the daily limit", err)
	}
	if len(k.sleeps) != 0 || model.calls() != 1 {
		t.Errorf("%d waits and %d calls; the day's limit should end the step at once", len(k.sleeps), model.calls())
	}
}

func TestAnAnswerThatDoesNotDecodeIsStoredAndReadAsOther(t *testing.T) {
	c := newClaim(t, fixtures.TextPDF(2)).prepared()
	ctx := context.Background()
	model := &fakeModel{answer: func(n int, req llm.Request) (llm.Response, error) {
		if n == 1 {
			return llm.Response{Output: `{"page_type": "nonsense"}`, Stop: llm.StopEnd}, nil
		}
		return llm.Response{Output: `{"page_type":"hospital_bill"`, Stop: llm.StopMaxTokens, StopDetail: "MAX_TOKENS"}, nil
	}}
	cl := c.classifier(model)
	for range 2 {
		if err := cl.ClassifyFile(ctx, c.id, c.docs[0]); err != nil {
			t.Fatal(err)
		}
	}
	if model.calls() != 2 {
		t.Fatalf("%d calls, want 2: a bad answer is an answer, and a retry doesn't ask again", model.calls())
	}
	rows, err := c.store.Extractions(ctx, c.id, c.docs[0], jobs.JobPageClassification)
	if err != nil || len(rows) != 2 {
		t.Fatalf("%d answers, %v", len(rows), err)
	}
	if string(rows[0].Output) != "{}" || string(rows[1].Output) != "{}" {
		t.Errorf("a bad answer's output is %s and %s, want empty objects: nothing of the model's text is kept in the row", rows[0].Output, rows[1].Output)
	}
	if err := c.pipeline().GroupClaim(ctx, c.id); err != nil {
		t.Fatal(err)
	}
	parts, err := c.store.Parts(ctx, c.id)
	if err != nil || len(parts) != 1 || parts[0].Type != "other" || parts[0].LastPage != 2 {
		t.Fatalf("parts %+v, %v; want one part of type other", parts, err)
	}
}

func TestGroupingNeedsEveryPageClassified(t *testing.T) {
	c := newClaim(t, fixtures.TextPDF(2)).prepared()
	if err := c.pipeline().GroupClaim(context.Background(), c.id); !errors.Is(err, pipeline.ErrNotClassified) {
		t.Fatalf("got %v, want ErrNotClassified", err)
	}
	if n := c.count(`SELECT count(*) FROM document_parts p JOIN documents d ON d.id = p.document_id WHERE d.claim_id = $1`); n != 0 {
		t.Errorf("%d parts written for an unclassified claim", n)
	}
}

func TestAFileThatIsNotPreparedIsNotClassified(t *testing.T) {
	c := newClaim(t, fixtures.TextPDF(1))
	cl := c.classifier(&fakeModel{answer: bill})
	if err := cl.ClassifyFile(context.Background(), c.id, c.docs[0]); !errors.Is(err, pipeline.ErrNotPrepared) {
		t.Fatalf("got %v, want ErrNotPrepared", err)
	}
}

func TestAChangedObjectIsRefused(t *testing.T) {
	c := newClaim(t, fixtures.TextPDF(1))
	c.objects.m[documents.OriginalKey(c.id, c.docs[0])] = fixtures.TextPDF(2) // not the file that was checked
	if err := c.pipeline().PrepareFile(context.Background(), c.id, c.docs[0]); !errors.Is(err, pipeline.ErrObjectChanged) {
		t.Fatalf("got %v, want ErrObjectChanged", err)
	}
}

func TestBeginValidationAndFailClaimMoveTheStatus(t *testing.T) {
	c := newClaim(t, fixtures.TextPDF(1))
	ctx := context.Background()
	p := c.pipeline()
	for range 2 {
		if err := p.BeginValidation(ctx, c.id); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.FailClaim(ctx, c.id, claims.FailedStalled); err != nil {
		t.Fatal(err)
	}
	got, err := c.store.Get(ctx, c.id)
	if err != nil || got.Status != claims.StatusFailed {
		t.Fatalf("status %v, %v; want failed", got.Status, err)
	}
	ids, err := p.AcceptedFiles(ctx, c.id)
	if err != nil || len(ids) != 1 || ids[0] != c.docs[0] {
		t.Fatalf("accepted files %v, %v", ids, err)
	}
}
