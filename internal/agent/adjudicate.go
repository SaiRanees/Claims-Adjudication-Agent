package agent

import (
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// Claim is what Adjudicate reads about one claim: its own amount, the draft,
// the line classifier's answer and what the packet's other steps found.
type Claim struct {
	ClaimedPaise int64
	Draft        extraction.Draft
	// Classification is nil when the claim has none.
	Classification *extraction.Classification
	// Source is the classification's: review.SourceSingle or SourceLoop.
	Source string
	// StepLimit says the loop ended at its turn limit or token budget with no answer: the engine
	// doesn't run and the claim routes with step_limit and not_computable (ADR 0020).
	StepLimit bool
	// MissingDocuments are the packet checklist's missing items.
	MissingDocuments []string
	// PagesInstructionText says the page classification's scan or model found
	// instruction-like text on a page of the packet.
	PagesInstructionText bool
	// Changes are the reviewers' changes to the engine's inputs, every decision's in the order
	// they were decided, applied to the facts before the engine runs (ADR 0024). Routing still
	// reads the draft and the classification as they were stored.
	Changes []review.Change
}

// Outcome is a claim's adjudication and routing. Result is nil when the engine
// couldn't run, and NotComputable then says why. Reasons is never nil: empty
// means nothing was found, and the claim still goes to a person.
type Outcome struct {
	Facts         *rules.Facts
	Result        *rules.Result
	Explanations  []string
	NotComputable []string
	Reasons       []string
	// LookupGroups are the Excl02 groups the backstop found.
	LookupGroups []string
}

// Adjudicate runs the engine on the claim, if it can run, and routes it. It
// is pure. pack is the period's rule pack, cover the member's, ix the wording's
// lookups and cfg the routing thresholds. A claim the engine can't run is
// routed with its reasons and no result, never failed (ADR 0022); an error is
// a fault in the code or the setup, such as a cover the engine refuses.
func Adjudicate(pack *rules.Pack, cover rules.Cover, ix *policy.Index, cfg review.Config, c Claim) (Outcome, error) {
	if pack == nil || ix == nil {
		return Outcome{}, errors.New("agent: Adjudicate needs a pack and the wording's lookups")
	}
	var out Outcome
	in := routeInput(c)
	out.LookupGroups = LookupGroups(ix, c.Draft.Claim)
	in.LookupGroups = out.LookupGroups
	if c.StepLimit {
		in.Classification, in.StepLimit = nil, true
		out.NotComputable = []string{review.ReasonStepLimit}
		in.NotComputable = out.NotComputable
		reasons, err := review.Route(cfg, in)
		if err != nil {
			return Outcome{}, err
		}
		out.Reasons = reasons
		return out, nil
	}

	cls := extraction.Classification{}
	if c.Classification != nil {
		cls = *c.Classification
	}
	draft, err := withMisreads(c.Draft, c.Changes)
	if err != nil {
		return Outcome{}, err
	}
	facts, err := Facts(draft, cls, ix.Lists())
	var nc *NotComputableError
	switch {
	case errors.As(err, &nc):
		out.NotComputable = nc.Reasons
	case err != nil:
		return Outcome{}, err
	default:
		if err := review.ApplyChanges(&facts, c.Changes); err != nil {
			return Outcome{}, fmt.Errorf("agent: a reviewer's change: %w", err)
		}
		out.Facts = &facts
		res, err := rules.Adjudicate(pack, facts, cover)
		if err != nil {
			why, ferr := engineRefusal(err)
			if ferr != nil {
				return Outcome{}, ferr
			}
			out.NotComputable = why
			break
		}
		out.Result = &res
		for _, a := range res.Adjustments {
			out.Explanations = append(out.Explanations, Explain(a))
		}
	}
	in.NotComputable = out.NotComputable
	in.Engine = out.Result
	reasons, err := review.Route(cfg, in)
	if err != nil {
		return Outcome{}, err
	}
	out.Reasons = reasons
	if out.Reasons == nil {
		out.Reasons = []string{}
	}
	return out, nil
}

// withMisreads returns the draft with the reviewers' corrections of misread values (an
// amount, quantity, unit price or date) written into a copy of its lines, so a line whose value
// the extraction couldn't read can still run once a person reads it (ADR 0024). The draft itself
// is never changed, and the same changes are applied to the facts again afterwards, which
// changes nothing for these fields.
func withMisreads(d extraction.Draft, changes []review.Change) (extraction.Draft, error) {
	if len(changes) == 0 {
		return d, nil
	}
	at := make(map[string]int, len(d.Lines))
	for i, l := range d.Lines {
		at[l.Label] = i
	}
	lines := slices.Clone(d.Lines)
	for i, ch := range changes {
		var number *int64
		switch ch.Field {
		case review.FieldAmountPaise, review.FieldQuantity, review.FieldUnitPricePaise:
			n, err := strconv.ParseInt(ch.Value, 10, 64)
			if err != nil {
				return extraction.Draft{}, fmt.Errorf("agent: change %d: %w", i, err)
			}
			number = &n
		case review.FieldServiceDate:
		default:
			continue
		}
		j, ok := at[ch.Label]
		if !ok {
			return extraction.Draft{}, fmt.Errorf("agent: change %d: the draft has no line %q", i, ch.Label)
		}
		switch ch.Field {
		case review.FieldAmountPaise:
			lines[j].Amount = number
		case review.FieldQuantity:
			lines[j].Quantity = number
		case review.FieldUnitPricePaise:
			lines[j].UnitPrice = number
		case review.FieldServiceDate:
			v := ch.Value
			lines[j].ServiceDate = &v
		}
	}
	d.Lines = lines
	return d, nil
}

// RouteUncovered routes a claim admitted outside every policy year of its
// member. With no period there is no rule pack, so no engine run, no wording
// lookups and no vocabulary for the classifier, which was never asked. The
// claim goes to a person with outside_policy_period beside not_computable and
// whatever the draft and the packet say, and no result (ADR 0022, amended 2
// December). It is pure, like Adjudicate.
func RouteUncovered(cfg review.Config, c Claim) (Outcome, error) {
	in := routeInput(c)
	in.Classification, in.ClassifierNotAsked = nil, true
	out := Outcome{NotComputable: []string{review.ReasonOutsidePolicyPeriod}}
	in.NotComputable = out.NotComputable
	reasons, err := review.Route(cfg, in)
	if err != nil {
		return Outcome{}, err
	}
	out.Reasons = reasons
	return out, nil
}

// routeInput is what routing reads about a claim before the engine runs: the
// draft's flags and every line's, the packet's missing documents, whether any
// page or description carries instruction-like text, and the amounts.
func routeInput(c Claim) review.Input {
	in := review.Input{
		Source: c.Source, ClaimedPaise: c.ClaimedPaise, Classification: c.Classification,
		PrintedAccident: c.Draft.Claim.Accident, MissingDocuments: c.MissingDocuments,
		InstructionText: c.PagesInstructionText,
	}
	in.DraftFlags = append(in.DraftFlags, c.Draft.Flags...)
	for _, l := range c.Draft.Lines {
		in.DraftFlags = append(in.DraftFlags, l.Flags...)
		if len(extraction.ScanInstructionLike(l.Description.Text)) > 0 {
			in.InstructionText = true
		}
	}
	in.BillsNetPaise = billsNet(c.Draft)
	return in
}

// billsNet is the draft's line amounts less the bill discount, or nil when a
// line has no amount or the sum overflows.
func billsNet(d extraction.Draft) *int64 {
	var sum int64
	for _, l := range d.Lines {
		if l.Amount == nil {
			return nil
		}
		next := sum + *l.Amount
		if next < sum {
			return nil
		}
		sum = next
	}
	net := sum - d.BillDiscountPaise
	return &net
}

// LookupGroups are the Excl02 groups the wording's lookup finds in the printed
// diagnosis and procedure, sorted and each once: the backstop (ADR 0022).
func LookupGroups(ix *policy.Index, c extraction.DraftClaim) []string {
	var out []string
	for _, cp := range []*extraction.Copied{c.Diagnosis, c.Procedure} {
		if cp == nil || cp.Text == "" {
			continue
		}
		for _, m := range ix.Excl02(cp.Text) {
			out = append(out, m.Item.List)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// String is a one-line summary for logs and printouts: IDs and figures only.
func (o Outcome) String() string {
	if o.Result == nil {
		return fmt.Sprintf("not computable %v; reasons %v", o.NotComputable, o.Reasons)
	}
	return fmt.Sprintf("billed %d payable %d; reasons %v", o.Result.Billed, o.Result.Payable, o.Reasons)
}
