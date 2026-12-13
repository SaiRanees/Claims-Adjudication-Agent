package extraction

import (
	"context"
	"errors"
	"fmt"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// JobClaimFacts copies a discharge summary's printed facts (week 4,
// session 1). It copies, as ADR 0015 requires: it doesn't match a diagnosis
// to a listed condition or judge a pre-existing disease. Those are the
// classifier's, with a code lookup beside them (week 5).
const JobClaimFacts = "claim_facts"

// ClaimFacts is claim_facts.v1: what one discharge summary prints, every
// value a string as printed or null. A stay row is a label as printed with
// its from and to dates as printed.
type ClaimFacts struct {
	DocumentNumber       *string   `json:"document_number"`
	PatientName          *string   `json:"patient_name"`
	HospitalRegistration *string   `json:"hospital_registration"`
	AdmissionDate        *string   `json:"admission_date"`
	DischargeDate        *string   `json:"discharge_date"`
	OnsetDate            *string   `json:"onset_date"`
	SurgeryDate          *string   `json:"surgery_date"`
	Diagnosis            *string   `json:"diagnosis"`
	Procedure            *string   `json:"procedure"`
	TreatingDoctor       *string   `json:"treating_doctor"`
	Accident             *string   `json:"accident"`
	Stay                 []StayRow `json:"stay"`
	History              *string   `json:"history"`
	InstructionLikeText  []string  `json:"instruction_like_text"`
}

// StayRow is one row of the stay table as printed.
type StayRow struct {
	Label string  `json:"label"`
	From  *string `json:"from"`
	To    *string `json:"to"`
}

// MaxFactsPages is the most pages of one discharge summary sent in one
// request. A longer one is an extraction failure for review.
const MaxFactsPages = 6

// FactsInput is one discharge summary to read: a part that Group typed as a
// discharge summary, with its pages from Prepare.
type FactsInput struct {
	Part Part
	// FileSHA256 names the uploaded file in the request (ADR 0014), and Photo says it is a
	// photo, as PageInput's does.
	FileSHA256 string
	Photo      bool
	// Pages are the part's pages, FirstPage to LastPage, in order.
	Pages []documents.Page
	// Admission is the claim's own admission date, which anchors a two-digit
	// year (ParseDate), as BillInput's does.
	Admission rules.Date
}

func (in FactsInput) check() error {
	p := in.Part
	switch {
	case p.Type != PageDischargeSummary:
		return fmt.Errorf("extraction: a %s isn't a discharge summary", p.Type)
	case p.FirstPage < 1 || p.LastPage < p.FirstPage || len(in.Pages) != p.LastPage-p.FirstPage+1:
		return fmt.Errorf("extraction: %s pages %d to %d with %d pages prepared", p.File, p.FirstPage, p.LastPage, len(in.Pages))
	case len(in.Pages) > MaxFactsPages:
		return fmt.Errorf("%w: a discharge summary of %d pages in %s, at most %d", ErrExtractionFailed, len(in.Pages), p.File, MaxFactsPages)
	}
	for i, pg := range in.Pages {
		if pg.Number != p.FirstPage+i {
			return fmt.Errorf("extraction: %s page %d prepared as page %d", p.File, p.FirstPage+i, pg.Number)
		}
	}
	return nil
}

// FactsRequest builds the request for one discharge summary: its pages
// merged into one PDF, named by the file's SHA-256, the pages and
// documents.RangeDerivation, as a line-items range is, then any notes as
// text parts, in order. Notes are a re-ask's. It has no tools, and no
// database ID, timestamp or row order (ADR 0017).
func FactsRequest(ctx context.Context, cfg llm.Config, in FactsInput, notes ...string) (llm.Request, error) {
	return FactsRequestSample(ctx, cfg, in, 0, notes...)
}

// FactsRequestSample is FactsRequest at a Sample index: 0 for every ordinary request,
// SecondSample for the second reading of a summary with a page that has no text layer
// (ADR 0028).
func FactsRequestSample(ctx context.Context, cfg llm.Config, in FactsInput, sample int, notes ...string) (llm.Request, error) {
	if err := in.check(); err != nil {
		return llm.Request{}, err
	}
	var pdfs [][]byte
	var pages []int
	for _, pg := range in.Pages {
		pdfs = append(pdfs, pg.PDF)
		pages = append(pages, pg.Number)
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
	return NewRequest(cfg, JobClaimFacts, parts, sample)
}

// ExtractFacts reads one discharge summary and checks what it copied. An
// answer that doesn't fit the schema gets one re-ask carrying the validation
// error (the line-items job's wording); a second failure, a stop for any
// reason but the end, or a max_tokens stop is the step failing, as an error
// wrapping ErrExtractionFailed. Any other error is the client's (a cassette
// miss, a rate limit). The result comes back with every attempt, even with
// an error.
func ExtractFacts(ctx context.Context, client Caller, cfg llm.Config, in FactsInput) (ExtractedFacts, error) {
	if err := in.check(); err != nil {
		return ExtractedFacts{}, err
	}
	var attempts []Attempt
	unfinished := func() ExtractedFacts { return ExtractedFacts{Part: in.Part, Attempts: attempts} }
	// read makes the request and, when its answer doesn't fit the schema, one re-ask, at
	// the Sample index given. Its error wraps ErrExtractionFailed when the answer can't be
	// had; any other is the client's.
	read := func(sample int) (ClaimFacts, error) {
		call := func(kind AttemptKind, notes ...string) (llm.Request, llm.Result, *Attempt, error) {
			req, err := FactsRequestSample(ctx, cfg, in, sample, notes...)
			if err != nil {
				return req, llm.Result{}, nil, err
			}
			hash, err := llm.RequestHash(req)
			if err != nil {
				return req, llm.Result{}, nil, err
			}
			attempts = append(attempts, Attempt{Kind: kind, First: in.Part.FirstPage, Last: in.Part.LastPage, Hash: hash, Sample: sample})
			a := &attempts[len(attempts)-1]
			res, err := client.Call(ctx, req)
			if err != nil {
				a.Outcome, a.Detail = "error", err.Error()
			}
			return req, res, a, err
		}
		failed := func(a *Attempt, what string, err error) error {
			return fmt.Errorf("%w: %s pages %d to %d, %s %s: %w", ErrExtractionFailed, in.Part.File, in.Part.FirstPage, in.Part.LastPage, what, a.Hash, err)
		}
		var facts ClaimFacts
		var notes []string
		for kind, what := AttemptFirst, "request"; ; kind, what = AttemptSchemaReask, "re-ask" {
			req, res, a, err := call(kind, notes...)
			if err != nil {
				return ClaimFacts{}, err
			}
			if res.Stop == llm.StopMaxTokens {
				a.Outcome = "max_tokens"
				return ClaimFacts{}, failed(a, what, errors.New("the answer ran out of output tokens"))
			}
			if err := res.Failed(); err != nil {
				a.Outcome, a.Detail = "stopped", err.Error()
				return ClaimFacts{}, failed(a, what, err)
			}
			derr := llm.Decode(req.Schema, res.Output, &facts)
			if derr == nil {
				a.Outcome = "ok"
				return facts, nil
			}
			a.Outcome, a.Detail = "schema_failure", derr.Error()
			if kind == AttemptSchemaReask {
				return ClaimFacts{}, failed(a, what, derr)
			}
			facts = ClaimFacts{}
			notes = []string{fmt.Sprintf(schemaReaskNote, reaskReason(derr))}
		}
	}
	facts, err := read(0)
	if err != nil {
		return unfinished(), err
	}
	out := AssembleFacts(in, facts)
	// A summary with a page that has no text layer is read a second time (ADR 0028): the
	// first reading's values are kept, and a difference, or a second reading that can't be
	// made, flags the summary for a person.
	if in.noTextLayer() {
		cmp := RangeComparison{First: in.Part.FirstPage, Last: in.Part.LastPage}
		again, err := read(SecondSample)
		switch {
		case errors.Is(err, ErrExtractionFailed):
			cmp.Unconfirmed = "the second pass failed"
		case err != nil:
			return unfinished(), err
		default:
			cmp.Differences = compareFacts(facts, again, in.Admission)
		}
		out.SecondPass = &SecondPass{Ranges: []RangeComparison{cmp}}
		if out.SecondPass.Disagrees() {
			out.Flags = append(out.Flags, FlagPassesDisagree)
		}
	}
	out.Attempts = attempts
	return out, nil
}

// noTextLayer reports whether any page of the summary has no text layer.
func (in FactsInput) noTextLayer() bool {
	for _, pg := range in.Pages {
		if !pg.HasTextLayer {
			return true
		}
	}
	return false
}
