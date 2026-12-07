package pipeline

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
)

// The draft stored once (docs/plan/week-5.md, session 3): NormalizeClaim writes claim_drafts and
// line_items under the claim's lock, and every later step reads them, so the draft is no longer
// recomputed from the stored responses each time a step needs it.
//
// The stored rows give back exactly the draft that was written. The header is the draft without
// its lines, the lines are one row each, and lines_sha256 is the SHA-256 of the lines encoded as
// JSON: reading a draft re-encodes the lines it rebuilt and refuses any whose hash differs, so a
// field the rows can't carry fails loudly instead of changing the draft.

// ErrStoredDraftDiffers: the lines rebuilt from the stored rows don't hash to the stored hash.
var ErrStoredDraftDiffers = errors.New("the stored draft's lines don't rebuild to their hash")

// lineCandidates is what a line_items row keeps in candidates: the code-side rules' candidates,
// and the fields the row has no column for, which are how much of the description was cut and
// the earlier line this one repeats.
type lineCandidates struct {
	Category       *jobs.CategoryCandidate  `json:"category"`
	Items          []jobs.ItemCandidate     `json:"items"`
	Treatment      *jobs.TreatmentCandidate `json:"treatment"`
	DescriptionCut int                      `json:"description_cut,omitempty"`
	DuplicateOf    string                   `json:"duplicate_of,omitempty"`
}

const dateLayout = "2006-01-02"

// canonicalLines is the draft's lines as the rows give them back: an empty list, never a null
// one, for a line's flags and item candidates. The hash is taken over these.
func canonicalLines(lines []jobs.DraftLine) []jobs.DraftLine {
	out := make([]jobs.DraftLine, len(lines))
	for i, l := range lines {
		if l.Flags == nil {
			l.Flags = []string{}
		}
		if l.Items == nil {
			l.Items = []jobs.ItemCandidate{}
		}
		out[i] = l
	}
	return out
}

func linesHash(lines []jobs.DraftLine) ([32]byte, error) {
	b, err := json.Marshal(lines)
	if err != nil {
		return [32]byte{}, fmt.Errorf("encoding the draft's lines: %w", err)
	}
	return sha256.Sum256(b), nil
}

// labelKey is a line label's bill and line numbers: B10-L002 is (10, 2).
func labelKey(label string) (bill, line int, err error) {
	if _, err := fmt.Sscanf(label, "B%d-L%d", &bill, &line); err != nil {
		return 0, 0, fmt.Errorf("line label %q: %w", label, err)
	}
	return bill, line, nil
}

// encodeDraft makes the rows a draft is stored as. A line's file is its document's ID, as the
// workflow's drafts name it. The lines must be in label order, which is claim order, since that
// is the order the rows are read back in.
func encodeDraft(d jobs.Draft) (claims.DraftRow, error) {
	var pb, pl int
	for i, l := range d.Lines {
		b, n, err := labelKey(l.Label)
		if err != nil {
			return claims.DraftRow{}, err
		}
		if i > 0 && cmp.Or(cmp.Compare(b, pb), cmp.Compare(n, pl)) <= 0 {
			return claims.DraftRow{}, fmt.Errorf("line %s comes after B%d-L%03d: the lines aren't in label order", l.Label, pb, pl)
		}
		pb, pl = b, n
	}
	lines := canonicalLines(d.Lines)
	sum, err := linesHash(lines)
	if err != nil {
		return claims.DraftRow{}, err
	}
	header := d
	header.Lines = nil
	h, err := json.Marshal(header)
	if err != nil {
		return claims.DraftRow{}, fmt.Errorf("encoding the draft's header: %w", err)
	}
	row := claims.DraftRow{Header: h, LinesSHA256: sum, Lines: make([]claims.LineItemRow, len(lines))}
	for i, l := range lines {
		doc, err := uuid.Parse(l.File)
		if err != nil {
			return claims.DraftRow{}, fmt.Errorf("line %s's file %q: %w", l.Label, l.File, err)
		}
		r := claims.LineItemRow{
			Label: l.Label, DocumentID: doc, Page: int32(l.Page), BillType: string(l.BillType), //nolint:gosec // a page of a file of at most 500 pages
			Description: l.Description.Text, Quantity: l.Quantity, UnitPricePaise: l.UnitPrice, AmountPaise: l.Amount,
			Flags: l.Flags,
		}
		if l.ServiceDate != nil {
			t, err := time.Parse(dateLayout, *l.ServiceDate)
			if err != nil || t.Format(dateLayout) != *l.ServiceDate {
				return claims.DraftRow{}, fmt.Errorf("line %s's service date %q isn't a date", l.Label, *l.ServiceDate)
			}
			r.ServiceDate = &t
		}
		if r.Candidates, err = json.Marshal(lineCandidates{Category: l.Category, Items: l.Items, Treatment: l.Treatment,
			DescriptionCut: l.Description.Cut, DuplicateOf: l.DuplicateOf}); err != nil {
			return claims.DraftRow{}, fmt.Errorf("encoding line %s's candidates: %w", l.Label, err)
		}
		row.Lines[i] = r
	}
	return row, nil
}

// decodeDraft rebuilds a draft from its stored rows, lines in label order (bill, then line, by
// number), and checks the lines against the stored hash.
func decodeDraft(row claims.DraftRow) (jobs.Draft, error) {
	var d jobs.Draft
	if err := json.Unmarshal(row.Header, &d); err != nil {
		return jobs.Draft{}, fmt.Errorf("decoding the draft's header: %w", err)
	}
	type keyed struct {
		bill, line int
		l          jobs.DraftLine
	}
	ls := make([]keyed, 0, len(row.Lines))
	for _, r := range row.Lines {
		var k keyed
		var err error
		if k.bill, k.line, err = labelKey(r.Label); err != nil {
			return jobs.Draft{}, err
		}
		var c lineCandidates
		if err := json.Unmarshal(r.Candidates, &c); err != nil {
			return jobs.Draft{}, fmt.Errorf("line %s's candidates: %w", r.Label, err)
		}
		k.l = jobs.DraftLine{
			Label: r.Label, BillType: jobs.PageType(r.BillType), File: r.DocumentID.String(), Page: int(r.Page),
			Description: jobs.Description{Text: r.Description, Cut: c.DescriptionCut},
			Quantity:    r.Quantity, UnitPrice: r.UnitPricePaise, Amount: r.AmountPaise,
			Category: c.Category, Items: c.Items, Treatment: c.Treatment, Flags: r.Flags,
			DuplicateOf: c.DuplicateOf,
		}
		if r.ServiceDate != nil {
			s := r.ServiceDate.Format(dateLayout)
			k.l.ServiceDate = &s
		}
		ls = append(ls, k)
	}
	slices.SortFunc(ls, func(a, b keyed) int { return cmp.Or(cmp.Compare(a.bill, b.bill), cmp.Compare(a.line, b.line)) })
	d.Lines = make([]jobs.DraftLine, len(ls))
	for i, k := range ls {
		d.Lines[i] = k.l
	}
	sum, err := linesHash(d.Lines)
	if err != nil {
		return jobs.Draft{}, err
	}
	if sum != row.LinesSHA256 {
		return jobs.Draft{}, ErrStoredDraftDiffers
	}
	return d, nil
}

// StoredDraft is a claim's draft as stored, with what the later steps read beside it: the parts
// it was made from, the checklist's context and the amount claimed.
type StoredDraft struct {
	Draft        jobs.Draft
	Parts        []jobs.Part
	Context      jobs.ClaimContext
	ClaimedPaise int64
}

// StoredDraft reads the claim's stored draft. A claim NormalizeClaim hasn't stored a draft for
// is claims.ErrNoDraft.
func (p *Pipeline) StoredDraft(ctx context.Context, claimID uuid.UUID) (StoredDraft, error) {
	claim, err := p.Store.Get(ctx, claimID)
	if err != nil {
		return StoredDraft{}, err
	}
	row, err := p.Store.Draft(ctx, claimID)
	if err != nil {
		return StoredDraft{}, err
	}
	d, err := decodeDraft(row)
	if err != nil {
		return StoredDraft{}, fmt.Errorf("claim %s: %w", claimID, err)
	}
	parts, err := p.Store.Parts(ctx, claimID)
	if err != nil {
		return StoredDraft{}, err
	}
	sd := StoredDraft{Draft: d, ClaimedPaise: claim.ClaimedAmountPaise}
	for _, r := range parts {
		sd.Parts = append(sd.Parts, jobsPart(r))
	}
	sd.Context = d.ClaimContext(claim.ClaimedAmountPaise, sd.Parts)
	return sd, nil
}
