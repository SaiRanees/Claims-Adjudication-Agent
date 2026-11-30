package extraction

import (
	"context"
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
	// FileSHA256 names the uploaded file in the request (ADR 0014).
	FileSHA256 string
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
		Origin:   &llm.Origin{FileSHA256: in.FileSHA256, Pages: pages, Derivation: documents.RangeDerivation},
	}}
	for _, n := range notes {
		parts = append(parts, llm.TextPart(n))
	}
	return NewRequest(cfg, JobClaimFacts, parts, 0)
}
