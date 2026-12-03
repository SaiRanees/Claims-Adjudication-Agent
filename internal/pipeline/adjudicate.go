package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/agent"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

// The workflow's agent step (docs/plan/week-5.md, session 3): ClassifyLines asks the line
// classifier about the stored draft, on the model queue, and AdjudicateClaim runs the engine and
// routing on what is stored and moves the claim to in_review, in one transaction. Only the single
// call is here; the loop's steps are in loop.go (AGENT_MODE=loop).

// claimPack is the rule pack, the member's cover and the wording's lookups for a claim: the pack
// its policy period selects for its admission.
func claimPack(ctx context.Context, store *claims.Store, claimID uuid.UUID) (*rules.Pack, rules.Cover, *policy.Index, error) {
	claim, err := store.Get(ctx, claimID)
	if err != nil {
		return nil, rules.Cover{}, nil, err
	}
	adm, err := calendarDate(claim.AdmittedOn)
	if err != nil {
		return nil, rules.Cover{}, nil, fmt.Errorf("claim %s's admission: %w", claimID, err)
	}
	period, cover, err := store.Cover(ctx, claimID)
	if err != nil {
		return nil, rules.Cover{}, nil, err
	}
	reg, err := rulepacks.Registry()
	if err != nil {
		return nil, rules.Cover{}, nil, err
	}
	pack, err := reg.Select(period, adm)
	if err != nil {
		return nil, rules.Cover{}, nil, fmt.Errorf("claim %s: %w", claimID, err)
	}
	ix, err := policy.ForWording(period.WordingUIN)
	if err != nil {
		return nil, rules.Cover{}, nil, fmt.Errorf("claim %s's wording %s: %w", claimID, period.WordingUIN, err)
	}
	return pack, cover, ix, nil
}

// classifierChecks is what a line_classifications row records about its request: the attempt's
// kind and outcome, and whether it is the deciding row, the last request, which holds the
// classification.
type classifierChecks struct {
	Kind     jobs.AttemptKind `json:"kind"`
	Outcome  string           `json:"outcome"`
	Detail   string           `json:"detail,omitempty"`
	Decisive bool             `json:"decisive"`
}

// ClassifyLines asks the line classifier about the claim's stored draft with the request the
// eval builds for it, through the same durable calls as the extraction: each request's
// model_calls row is claimed, the response is stored before it is read, and only then are the
// line_classifications rows committed, one per request and all in one transaction, so a crash
// between costs no second call. A schema or validation failure gets one re-ask; an answer still
// invalid is stored as invalid, which routing reads (ADR 0022). The last request's row is the
// deciding one and holds the classification.
func (x *Extractor) ClassifyLines(ctx context.Context, claimID uuid.UUID) error {
	pl := Pipeline{Store: x.Store, Objects: x.Objects}
	sd, err := pl.StoredDraft(ctx, claimID)
	if err != nil {
		return err
	}
	pack, _, _, err := claimPack(ctx, x.Store, claimID)
	if errors.Is(err, claims.ErrNoCover) {
		// No policy year covers the admission, so there is no pack and no vocabulary to
		// ask with. Nothing is asked or stored; AdjudicateClaim routes the claim.
		return nil
	}
	if err != nil {
		return err
	}
	vocab, err := jobs.VocabularyFor(pack)
	if err != nil {
		return err
	}
	job := jobs.ClassifierJob{Input: jobs.ClassifierInputOf(sd.Draft), Vocab: vocab}
	caller := newPartCaller(x.env(), claimID, jobs.JobLineClassifier, false, x.AfterResponse)
	got, err := jobs.ClassifyLines(ctx, caller, x.Config, job)
	if err != nil {
		return err
	}
	if len(got.Attempts) == 0 {
		return fmt.Errorf("claim %s: the classification made no request", claimID)
	}
	output, err := json.Marshal(got)
	if err != nil {
		return fmt.Errorf("encoding claim %s's classification: %w", claimID, err)
	}
	rows := make([]claims.ClassificationRow, len(got.Attempts))
	for i, a := range got.Attempts {
		rec, ok := caller.calls[a.Hash]
		if !ok {
			return fmt.Errorf("request %s was made but has no recorded call", a.Hash)
		}
		last := i == len(got.Attempts)-1
		row := claims.ClassificationRow{
			Source: review.SourceSingle, SchemaVersion: rec.schema.ID + "." + rec.schema.Version,
			ModelCallID: rec.call.ID, Output: json.RawMessage(`{}`), Valid: last && got.Valid,
		}
		if row.RequestHash, err = hashBytes(a.Hash); err != nil {
			return err
		}
		if last {
			row.Output = output
		}
		if row.Checks, err = json.Marshal(classifierChecks{Kind: a.Kind, Outcome: a.Outcome, Detail: a.Detail, Decisive: last}); err != nil {
			return fmt.Errorf("encoding request %s's checks: %w", a.Hash, err)
		}
		rows[i] = row
	}
	_, _, err = x.Store.SaveClassifications(ctx, claimID, rows)
	return err
}

// AdjudicationSummary is all AdjudicateClaim sends back through Temporal: whether the engine ran
// and the reason codes the claim is routed with (ADR 0004).
type AdjudicationSummary struct {
	Computed bool     `json:"computed"`
	Reasons  []string `json:"reasons"`
}

// ErrNoReviewConfig wraps a routing configuration that doesn't load.
var ErrNoReviewConfig = errors.New("the routing thresholds don't load")

// AdjudicateClaim runs the engine and routing on what is stored (the draft, the deciding
// classification, the member's cover, the checklist's missing documents and whether a page
// carries instruction-like text) with agent.Adjudicate, the function the eval runs, and then, in
// one transaction under the claim's lock, writes the adjudication with its lines and adjustments,
// opens the review task and moves the claim to in_review, with their audit events
// (claims.Store.SaveAdjudication). A claim the engine can't run gets the task, its reasons and
// no adjudication, and so does a claim admitted outside every policy year of its member, which
// ClassifyLines didn't ask about (outside_policy_period). A claim already in review is returned
// as it is.
func (p *Pipeline) AdjudicateClaim(ctx context.Context, claimID uuid.UUID) (AdjudicationSummary, error) {
	sd, err := p.StoredDraft(ctx, claimID)
	if err != nil {
		return AdjudicationSummary{}, err
	}
	pages, err := p.classifiedPages(ctx, claimID)
	if err != nil {
		return AdjudicationSummary{}, err
	}
	cfg, err := review.LoadConfig()
	if err != nil {
		return AdjudicationSummary{}, fmt.Errorf("%w: %w", ErrNoReviewConfig, err)
	}
	// A claim the loop ran on is adjudicated on the loop's classification (AGENT_MODE=loop).
	source := review.SourceSingle
	if _, err := p.Store.AgentRunOf(ctx, claimID); err == nil {
		source = review.SourceLoop
	} else if !errors.Is(err, claims.ErrNoAgentRun) {
		return AdjudicationSummary{}, err
	}
	claim := agent.Claim{
		ClaimedPaise: sd.ClaimedPaise, Draft: sd.Draft, Source: source,
		MissingDocuments: sd.missing(),
		PagesInstructionText: slices.ContainsFunc(pages, func(pg jobs.ClassifiedPage) bool {
			return len(pg.CodeInstructionLike) > 0 || len(pg.ModelInstructionLike) > 0
		}),
	}
	pack, cover, ix, err := claimPack(ctx, p.Store, claimID)
	if errors.Is(err, claims.ErrNoCover) {
		o, err := agent.RouteUncovered(cfg, claim)
		if err != nil {
			return AdjudicationSummary{}, fmt.Errorf("claim %s: %w", claimID, err)
		}
		return p.saveRouted(ctx, claimID, claims.Routed{Reasons: o.Reasons})
	}
	if err != nil {
		return AdjudicationSummary{}, err
	}
	stored, err := p.Store.Classification(ctx, claimID, source)
	if err != nil {
		return AdjudicationSummary{}, err
	}
	if source == review.SourceLoop {
		if claim.StepLimit, err = loopStepLimit(stored.Checks); err != nil {
			return AdjudicationSummary{}, fmt.Errorf("claim %s: %w", claimID, err)
		}
	}
	var cls jobs.Classification
	if err := json.Unmarshal(stored.Output, &cls); err != nil {
		return AdjudicationSummary{}, fmt.Errorf("decoding claim %s's classification: %w", claimID, err)
	}
	claim.Classification = &cls
	o, err := agent.Adjudicate(pack, cover, ix, cfg, claim)
	if err != nil {
		return AdjudicationSummary{}, fmt.Errorf("claim %s: %w", claimID, err)
	}
	routed := claims.Routed{Reasons: o.Reasons}
	if o.Result != nil {
		a, err := AdjudicationRowOf(stored.ID, sd.ClaimedPaise, cls, o)
		if err != nil {
			return AdjudicationSummary{}, fmt.Errorf("claim %s: %w", claimID, err)
		}
		routed.Adjudication = &a
	}
	return p.saveRouted(ctx, claimID, routed)
}

// saveRouted writes the routed claim (claims.Store.SaveAdjudication) and summarises the task.
func (p *Pipeline) saveRouted(ctx context.Context, claimID uuid.UUID, routed claims.Routed) (AdjudicationSummary, error) {
	task, _, err := p.Store.SaveAdjudication(ctx, claimID, routed)
	if err != nil {
		return AdjudicationSummary{}, err
	}
	return AdjudicationSummary{Computed: task.AdjudicationID != nil, Reasons: task.Reasons}, nil
}

// AdjudicationRowOf is the row an engine result is stored as. Each line is stored as the engine
// ran it (its category, Annexure A list and treatment from the engine's facts, which may be a
// code-side value, ADR 0022), with the classifier's confidence and clause IDs beside it; each
// adjustment with the explanation code wrote for it.
func AdjudicationRowOf(classificationID uuid.UUID, claimedPaise int64, cls jobs.Classification, o agent.Outcome) (claims.AdjudicationRow, error) {
	res, facts := o.Result, o.Facts
	if res == nil || facts == nil {
		return claims.AdjudicationRow{}, errors.New("no engine result to store")
	}
	flags := res.Flags
	if flags == nil {
		flags = []rules.Flag{}
	}
	fb, err := json.Marshal(flags)
	if err != nil {
		return claims.AdjudicationRow{}, fmt.Errorf("encoding the engine's flags: %w", err)
	}
	a := claims.AdjudicationRow{
		ClassificationID: classificationID, RulePack: res.Pack.String(), EngineVersion: res.Engine,
		ClaimedPaise: claimedPaise, BilledPaise: int64(res.Billed), PayablePaise: int64(res.Payable), Flags: fb,
	}
	ran := map[string]rules.Line{}
	for _, l := range facts.Lines {
		ran[l.ID] = l
	}
	said := map[string]jobs.ClassifiedLine{}
	for _, l := range cls.Lines {
		said[l.Label] = l
	}
	for _, l := range res.Lines {
		f, ok := ran[l.ID]
		if !ok {
			return claims.AdjudicationRow{}, fmt.Errorf("the result has line %s, which the facts don't", l.ID)
		}
		c := said[l.ID]
		a.Lines = append(a.Lines, claims.AdjudicationLineRow{
			Label: l.ID, Category: string(f.Category), ItemList: f.ItemList,
			Treatment: string(f.Treatment.Kind), Eye: string(f.Treatment.Eye),
			Confidence: int32(c.Confidence), ClauseIDs: c.ClauseIDs, //nolint:gosec // validated to 0 to 100
			BilledPaise: int64(l.Billed), PayablePaise: int64(l.Payable),
		})
	}
	if len(o.Explanations) != len(res.Adjustments) {
		return claims.AdjudicationRow{}, fmt.Errorf("%d explanations for %d adjustments", len(o.Explanations), len(res.Adjustments))
	}
	for i, adj := range res.Adjustments {
		inputs := adj.Inputs
		if inputs == nil {
			inputs = []rules.Input{}
		}
		ib, err := json.Marshal(inputs)
		if err != nil {
			return claims.AdjudicationRow{}, fmt.Errorf("encoding an adjustment's inputs: %w", err)
		}
		a.Adjustments = append(a.Adjustments, claims.AdjustmentRow{
			Label: adj.LineID, RuleID: adj.RuleID, ClauseID: adj.Clause, DeductedPaise: int64(adj.Amount),
			Inputs: ib, Explanation: o.Explanations[i],
		})
	}
	return a, nil
}
