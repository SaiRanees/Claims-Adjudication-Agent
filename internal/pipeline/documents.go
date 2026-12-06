package pipeline

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
)

// ErrNoDocumentsWait: a claim needs documents asked for and the Pipeline has no wait. A test or
// a worker that forgets DOCUMENTS_WAIT fails here instead of waiting the default (ADR 0025).
var ErrNoDocumentsWait = errors.New("the pipeline has no wait for requested documents")

// DefaultDocumentsWait is DOCUMENTS_WAIT's default: 15 days, matching the wording's fifteen-day
// limit for submitting a claim (clause 28.2, page 17). It is a product choice, not a rule of
// the wording.
const DefaultDocumentsWait = 15 * 24 * time.Hour

// DocumentsAsk is what the RequestDocuments step tells the workflow: whether the claim was
// asked, for which page types, and how long to wait. Small values only (rule 4).
type DocumentsAsk struct {
	Asked       bool     `json:"asked"`
	Types       []string `json:"types,omitempty"`
	WaitSeconds int32    `json:"waitSeconds,omitempty"`
}

// RequestDocuments is the one ask a claim gets after grouping (ADR 0025). It looks at the
// parts' types and the claimed amount only, so it needs no model and no draft. A claim that
// already has its request returns it unchanged, so a retried step finds the wait it first
// stored. A claim with every gating document is marked complete and not asked. Anything else
// is asked: the request, its audit event and the move to awaiting_documents commit together.
func (p *Pipeline) RequestDocuments(ctx context.Context, claimID uuid.UUID) (DocumentsAsk, error) {
	if req, ok, err := p.Store.DocumentRequest(ctx, claimID); err != nil {
		return DocumentsAsk{}, err
	} else if ok {
		return askOf(req), nil
	}
	missing, err := p.missingDocuments(ctx, claimID)
	if err != nil {
		return DocumentsAsk{}, err
	}
	if len(missing) == 0 {
		if _, err := p.Store.MarkDocumentsComplete(ctx, claimID, false); err != nil {
			return DocumentsAsk{}, err
		}
		return DocumentsAsk{}, nil
	}
	if p.DocumentsWait <= 0 {
		return DocumentsAsk{}, fmt.Errorf("claim %s is missing %v: %w", claimID, missing, ErrNoDocumentsWait)
	}
	types := make([]string, len(missing))
	for i, t := range missing {
		types[i] = string(t)
	}
	req, _, err := p.Store.RequestDocuments(ctx, claimID, types, p.DocumentsWait)
	if err != nil {
		return DocumentsAsk{}, err
	}
	return askOf(req), nil
}

func askOf(r claims.DocumentRequest) DocumentsAsk {
	return DocumentsAsk{Asked: true, Types: r.Types, WaitSeconds: r.WaitSeconds}
}

// DocumentsSatisfied looks at the gating list again after the wait and reports whether the
// packet now has every document on it. A claim that does is marked complete, once;
// afterResubmission says the wait ended in a resubmission rather than at the deadline.
func (p *Pipeline) DocumentsSatisfied(ctx context.Context, claimID uuid.UUID, afterResubmission bool) (bool, error) {
	missing, err := p.missingDocuments(ctx, claimID)
	if err != nil {
		return false, err
	}
	if len(missing) > 0 {
		return false, nil
	}
	if _, err := p.Store.MarkDocumentsComplete(ctx, claimID, afterResubmission); err != nil {
		return false, err
	}
	return true, nil
}

// missingDocuments is the gating list's result on the claim's stored parts and claimed amount.
func (p *Pipeline) missingDocuments(ctx context.Context, claimID uuid.UUID) ([]jobs.PageType, error) {
	c, err := p.Store.Get(ctx, claimID)
	if err != nil {
		return nil, err
	}
	parts, err := p.Store.Parts(ctx, claimID)
	if err != nil {
		return nil, err
	}
	present := make([]jobs.PageType, len(parts))
	for i, part := range parts {
		present[i] = jobs.PageType(part.Type)
	}
	return jobs.GatingMissing(present, c.ClaimedAmountPaise), nil
}
