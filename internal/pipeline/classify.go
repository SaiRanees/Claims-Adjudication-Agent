package pipeline

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// ModelClient makes a model call; *llm.Client provides it. The workflow's worker passes a
// live client. Tests pass a replay client that counts its calls.
type ModelClient interface {
	Call(ctx context.Context, req llm.Request) (llm.Result, error)
}

// The retry budget for a classification that the model's limits or availability hold up
// (docs/plan/week-4.md, session 6).
const (
	// DefaultCallTimeout bounds one model call, rate limiter's wait included.
	DefaultCallTimeout = 5 * time.Minute
	// DefaultStallBudget is how long a file's classification may go without a page finishing
	// before the step gives up: about an hour of 429s or 503s.
	DefaultStallBudget = time.Hour
	// MaxBackoff is the longest wait between tries.
	MaxBackoff = 5 * time.Minute
	// minBackoff is the first wait.
	minBackoff = 2 * time.Second
	// staleMargin is added to the call timeout to get when a started model call can no
	// longer be running.
	staleMargin = time.Minute
)

// ErrStalled: a file's classification made no progress for the stall budget, held up by the
// provider's rate limit or availability.
var ErrStalled = errors.New("classification made no progress for the stall budget")

// stepClassifyPage names the model_calls rows of page classification.
const stepClassifyPage = "page_classification"

// Classifier classifies a file's pages with a model, one request per page, and commits each
// answer as it lands, so a retried step resumes where the last attempt stopped and never
// pays for a page twice.
type Classifier struct {
	Store   *claims.Store
	Objects Objects
	Config  llm.Config
	Model   ModelClient

	// CallTimeout, StallBudget, Now and Sleep default to the values above, the clock and a
	// timer. Tests set them.
	CallTimeout time.Duration
	StallBudget time.Duration
	Now         func() time.Time
	Sleep       func(ctx context.Context, d time.Duration) error

	// AfterResponse, if set, runs once a page's response is stored and before its answer is
	// committed: the point a crash must survive. A test uses it to fail the step there.
	AfterResponse func(ctx context.Context, requestHash string) error
}

func (c *Classifier) callTimeout() time.Duration {
	if c.CallTimeout > 0 {
		return c.CallTimeout
	}
	return DefaultCallTimeout
}

func (c *Classifier) stallBudget() time.Duration {
	if c.StallBudget > 0 {
		return c.StallBudget
	}
	return DefaultStallBudget
}

func (c *Classifier) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Classifier) sleep(ctx context.Context, d time.Duration) error {
	if c.Sleep != nil {
		return c.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// backoff is the wait before try n (from 0): 2 seconds, doubling, up to MaxBackoff.
func backoff(n int) time.Duration {
	d := minBackoff
	for range n {
		d *= 2
		if d >= MaxBackoff {
			return MaxBackoff
		}
	}
	return d
}

// placeholderPDF stands in for a page's bytes where only the request's hash is wanted: the
// hash covers a file part's origin, never its bytes (ADR 0014), so a page that is already
// answered needs no split.
var placeholderPDF = []byte("%PDF-placeholder")

// ClassifyFile classifies each page of an accepted, prepared file that has no stored
// answer, with the request the eval builds for it. For each page it:
//
//  1. claims the page's model_calls row (a stored response is reused, a stale or failed
//     call taken over);
//  2. calls the model, unless a response is stored;
//  3. makes the response durable: the response object, then the row marked succeeded;
//  4. commits the answer as an extractions row.
//
// A crash between 3 and 4 costs nothing: the next attempt finds the stored response and
// commits the answer without calling again. A 429 or 503 is waited out with backoff, and
// the step gives up with ErrStalled after the stall budget passes with no page finishing.
// The day's limit isn't waited out: llm.ErrDailyLimit comes back at once.
func (c *Classifier) ClassifyFile(ctx context.Context, claimID, documentID uuid.UUID) error {
	pl := Pipeline{Store: c.Store, Objects: c.Objects}
	doc, err := pl.acceptedFile(ctx, claimID, documentID)
	if err != nil {
		return err
	}
	rows, err := c.Store.Pages(ctx, claimID, documentID)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return fmt.Errorf("file %s: %w", documentID, ErrNotPrepared)
	}
	answers, err := c.Store.Extractions(ctx, claimID, documentID, jobs.JobPageClassification)
	if err != nil {
		return err
	}
	answered := map[string]bool{}
	for _, a := range answers {
		answered[hex.EncodeToString(a.RequestHash[:])] = true
	}

	type pending struct {
		in   jobs.PageInput
		hash string
	}
	var todo []pending
	for _, row := range rows {
		in := pageInput(doc, row)
		probe := in
		probe.Page.PDF = placeholderPDF
		req, err := jobs.ClassificationRequest(c.Config, probe, 0)
		if err != nil {
			return fmt.Errorf("building page %d's request: %w", row.PageNumber, err)
		}
		hash, err := llm.RequestHash(req)
		if err != nil {
			return fmt.Errorf("hashing page %d's request: %w", row.PageNumber, err)
		}
		if !answered[hash] {
			todo = append(todo, pending{in: in, hash: hash})
		}
	}
	if len(todo) == 0 {
		return nil
	}

	data, err := readPDF(ctx, c.Objects, doc)
	if err != nil {
		return err
	}
	split, err := documents.SplitPages(ctx, data, documents.SplitDeadline)
	if err != nil {
		return fmt.Errorf("splitting file %s: %w", documentID, err)
	}
	if len(split) != len(rows) {
		return fmt.Errorf("file %s: split into %d pages, %d stored: %w", documentID, len(split), len(rows), ErrObjectChanged)
	}
	progress := c.now()
	for _, t := range todo {
		in := t.in
		in.Page.PDF = split[in.ID.Page-1]
		req, err := jobs.ClassificationRequest(c.Config, in, 0)
		if err != nil {
			return fmt.Errorf("building page %d's request: %w", in.ID.Page, err)
		}
		if err := c.classifyPage(ctx, claimID, documentID, in, req, t.hash, &progress); err != nil {
			return err
		}
		progress = c.now()
	}
	return nil
}

// classifyPage gets one page's response and commits its answer.
func (c *Classifier) classifyPage(ctx context.Context, claimID, documentID uuid.UUID, in jobs.PageInput,
	req llm.Request, hash string, progress *time.Time) error {
	res, call, err := c.respond(ctx, claimID, req, hash, progress)
	if err != nil {
		return err
	}
	if c.AfterResponse != nil {
		if err := c.AfterResponse(ctx, hash); err != nil {
			return err
		}
	}
	row := claims.ExtractionRow{
		ClaimID: claimID, DocumentID: documentID, Job: jobs.JobPageClassification,
		SchemaVersion: req.Schema.ID + "." + req.Schema.Version, ModelCallID: call.ID,
		FirstPage: in.ID.Page, LastPage: in.ID.Page,
	}
	row.RequestHash, err = hashBytes(hash)
	if err != nil {
		return err
	}
	// A stop or a schema failure is an answer: it is stored and read as a page of type
	// other, as the eval reads it, and the retry doesn't ask again.
	_, decoded, derr := jobs.DecodeClassification(req, in, res)
	checks := classificationChecks{Decoded: derr == nil}
	if derr == nil {
		if row.Output, err = json.Marshal(decoded); err != nil {
			return fmt.Errorf("encoding page %d's answer: %w", in.ID.Page, err)
		}
	} else {
		row.Output = json.RawMessage(`{}`)
		checks.Reason = "schema"
		if errors.Is(derr, llm.ErrStopped) {
			checks.Reason = "stopped"
		}
	}
	if row.Checks, err = json.Marshal(checks); err != nil {
		return fmt.Errorf("encoding page %d's checks: %w", in.ID.Page, err)
	}
	if _, err := c.Store.SaveExtraction(ctx, row); err != nil {
		return err
	}
	return nil
}

// respond returns a page's response and its model call, waiting out a rate limit or an
// unavailable provider until the stall budget, counted from the last page that finished,
// runs out.
func (c *Classifier) respond(ctx context.Context, claimID uuid.UUID, req llm.Request, hash string,
	progress *time.Time) (llm.Result, claims.ModelCall, error) {
	for try := 0; ; try++ {
		res, call, err := c.respondOnce(ctx, claimID, req, hash)
		if err == nil {
			return res, call, nil
		}
		if !transient(ctx, err) {
			return llm.Result{}, claims.ModelCall{}, err
		}
		if c.now().Sub(*progress) >= c.stallBudget() {
			return llm.Result{}, claims.ModelCall{}, fmt.Errorf("%w: %w", ErrStalled, err)
		}
		if err := c.sleep(ctx, backoff(try)); err != nil {
			return llm.Result{}, claims.ModelCall{}, err
		}
	}
}

// transient reports whether waiting and trying again can help: a rate limit, an unavailable
// provider, another attempt's call still in flight, or this call's own timeout. A cancelled
// step isn't transient: it ends.
func transient(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	return errors.Is(err, llm.ErrRateLimited) || errors.Is(err, llm.ErrUnavailable) ||
		errors.Is(err, claims.ErrCallInFlight) || errors.Is(err, context.DeadlineExceeded)
}

// respondOnce makes one try at a page's response.
func (c *Classifier) respondOnce(ctx context.Context, claimID uuid.UUID, req llm.Request, hash string) (llm.Result, claims.ModelCall, error) {
	key, err := callKey(claimID, req, hash)
	if err != nil {
		return llm.Result{}, claims.ModelCall{}, err
	}
	call, disp, err := c.Store.ClaimModelCall(ctx, key, c.callTimeout()+staleMargin)
	if err != nil {
		return llm.Result{}, claims.ModelCall{}, err
	}
	if disp == claims.CallStored {
		res, err := c.readResponse(ctx, call, hash)
		return res, call, err
	}

	// This attempt owns the call. Whatever stops it before a response is stored releases the
	// row, with a context that outlives a cancelled attempt, so the next try needn't wait.
	release := func(cause error) {
		_ = c.Store.ReleaseModelCall(context.WithoutCancel(ctx), call.ID, call.Attempts, errorCode(cause))
	}
	callCtx, cancel := context.WithTimeout(ctx, c.callTimeout())
	start := c.now()
	res, err := c.Model.Call(callCtx, req)
	cancel()
	if err != nil {
		release(err)
		return llm.Result{}, claims.ModelCall{}, err
	}
	elapsed := c.now().Sub(start)

	// Durable first: the response object, then the row marked succeeded. The answer is
	// committed after both.
	stored := storedResponse{Output: res.Output, Stop: res.Stop, StopDetail: res.StopDetail,
		Usage: res.Usage, ModelVersion: res.ModelVersion}
	body, err := json.Marshal(stored)
	if err != nil {
		release(err)
		return llm.Result{}, claims.ModelCall{}, fmt.Errorf("encoding the response: %w", err)
	}
	objectKey := responseKey(claimID, hash, call.Attempts)
	if err := c.Objects.Put(ctx, objectKey, "application/json", bytes.NewReader(body), int64(len(body))); err != nil {
		release(err)
		return llm.Result{}, claims.ModelCall{}, fmt.Errorf("storing the response: %w", err)
	}
	done, won, err := c.Store.CompleteModelCall(ctx, claimID, call.ID, claims.ModelCallDone{
		ResponseKey: objectKey, InputTokens: res.Usage.InputTokens,
		OutputTokens: res.Usage.OutputTokens + res.Usage.ThinkingTokens, CachedInputTokens: res.Usage.CachedInputTokens,
		CostMicros: res.CostMicros, LatencyMS: elapsed.Milliseconds(),
	})
	if err != nil {
		// A no-op if the row did commit as succeeded: only a started row is released.
		release(err)
		return llm.Result{}, claims.ModelCall{}, err
	}
	if !won {
		// Another attempt succeeded first: its response is the one on record.
		res, err := c.readResponse(ctx, done, hash)
		return res, done, err
	}
	return llm.Result{Response: stored.response(), Hash: hash, CostMicros: res.CostMicros}, done, nil
}

// readResponse reads the response a succeeded call stored.
func (c *Classifier) readResponse(ctx context.Context, call claims.ModelCall, hash string) (llm.Result, error) {
	if call.ResponseKey == nil {
		return llm.Result{}, fmt.Errorf("model call %s succeeded with no response object", call.ID)
	}
	body, err := c.Objects.Open(ctx, *call.ResponseKey)
	if err != nil {
		return llm.Result{}, fmt.Errorf("opening model call %s's response: %w", call.ID, err)
	}
	defer func() { _ = body.Close() }()
	b, err := io.ReadAll(io.LimitReader(body, maxResponseBytes+1))
	if err != nil {
		return llm.Result{}, fmt.Errorf("reading model call %s's response: %w", call.ID, err)
	}
	if len(b) > maxResponseBytes {
		return llm.Result{}, fmt.Errorf("model call %s's response is over %d bytes", call.ID, maxResponseBytes)
	}
	var stored storedResponse
	if err := json.Unmarshal(b, &stored); err != nil {
		return llm.Result{}, fmt.Errorf("decoding model call %s's response: %w", call.ID, err)
	}
	return llm.Result{Response: stored.response(), Hash: hash, Replayed: true}, nil
}

// maxResponseBytes bounds a stored response a step reads back.
const maxResponseBytes = 4 << 20

// storedResponse is a model's answer as the object store keeps it.
type storedResponse struct {
	Output       string         `json:"output"`
	Stop         llm.StopReason `json:"stop"`
	StopDetail   string         `json:"stop_detail"`
	Usage        llm.Usage      `json:"usage"`
	ModelVersion string         `json:"model_version"`
}

func (s storedResponse) response() llm.Response {
	return llm.Response{Output: s.Output, Stop: s.Stop, StopDetail: s.StopDetail, Usage: s.Usage, ModelVersion: s.ModelVersion}
}

// responseKey is where an attempt keeps a call's response: by claim, step, request hash and
// attempt, so two attempts never overwrite each other's.
func responseKey(claimID uuid.UUID, hash string, attempt int32) string {
	return fmt.Sprintf("claims/%s/model-calls/%s/%s-%d.json", claimID, stepClassifyPage, hash, attempt)
}

// callKey is the model call's identity for a request.
func callKey(claimID uuid.UUID, req llm.Request, hash string) (claims.ModelCallKey, error) {
	sum, err := llm.Summarize(req)
	if err != nil {
		return claims.ModelCallKey{}, err
	}
	k := claims.ModelCallKey{ClaimID: claimID, Step: stepClassifyPage, Provider: req.Provider, Model: req.Model}
	if k.RequestHash, err = hashBytes(hash); err != nil {
		return claims.ModelCallKey{}, err
	}
	if k.PromptHash, err = hashBytes(sum.Prompt.SHA256); err != nil {
		return claims.ModelCallKey{}, err
	}
	return k, nil
}

// hashBytes reads a lower-case hex SHA-256.
func hashBytes(h string) ([32]byte, error) {
	var out [32]byte
	b, err := hex.DecodeString(h)
	if err != nil || len(b) != len(out) {
		return out, fmt.Errorf("%q isn't a SHA-256", h)
	}
	copy(out[:], b)
	return out, nil
}

// errorCode is the code a released model call records for what stopped it.
func errorCode(err error) string {
	switch {
	case errors.Is(err, llm.ErrRateLimited):
		return "rate_limited"
	case errors.Is(err, llm.ErrUnavailable):
		return "unavailable"
	case errors.Is(err, llm.ErrDailyLimit):
		return "daily_limit"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "error"
	}
}
