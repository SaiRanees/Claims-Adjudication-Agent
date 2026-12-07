package pipeline

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// The steps after grouping (docs/plan/week-4.md, session 7): the claim moves to extracting and
// each part is read; then it moves to adjudicating, the stored rows are normalised into a draft
// of the engine's facts, and the packet is checked against the checklist. Week 4's workflow
// ends there.

// The kinds of part a model reads, which pick the step.
const (
	PartKindBill  = "bill"
	PartKindFacts = "facts"
)

// ExtractionPart is a part of the claim a model step reads: its ID and what kind it is.
type ExtractionPart struct {
	ID   uuid.UUID
	Kind string
}

// BeginExtraction moves a claim whose pages are grouped to extracting, with its audit event. A
// claim already extracting is left as it is.
func (p *Pipeline) BeginExtraction(ctx context.Context, claimID uuid.UUID) error {
	_, err := p.Store.MoveStatus(ctx, claimID, claims.StatusExtracting, "")
	return err
}

// BeginAdjudication moves a claim whose parts are extracted to adjudicating, with its audit
// event. A claim already adjudicating is left as it is.
func (p *Pipeline) BeginAdjudication(ctx context.Context, claimID uuid.UUID) error {
	_, err := p.Store.MoveStatus(ctx, claimID, claims.StatusAdjudicating, "")
	return err
}

// ExtractionParts lists the parts a model reads, in claim order: each hospital or pharmacy
// bill, and each discharge summary.
func (p *Pipeline) ExtractionParts(ctx context.Context, claimID uuid.UUID) ([]ExtractionPart, error) {
	rows, err := p.Store.Parts(ctx, claimID)
	if err != nil {
		return nil, err
	}
	var out []ExtractionPart
	for _, r := range rows {
		if t := jobs.PageType(r.Type); t == jobs.PageHospitalBill || t == jobs.PagePharmacyBill {
			out = append(out, ExtractionPart{ID: r.ID, Kind: PartKindBill})
		} else if t == jobs.PageDischargeSummary {
			out = append(out, ExtractionPart{ID: r.ID, Kind: PartKindFacts})
		}
	}
	return out, nil
}

// PacketDraft is a claim's stored rows read as the engine's facts: the draft, the parts it was
// made from and the context the checklist derives from it.
type PacketDraft struct {
	Input   jobs.NormalizeInput
	Draft   jobs.Draft
	Parts   []jobs.Part
	Context jobs.ClaimContext
	// Bills and Summaries count the parts that were read, and Failed the parts whose extraction
	// failed or was never stored: they are left out of the draft, which flags them.
	Bills, Summaries, Failed int
}

// Draft recomputes the draft from what is stored, wherever it is needed: it holds no state of
// its own. Each bill and summary is run through the eval's own function over the responses
// already stored, never asking a provider, so the draft is the one the eval makes for the same
// responses. A part whose extraction failed after its re-ask, or has no stored responses,
// is left out and flagged part_not_extracted.
func (p *Pipeline) Draft(ctx context.Context, claimID uuid.UUID) (PacketDraft, error) {
	claim, err := p.Store.Get(ctx, claimID)
	if err != nil {
		return PacketDraft{}, err
	}
	adm, err := calendarDate(claim.AdmittedOn)
	if err != nil {
		return PacketDraft{}, fmt.Errorf("claim %s's admission: %w", claimID, err)
	}
	dis, err := calendarDate(claim.DischargedOn)
	if err != nil {
		return PacketDraft{}, fmt.Errorf("claim %s's discharge: %w", claimID, err)
	}
	pages, err := p.classifiedPages(ctx, claimID)
	if err != nil {
		return PacketDraft{}, err
	}
	// The files in claim order, named as the parts name them, so a bill's label doesn't depend
	// on how its file's ID compares with another's.
	docs, err := p.Store.AcceptedDocuments(ctx, claimID)
	if err != nil {
		return PacketDraft{}, err
	}
	files := make([]string, len(docs))
	for i, d := range docs {
		files[i] = d.ID.String()
	}
	rows, err := p.Store.Parts(ctx, claimID)
	if err != nil {
		return PacketDraft{}, err
	}

	pd := PacketDraft{}
	ld := newLoader(p.Store, p.Objects, claimID)
	env := callEnv{store: p.Store, objects: p.Objects, now: time.Now}
	var bills []jobs.ExtractedBill
	var facts []jobs.ExtractedFacts
	for _, r := range rows {
		pd.Parts = append(pd.Parts, jobsPart(r))
		if t := jobs.PageType(r.Type); t == jobs.PageHospitalBill || t == jobs.PagePharmacyBill {
			in, err := ld.billInput(ctx, r)
			if err != nil {
				return PacketDraft{}, err
			}
			pd.Bills++
			b, err := jobs.ExtractBill(ctx, newPartCaller(env, claimID, jobs.JobLineItems, true, nil), p.Config, in)
			if err != nil {
				if !errors.Is(err, jobs.ErrExtractionFailed) && !errors.Is(err, ErrNotStored) {
					return PacketDraft{}, err
				}
				pd.Failed++
				continue
			}
			bills = append(bills, b)
		} else if t == jobs.PageDischargeSummary {
			in, err := ld.factsInput(ctx, r)
			if err != nil {
				return PacketDraft{}, err
			}
			pd.Summaries++
			f, err := jobs.ExtractFacts(ctx, newPartCaller(env, claimID, jobs.JobClaimFacts, true, nil), p.Config, in)
			if err != nil {
				if !errors.Is(err, jobs.ErrExtractionFailed) && !errors.Is(err, ErrNotStored) {
					return PacketDraft{}, err
				}
				pd.Failed++
				continue
			}
			facts = append(facts, f)
		}
	}

	hospitals, err := p.Store.Hospitals(ctx)
	if err != nil {
		return PacketDraft{}, err
	}
	register := make([]jobs.Hospital, len(hospitals))
	for i, h := range hospitals {
		register[i] = jobs.Hospital{Registration: h.Registration, Name: h.Name, DifferentialBilling: rules.Answer(h.DifferentialBilling)}
	}
	uin, err := p.Store.WordingUIN(ctx, claimID)
	if err != nil {
		return PacketDraft{}, err
	}
	idx, err := policy.ForWording(uin)
	if err != nil {
		return PacketDraft{}, fmt.Errorf("claim %s's wording %s: %w", claimID, uin, err)
	}
	member, err := p.Store.MemberName(ctx, claimID)
	if err != nil {
		return PacketDraft{}, err
	}
	pd.Input = jobs.NormalizeInput{
		Claim: jobs.ClaimInput{Admission: adm, Discharge: dis, ClaimedPaise: claim.ClaimedAmountPaise, MemberName: member},
		Files: files, Parts: pd.Parts, Pages: pages, Bills: bills, Facts: facts, Register: register, Index: idx,
	}
	pd.Draft = jobs.Normalize(pd.Input)
	pd.Context = pd.Draft.ClaimContext(claim.ClaimedAmountPaise, pd.Parts)
	return pd, nil
}

// NormalizeSummary is all a normalisation sends back through Temporal: how many lines the
// draft has and the flag codes it carries (ADR 0004).
type NormalizeSummary struct {
	Lines int      `json:"lines"`
	Flags []string `json:"flags"`
}

// NormalizeClaim reads the stored extractions and the register into the draft, stores it once
// (claim_drafts and line_items, under the claim's lock) and says what it found. A retry that
// makes the same draft writes nothing; a different draft for a claim that has one is
// claims.ErrDraftDiffers, never an overwrite. Every later step reads the stored draft.
func (p *Pipeline) NormalizeClaim(ctx context.Context, claimID uuid.UUID) (NormalizeSummary, error) {
	pd, err := p.Draft(ctx, claimID)
	if err != nil {
		return NormalizeSummary{}, err
	}
	row, err := encodeDraft(pd.Draft)
	if err != nil {
		return NormalizeSummary{}, fmt.Errorf("claim %s: %w", claimID, err)
	}
	if _, _, err := p.Store.SaveDraft(ctx, claimID, row); err != nil {
		return NormalizeSummary{}, err
	}
	return NormalizeSummary{Lines: len(pd.Draft.Lines), Flags: pd.Draft.Flags}, nil
}

// PacketSummary is the checklist's result: the document types still missing, as codes.
type PacketSummary struct {
	Missing []string `json:"missing"`
}

// CheckPacket runs the packet checklist with the context the stored draft derives, and records
// the missing types in the claim's audit chain as packet.checked, once.
func (p *Pipeline) CheckPacket(ctx context.Context, claimID uuid.UUID) (PacketSummary, error) {
	sd, err := p.StoredDraft(ctx, claimID)
	if err != nil {
		return PacketSummary{}, err
	}
	missing := sd.missing()
	if _, err := p.Store.RecordPacketChecked(ctx, claimID, missing); err != nil {
		return PacketSummary{}, err
	}
	return PacketSummary{Missing: missing}, nil
}

// missing is the checklist's missing document types, as codes.
func (sd StoredDraft) missing() []string {
	out := []string{}
	for _, t := range jobs.Missing(jobs.Checklist(jobs.PartTypes(sd.Parts), sd.Context)) {
		out = append(out, string(t))
	}
	return out
}
