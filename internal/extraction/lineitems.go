package extraction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
	"github.com/SaiRanees/Claims-Adjudication-Agent/prompts"
)

// MaxRangePages is the most pages of one bill sent in one request.
const MaxRangePages = 4

// ErrExtractionFailed is a bill whose line items couldn't be extracted: a
// range's answer still didn't fit the schema after its re-ask, the model
// stopped for a reason other than finishing, or one page alone ran out of
// output tokens. Week 4's workflow marks the step failed.
var ErrExtractionFailed = errors.New("extraction: line-item extraction failed")

// BillInput is one bill to extract: a part that Group typed as a hospital
// or pharmacy bill, with its pages from Prepare.
type BillInput struct {
	Part Part
	// FileSHA256 names the uploaded file in each request (ADR 0014), and Photo says it is a
	// photo, as PageInput's does.
	FileSHA256 string
	Photo      bool
	// Pages are the part's pages, FirstPage to LastPage, in order.
	Pages []documents.Page
	// Admission anchors a two-digit year (ParseDate).
	Admission rules.Date
}

func (in BillInput) check() error {
	p := in.Part
	if p.Type != PageHospitalBill && p.Type != PagePharmacyBill {
		return fmt.Errorf("extraction: a %s isn't a bill", p.Type)
	}
	if p.FirstPage < 1 || p.LastPage < p.FirstPage || len(in.Pages) != p.LastPage-p.FirstPage+1 {
		return fmt.Errorf("extraction: %s pages %d to %d with %d pages prepared", p.File, p.FirstPage, p.LastPage, len(in.Pages))
	}
	for i, pg := range in.Pages {
		if pg.Number != p.FirstPage+i {
			return fmt.Errorf("extraction: %s page %d prepared as page %d", p.File, p.FirstPage+i, pg.Number)
		}
	}
	return nil
}

// page returns the bill's prepared page with the file's page number n.
func (in BillInput) page(n int) documents.Page { return in.Pages[n-in.Part.FirstPage] }

// Ranges splits the bill's pages into ranges of at most MaxRangePages, as
// the file's page numbers, first and last.
func (in BillInput) Ranges() [][2]int {
	var out [][2]int
	for first := in.Part.FirstPage; first <= in.Part.LastPage; first += MaxRangePages {
		out = append(out, [2]int{first, min(first+MaxRangePages-1, in.Part.LastPage)})
	}
	return out
}

// LineItemsSchema is the job's schema for a PDF of n pages: line_items.v1
// with each line's page an enum of "1" to "n". It is marshalled with
// sorted keys, so the same n always gives the same bytes and hash.
func LineItemsSchema(cfg llm.Config, n int) (llm.Schema, error) {
	if n < 1 || n > MaxRangePages {
		return llm.Schema{}, fmt.Errorf("extraction: a range of %d pages", n)
	}
	s, err := Schema(JobLineItems, cfg.Jobs[JobLineItems].SchemaVersion)
	if err != nil {
		return llm.Schema{}, err
	}
	var root map[string]any
	if err := json.Unmarshal(s.JSON, &root); err != nil {
		return llm.Schema{}, err
	}
	page, ok := dig(root, "properties", "lines", "items", "properties", "page")
	if !ok {
		return llm.Schema{}, errors.New("extraction: the line_items schema has no lines' page")
	}
	enum := make([]any, n)
	for i := range n {
		enum[i] = strconv.Itoa(i + 1)
	}
	page["enum"] = enum
	b, err := json.Marshal(root)
	if err != nil {
		return llm.Schema{}, err
	}
	s.JSON = b
	return s, nil
}

func dig(m map[string]any, keys ...string) (map[string]any, bool) {
	for _, k := range keys {
		next, ok := m[k].(map[string]any)
		if !ok {
			return nil, false
		}
		m = next
	}
	return m, true
}

// LineItemsRequest builds the request for one range of a bill, the file's
// pages first to last: the range's pages merged into one PDF, named by the
// file's SHA-256, the pages and documents.RangeDerivation, then any notes
// as text parts, in order. Notes are a re-ask's or a re-extraction's.
func LineItemsRequest(ctx context.Context, cfg llm.Config, in BillInput, first, last int, notes ...string) (llm.Request, error) {
	return LineItemsRequestSample(ctx, cfg, in, first, last, 0, notes...)
}

// LineItemsRequestSample is LineItemsRequest at a Sample index: 0 for every
// ordinary request, SecondSample for the second pass over a range with a page
// that has no text layer (ADR 0028).
func LineItemsRequestSample(ctx context.Context, cfg llm.Config, in BillInput, first, last, sample int, notes ...string) (llm.Request, error) {
	if err := in.check(); err != nil {
		return llm.Request{}, err
	}
	if first < in.Part.FirstPage || last > in.Part.LastPage || first > last {
		return llm.Request{}, fmt.Errorf("extraction: range %d to %d outside %s pages %d to %d",
			first, last, in.Part.File, in.Part.FirstPage, in.Part.LastPage)
	}
	var pdfs [][]byte
	var pages []int
	for n := first; n <= last; n++ {
		pdfs = append(pdfs, in.page(n).PDF)
		pages = append(pages, n)
	}
	merged, err := documents.MergePages(ctx, pdfs, documents.MergeDeadline)
	if err != nil {
		return llm.Request{}, err
	}
	parts := []llm.Part{{
		MIMEType: llm.MIMEPDF,
		Data:     merged,
		Origin:   &llm.Origin{FileSHA256: in.FileSHA256, Pages: pages, Derivation: derivation(documents.RangeDerivation, in.Photo)},
	}}
	for _, n := range notes {
		parts = append(parts, llm.TextPart(n))
	}
	j, ok := cfg.Jobs[JobLineItems]
	if !ok {
		return llm.Request{}, fmt.Errorf("extraction: no job %s in config", JobLineItems)
	}
	text, err := prompts.Load(JobLineItems, j.Provider, j.PromptVersion)
	if err != nil {
		return llm.Request{}, err
	}
	schema, err := LineItemsSchema(cfg, len(pages))
	if err != nil {
		return llm.Request{}, err
	}
	return cfg.BuildRequest(JobLineItems, llm.Prompt{ID: JobLineItems, Version: j.PromptVersion, Text: text}, schema, parts, sample)
}

// The notes a re-ask and a re-extraction carry. Their wording is part of
// each request's hash, so it changes only with a fresh recording.
const (
	schemaReaskNote = "Your previous answer to this request didn't fit the response schema: %s. " +
		"Answer again with JSON that fits the response schema, following the instructions."
	invalidJSONReason = "it wasn't valid JSON"
	grossReaskNote    = "The charge lines you copied from this bill add up to %s, but the bill prints a gross total of %s. " +
		"Copy the bill again: every charge line exactly as printed, once each, leaving out subtotals, " +
		"carried-forward rows, payments and the totals, and the totals as printed."
	netReaskNote = "The bill's gross total %s less its discount %s is %s, but you copied a net total of %s. " +
		"Copy the bill again: every charge line exactly as printed, and the gross total, discount and net total as printed."
)

// reaskReason is the validation error a re-ask names. A JSON syntax error
// is named by a fixed phrase, so the re-ask's hash doesn't depend on
// encoding/json's wording; the schema errors are llm.Decode's own.
func reaskReason(err error) string {
	var syn *json.SyntaxError
	if errors.As(err, &syn) || errors.Is(err, io.ErrUnexpectedEOF) {
		return invalidJSONReason
	}
	return err.Error()
}

// AttemptKind says why a request was made.
type AttemptKind string

// The attempt kinds.
const (
	AttemptFirst        AttemptKind = "first"
	AttemptSchemaReask  AttemptKind = "schema_reask"
	AttemptReextraction AttemptKind = "totals_reextraction"
)

// Attempt is one request for one range, and what came of it.
type Attempt struct {
	Kind  AttemptKind `json:"kind"`
	First int         `json:"first_page"`
	Last  int         `json:"last_page"`
	Hash  string      `json:"hash"`
	// Sample is 0 for the ordinary requests and SecondSample for the second pass over a
	// page with no text layer (ADR 0028). It is left out when 0, so every stored attempt
	// keeps its bytes.
	Sample int `json:"sample,omitempty"`
	// Outcome is ok, schema_failure, max_tokens, stopped or error; Detail
	// says more.
	Outcome string `json:"outcome"`
	Detail  string `json:"detail,omitempty"`
}

// RangeAnswer is one range's decoded answer, its pages as the file's.
type RangeAnswer struct {
	First, Last int
	Items       LineItems
}

// extractor carries one bill's extraction and every attempt it makes.
type extractor struct {
	client   Caller
	cfg      llm.Config
	in       BillInput
	attempts []Attempt
	// sample is the Sample index of the requests it makes.
	sample int
}

// call makes one request and records it. An error is the client's: a
// cassette miss, a rate limit, an unavailable provider.
func (x *extractor) call(ctx context.Context, kind AttemptKind, first, last int, notes []string) (llm.Request, llm.Result, *Attempt, error) {
	req, err := LineItemsRequestSample(ctx, x.cfg, x.in, first, last, x.sample, notes...)
	if err != nil {
		return req, llm.Result{}, nil, err
	}
	hash, err := llm.RequestHash(req)
	if err != nil {
		return req, llm.Result{}, nil, err
	}
	x.attempts = append(x.attempts, Attempt{Kind: kind, First: first, Last: last, Hash: hash, Sample: x.sample})
	a := &x.attempts[len(x.attempts)-1]
	res, err := x.client.Call(ctx, req)
	if err != nil {
		a.Outcome, a.Detail = "error", err.Error()
		return req, res, a, err
	}
	return req, res, a, nil
}

// extractRange asks for one range. A max_tokens stop splits the range in
// half and asks for each half, down to one page. An answer that doesn't
// fit the schema gets one re-ask carrying the validation error. kind is
// first or a re-extraction, with its note.
func (x *extractor) extractRange(ctx context.Context, kind AttemptKind, first, last int, notes []string) ([]RangeAnswer, error) {
	req, res, a, err := x.call(ctx, kind, first, last, notes)
	if err != nil {
		return nil, err
	}
	if res.Stop == llm.StopMaxTokens {
		a.Outcome = "max_tokens"
		if first == last {
			return nil, fmt.Errorf("%w: %s page %d alone ran out of output tokens (request %s)", ErrExtractionFailed, x.in.Part.File, first, a.Hash)
		}
		mid := first + (last-first+1)/2 - 1
		lo, err := x.extractRange(ctx, kind, first, mid, notes)
		if err != nil {
			return nil, err
		}
		hi, err := x.extractRange(ctx, kind, mid+1, last, notes)
		if err != nil {
			return nil, err
		}
		return append(lo, hi...), nil
	}
	if err := res.Failed(); err != nil {
		a.Outcome, a.Detail = "stopped", err.Error()
		return nil, fmt.Errorf("%w: %s pages %d to %d, request %s: %w", ErrExtractionFailed, x.in.Part.File, first, last, a.Hash, err)
	}
	var out LineItems
	derr := llm.Decode(req.Schema, res.Output, &out)
	if derr == nil {
		a.Outcome = "ok"
		return []RangeAnswer{{First: first, Last: last, Items: out}}, nil
	}
	a.Outcome, a.Detail = "schema_failure", derr.Error()
	reask := append(append([]string(nil), notes...), fmt.Sprintf(schemaReaskNote, reaskReason(derr)))
	req, res, a, err = x.call(ctx, AttemptSchemaReask, first, last, reask)
	if err != nil {
		return nil, err
	}
	if err := res.Failed(); err != nil {
		a.Outcome, a.Detail = "stopped", err.Error()
		return nil, fmt.Errorf("%w: %s pages %d to %d, re-ask %s: %w", ErrExtractionFailed, x.in.Part.File, first, last, a.Hash, err)
	}
	if err := llm.Decode(req.Schema, res.Output, &out); err != nil {
		a.Outcome, a.Detail = "schema_failure", err.Error()
		return nil, fmt.Errorf("%w: %s pages %d to %d, re-ask %s: %w", ErrExtractionFailed, x.in.Part.File, first, last, a.Hash, err)
	}
	a.Outcome = "ok"
	return []RangeAnswer{{First: first, Last: last, Items: out}}, nil
}

// extractAll asks for every range of the bill, in page order.
func (x *extractor) extractAll(ctx context.Context, kind AttemptKind, notes []string) ([]RangeAnswer, error) {
	var answers []RangeAnswer
	for _, r := range x.in.Ranges() {
		a, err := x.extractRange(ctx, kind, r[0], r[1], notes)
		if err != nil {
			return nil, err
		}
		answers = append(answers, a...)
	}
	return answers, nil
}

// ExtractBill extracts one bill's line items and checks them. Each range
// is asked for in turn; the answers are stitched in page order, parsed and
// checked (Assemble). A totals mismatch gets one re-extraction of the
// whole bill, naming both figures; if that still doesn't add up, its lines
// are flagged, with the first extraction's figures kept beside them.
//
// The bill comes back with every attempt even with an error. An error
// wrapping ErrExtractionFailed is the step failing; any other is the
// client's (a cassette miss, a rate limit) and leaves the bill unfinished.
func ExtractBill(ctx context.Context, client Caller, cfg llm.Config, in BillInput) (ExtractedBill, error) {
	if err := in.check(); err != nil {
		return ExtractedBill{}, err
	}
	x := &extractor{client: client, cfg: cfg, in: in}
	answers, err := x.extractAll(ctx, AttemptFirst, nil)
	if err != nil {
		return ExtractedBill{Part: in.Part, Attempts: x.attempts}, err
	}
	bill := Assemble(in, answers)
	note := totalsNote(bill)
	if note == "" {
		return x.finish(ctx, bill, answers, AttemptFirst, nil)
	}
	first := bill.Figures()
	again, err := x.extractAll(ctx, AttemptReextraction, []string{note})
	switch {
	case errors.Is(err, ErrExtractionFailed):
		// The re-extraction failed outright: keep the first answer, whose
		// totals don't add up, and flag its lines.
		bill.flagLines()
		bill.Reextraction = &Reextraction{First: first, Failed: err.Error()}
		return x.finish(ctx, bill, answers, AttemptFirst, nil)
	case err != nil:
		return ExtractedBill{Part: in.Part, Attempts: x.attempts}, err
	}
	bill = Assemble(in, again)
	bill.Reextraction = &Reextraction{First: first}
	if totalsNote(bill) != "" {
		bill.flagLines()
	}
	return x.finish(ctx, bill, again, AttemptReextraction, []string{note})
}

// finish records the bill's attempts and, when a range of it includes a page
// with no text layer, reads that range a second time (ADR 0028). answers are the
// final extraction's, and kind and notes the requests that made them.
func (x *extractor) finish(ctx context.Context, bill ExtractedBill, answers []RangeAnswer, kind AttemptKind, notes []string) (ExtractedBill, error) {
	if err := x.secondPass(ctx, &bill, answers, kind, notes); err != nil {
		return ExtractedBill{Part: x.in.Part, Attempts: x.attempts}, err
	}
	bill.Attempts = x.attempts
	return bill, nil
}

// noTextLayer reports whether any page of the range has no text layer.
func (in BillInput) noTextLayer(first, last int) bool {
	for n := first; n <= last; n++ {
		if !in.page(n).HasTextLayer {
			return true
		}
	}
	return false
}

// secondPass repeats the bill's final extraction, at Sample 1, over each of its
// ranges that include a page with no text layer, and compares the answers. It
// keeps the first pass's values, flags the lines that differ, and never starts a
// re-extraction or checks totals of its own. A second pass that fails for any
// reason of its own leaves its range unconfirmed, which counts as a
// disagreement; an error that isn't the extraction's (a cassette miss, a rate
// limit) is the client's and is returned.
func (x *extractor) secondPass(ctx context.Context, bill *ExtractedBill, answers []RangeAnswer, kind AttemptKind, notes []string) error {
	var sp SecondPass
	x.sample = SecondSample
	defer func() { x.sample = 0 }()
	for _, r := range x.in.Ranges() {
		if !x.in.noTextLayer(r[0], r[1]) {
			continue
		}
		cmp := RangeComparison{First: r[0], Last: r[1]}
		again, err := x.extractRange(ctx, kind, r[0], r[1], notes)
		switch {
		case errors.Is(err, ErrExtractionFailed):
			cmp.Unconfirmed = "the second pass failed"
			for _, l := range viewOf(answers, r[0], r[1]).lines {
				bill.Lines[l.index].Flags = append(bill.Lines[l.index].Flags, FlagPassesDisagree)
			}
		case err != nil:
			return err
		default:
			names, flagged := compareRange(viewOf(answers, r[0], r[1]), viewOf(again, r[0], r[1]), x.in.Admission)
			cmp.Differences = names
			for _, i := range flagged {
				bill.Lines[i].Flags = append(bill.Lines[i].Flags, FlagPassesDisagree)
			}
		}
		sp.Ranges = append(sp.Ranges, cmp)
	}
	if len(sp.Ranges) > 0 {
		bill.SecondPass = &sp
	}
	return nil
}

// totalsNote is the re-extraction's note for a bill whose totals don't
// add up, naming both figures, or "" when they do or can't be compared.
func totalsNote(b ExtractedBill) string {
	f := b.Figures()
	switch {
	case f.LinesSum != nil && f.Gross != nil && *f.LinesSum != f.Gross.Paise:
		return fmt.Sprintf(grossReaskNote, FormatPaise(*f.LinesSum), f.Gross.Printed)
	case f.Gross != nil && f.Net != nil:
		var disc int64
		discPrinted := "0.00"
		if f.Discount != nil {
			disc, discPrinted = f.Discount.Paise, f.Discount.Printed
		}
		if want := f.Gross.Paise - disc; want != f.Net.Paise {
			return fmt.Sprintf(netReaskNote, f.Gross.Printed, discPrinted, FormatPaise(want), f.Net.Printed)
		}
	}
	return ""
}
