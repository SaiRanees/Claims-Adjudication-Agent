package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// Extractor reads a claim's bills and discharge summaries with a model, one part at a time
// (ADR 0017). It runs the same functions the eval does, jobs.ExtractBill and jobs.ExtractFacts,
// over a caller that keeps every response before it hands it back, so a retried step finds
// its finished requests stored and asks only for the rest.
type Extractor struct {
	Store   *claims.Store
	Objects Objects
	Config  llm.Config
	Model   ModelClient

	// CallTimeout, StallBudget, Now and Sleep default to the values the classifier uses, the
	// clock and a timer. Tests set them.
	CallTimeout time.Duration
	StallBudget time.Duration
	Now         func() time.Time
	Sleep       func(ctx context.Context, d time.Duration) error

	// AfterResponse, if set, runs once a request's response is stored and before the step goes
	// on: the point a crash must survive. A test uses it to fail the step there.
	AfterResponse func(ctx context.Context, requestHash string) error
}

func (x *Extractor) env() callEnv {
	e := callEnv{store: x.Store, objects: x.Objects, model: x.Model, callTimeout: DefaultCallTimeout,
		stallBudget: DefaultStallBudget, now: time.Now, sleep: sleepFor}
	if x.CallTimeout > 0 {
		e.callTimeout = x.CallTimeout
	}
	if x.StallBudget > 0 {
		e.stallBudget = x.StallBudget
	}
	if x.Now != nil {
		e.now = x.Now
	}
	if x.Sleep != nil {
		e.sleep = x.Sleep
	}
	return e
}

// sleepFor waits d, or until ctx ends.
func sleepFor(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// ExtractBill extracts one bill part's line items with the eval's function and commits one
// extractions row for each request the extraction made, each with its attempt's result, and
// the whole bill's checks on the rows that built it. A part that fails after its re-ask isn't
// an error: its rows and an audit event record why, and the claim goes on without it. A
// retried step finds its stored responses and its rows and asks and writes nothing twice.
func (x *Extractor) ExtractBill(ctx context.Context, claimID, partID uuid.UUID) error {
	ld := newLoader(x.Store, x.Objects, claimID)
	part, err := ld.part(ctx, partID, jobs.PageHospitalBill, jobs.PagePharmacyBill)
	if err != nil {
		return err
	}
	in, err := ld.billInput(ctx, part)
	if err != nil {
		return err
	}
	caller := newPartCaller(x.env(), claimID, jobs.JobLineItems, false, x.AfterResponse)
	got, err := jobs.ExtractBill(ctx, caller, x.Config, in)
	failed := errors.Is(err, jobs.ErrExtractionFailed)
	if err != nil && !failed {
		return err
	}
	used := billUsed(got, failed)
	var assembled any
	if !failed {
		assembled = billAssembled{Checks: got.Checks, Figures: got.Figures(), Reextraction: got.Reextraction, Lines: len(got.Lines), SecondPass: got.SecondPass}
	}
	rows, err := caller.rows(part, got.Attempts, used, assembled, func(s llm.Schema, out string) (json.RawMessage, error) {
		var li jobs.LineItems
		if err := llm.Decode(s, out, &li); err != nil {
			return nil, err
		}
		return json.Marshal(li)
	})
	if err != nil {
		return err
	}
	return x.save(ctx, claimID, part, jobs.JobLineItems, rows, got.Attempts, failed)
}

// ExtractFacts reads one discharge-summary part the same way.
func (x *Extractor) ExtractFacts(ctx context.Context, claimID, partID uuid.UUID) error {
	ld := newLoader(x.Store, x.Objects, claimID)
	part, err := ld.part(ctx, partID, jobs.PageDischargeSummary)
	if err != nil {
		return err
	}
	in, err := ld.factsInput(ctx, part)
	if err != nil {
		return err
	}
	caller := newPartCaller(x.env(), claimID, jobs.JobClaimFacts, false, x.AfterResponse)
	got, err := jobs.ExtractFacts(ctx, caller, x.Config, in)
	failed := errors.Is(err, jobs.ErrExtractionFailed)
	if err != nil && !failed {
		return err
	}
	used := make([]bool, len(got.Attempts))
	var assembled any
	if !failed && len(used) > 0 {
		// The last request of the first reading built the facts; a second reading (ADR 0028) did not.
		if i := lastFirstReading(got.Attempts); i >= 0 {
			used[i] = got.Attempts[i].Outcome == outcomeOK
		}
		assembled = factsAssembled{Checks: got.Checks, Flags: got.Flags, SecondPass: got.SecondPass}
	}
	rows, err := caller.rows(part, got.Attempts, used, assembled, func(s llm.Schema, out string) (json.RawMessage, error) {
		var cf jobs.ClaimFacts
		if err := llm.Decode(s, out, &cf); err != nil {
			return nil, err
		}
		return json.Marshal(cf)
	})
	if err != nil {
		return err
	}
	return x.save(ctx, claimID, part, jobs.JobClaimFacts, rows, got.Attempts, failed)
}

// save commits a part's rows, with the failure's audit event when the part failed.
func (x *Extractor) save(ctx context.Context, claimID uuid.UUID, part claims.PartRow, job string,
	rows []claims.ExtractionRow, attempts []jobs.Attempt, failed bool) error {
	var failure *claims.PartFailure
	if failed {
		failure = &claims.PartFailure{DocumentID: part.DocumentID, Job: job, FirstPage: part.FirstPage,
			LastPage: part.LastPage, Reason: failureCode(attempts)}
	}
	_, err := x.Store.SaveExtractions(ctx, claimID, rows, failure)
	return err
}

const outcomeOK = "ok"

// failureCode is the code an extraction that failed records: what the last request came to.
func failureCode(attempts []jobs.Attempt) string {
	if len(attempts) == 0 {
		return "unsupported"
	}
	switch attempts[len(attempts)-1].Outcome {
	case "schema_failure":
		return "schema"
	case "stopped":
		return "stopped"
	case "max_tokens":
		return "max_tokens"
	}
	return "unsupported"
}

// billAssembled is what a bill's whole-extraction checks record on the rows that built it.
type billAssembled struct {
	Checks       []jobs.Check       `json:"checks"`
	Figures      jobs.Figures       `json:"figures"`
	Reextraction *jobs.Reextraction `json:"reextraction,omitempty"`
	Lines        int                `json:"lines"`
	SecondPass   *jobs.SecondPass   `json:"second_pass,omitempty"`
}

// factsAssembled is the same for a discharge summary.
type factsAssembled struct {
	Checks     []jobs.Check     `json:"checks"`
	Flags      []string         `json:"flags"`
	SecondPass *jobs.SecondPass `json:"second_pass,omitempty"`
}

// billUsed says which attempts built the bill's lines: the answers of the extraction that
// counted, the first, or the re-extraction when it ran and didn't fail outright. An attempt
// that split a range, asked again or didn't fit the schema isn't one of them.
func billUsed(b jobs.ExtractedBill, failed bool) []bool {
	used := make([]bool, len(b.Attempts))
	if failed {
		return used
	}
	boundary := len(b.Attempts)
	for i, a := range b.Attempts {
		if a.Kind == jobs.AttemptReextraction {
			boundary = i
			break
		}
	}
	from, to := 0, boundary
	if b.Reextraction != nil && b.Reextraction.Failed == "" {
		from, to = boundary, len(b.Attempts)
	}
	for i := from; i < to; i++ {
		// The second pass over a page with no text layer (ADR 0028) built nothing.
		used[i] = b.Attempts[i].Sample == 0 && b.Attempts[i].Outcome == outcomeOK
	}
	return used
}

// recordedCall is a request a part's extraction made and the call behind it.
type recordedCall struct {
	call   claims.ModelCall
	schema llm.Schema
	output string // the response's text, which the part's rows decode
}

// partCaller is the jobs.Caller a part's extraction runs through. Live, it makes each request
// through the durable machinery (claim the call, ask unless the response is stored, store it).
// Stored-only, it serves a response from the calls that already succeeded and never asks a
// provider: a request with none is ErrNotStored. It remembers each call it served, so the
// part's rows can name them.
type partCaller struct {
	env           callEnv
	claimID       uuid.UUID
	step          string
	storedOnly    bool
	afterResponse func(ctx context.Context, requestHash string) error
	progress      time.Time
	calls         map[string]recordedCall
}

func newPartCaller(env callEnv, claimID uuid.UUID, step string, storedOnly bool,
	afterResponse func(ctx context.Context, requestHash string) error) *partCaller {
	return &partCaller{env: env, claimID: claimID, step: step, storedOnly: storedOnly,
		afterResponse: afterResponse, progress: env.now(), calls: map[string]recordedCall{}}
}

// Call implements jobs.Caller.
func (c *partCaller) Call(ctx context.Context, req llm.Request) (llm.Result, error) {
	hash, err := llm.RequestHash(req)
	if err != nil {
		return llm.Result{}, err
	}
	if c.storedOnly {
		res, call, err := c.env.stored(ctx, c.claimID, c.step, hash)
		if err != nil {
			return llm.Result{}, err
		}
		c.calls[hash] = recordedCall{call: call, schema: req.Schema, output: res.Output}
		return res, nil
	}
	res, call, err := c.env.respond(ctx, c.claimID, c.step, req, hash, &c.progress)
	if err != nil {
		return llm.Result{}, err
	}
	c.progress = c.env.now()
	c.calls[hash] = recordedCall{call: call, schema: req.Schema, output: res.Output}
	if c.afterResponse != nil {
		if err := c.afterResponse(ctx, hash); err != nil {
			return llm.Result{}, err
		}
	}
	return res, nil
}

// attemptChecks is what an extraction row records about its request, beside the checks of the
// whole extraction when the request is one that built it.
type attemptChecks struct {
	Kind      jobs.AttemptKind `json:"kind"`
	FirstPage int              `json:"first_page"`
	LastPage  int              `json:"last_page"`
	Outcome   string           `json:"outcome"`
	Detail    string           `json:"detail,omitempty"`
	// Sample is 1 for a request of the second pass over a page with no text layer (ADR 0028).
	Sample int `json:"sample,omitempty"`
	// Used: the answer is one the extraction's result was built from.
	Used      bool `json:"used"`
	Assembled any  `json:"assembled,omitempty"`
}

// rows builds one extractions row for each request the extraction made: its decoded answer
// when it decoded, and an empty object when it didn't, with the attempt's outcome. decode turns
// a response into the job's own type, encoded.
func (c *partCaller) rows(part claims.PartRow, attempts []jobs.Attempt, used []bool, assembled any,
	decode func(llm.Schema, string) (json.RawMessage, error)) ([]claims.ExtractionRow, error) {
	rows := make([]claims.ExtractionRow, 0, len(attempts))
	for i, a := range attempts {
		rec, ok := c.calls[a.Hash]
		if !ok {
			return nil, fmt.Errorf("request %s was made but has no recorded call", a.Hash)
		}
		row := claims.ExtractionRow{
			ClaimID: c.claimID, DocumentID: part.DocumentID, Job: c.step,
			SchemaVersion: rec.schema.ID + "." + rec.schema.Version, ModelCallID: rec.call.ID,
			FirstPage: a.First, LastPage: a.Last, Output: json.RawMessage(`{}`),
		}
		var err error
		if row.RequestHash, err = hashBytes(a.Hash); err != nil {
			return nil, err
		}
		if a.Outcome == outcomeOK {
			if row.Output, err = decode(rec.schema, rec.output); err != nil {
				return nil, fmt.Errorf("decoding request %s: %w", a.Hash, err)
			}
		}
		chk := attemptChecks{Kind: a.Kind, FirstPage: a.First, LastPage: a.Last, Outcome: a.Outcome,
			Detail: a.Detail, Used: used[i], Sample: a.Sample}
		if used[i] {
			chk.Assembled = assembled
		}
		if row.Checks, err = json.Marshal(chk); err != nil {
			return nil, fmt.Errorf("encoding request %s's checks: %w", a.Hash, err)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// lastFirstReading is the index of the last attempt of the first reading of a part, which is
// the last attempt with Sample 0, or -1.
func lastFirstReading(attempts []jobs.Attempt) int {
	for i := len(attempts) - 1; i >= 0; i-- {
		if attempts[i].Sample == 0 {
			return i
		}
	}
	return -1
}
