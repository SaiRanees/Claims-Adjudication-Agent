package agent

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules/money"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

// NotComputableError is why the engine can't run a claim, as routing reasons
// (ADR 0022). The claim is routed with them and gets no adjudication.
type NotComputableError struct {
	Reasons []string
}

func (e *NotComputableError) Error() string {
	return "agent: the engine can't run this claim: " + strings.Join(e.Reasons, ", ")
}

// ErrNotComputable is what a NotComputableError unwraps to.
var ErrNotComputable = errors.New("agent: not computable")

func (e *NotComputableError) Unwrap() error { return ErrNotComputable }

// The draft flags that leave the engine nothing to run on.
var blockingFlags = []string{extraction.FlagNoStay, extraction.FlagNoDates, extraction.FlagPartNotExtracted, extraction.FlagAmountOverflow}

// Facts makes the engine's facts from the draft and a classification. Money is
// only ever int64 paise copied from the draft; the classification gives the
// categories, lists, treatments and the condition, never an amount. It returns
// a *NotComputableError, listing why, for a draft with no stay or no dates, a
// part that wasn't extracted, a line with a missing value, or a classification
// that isn't valid or doesn't cover every line.
//
// The engine runs on the code-side value where the code rule is a definition
// or a not-payable listing (ADR 0022): Definition 24 and the ambulance tie are
// applied in extraction.AssembleClassification, and here a line the model left
// unlisted, whose Annexure A candidate's note says "Not Payable", runs as that
// list. An Annexure A item the model proposes that the lookup doesn't find for
// the line runs as unlisted, unless the lookup found a not-payable item of its
// own, which wins as above; either way the disagreement still routes. The
// classification keeps the model's answer. lists is the wording's
// transcription, which holds the notes.
func Facts(d extraction.Draft, c extraction.Classification, lists *rulepacks.Lists) (rules.Facts, error) {
	var why []string
	add := func(r string) {
		if !slices.Contains(why, r) {
			why = append(why, r)
		}
	}
	for _, f := range d.Flags {
		if slices.Contains(blockingFlags, f) {
			r, _ := review.ReasonForFlag(f)
			add(r)
		}
	}
	if !c.Valid {
		add(review.ReasonClassificationInvalid)
	}

	var facts rules.Facts
	date := func(s, reason string) rules.Date {
		if s == "" {
			add(reason)
			return rules.Date{}
		}
		dt, err := rules.ParseDate(s)
		if err != nil {
			add(reason)
		}
		return dt
	}
	facts.Admission = date(d.Admission, review.ReasonNoStay)
	facts.Discharge = date(d.Discharge, review.ReasonNoStay)
	for _, s := range d.Segments {
		facts.Segments = append(facts.Segments, rules.Segment{
			From: date(s.From, review.ReasonStayUnclear), To: date(s.To, review.ReasonStayUnclear), Kind: s.Kind,
		})
	}
	if len(d.Segments) == 0 {
		add(review.ReasonNoStay)
	}
	facts.DifferentialBilling = d.DifferentialBilling
	facts.BillDiscount = money.Paise(d.BillDiscountPaise)

	byLabel := map[string]extraction.ClassifiedLine{}
	for _, l := range c.Lines {
		byLabel[l.Label] = l
	}
	missed, notFound := map[string]bool{}, map[string]bool{}
	for _, dis := range c.Disagreements {
		switch dis.Kind {
		case extraction.DisagreeItemMissed:
			missed[dis.Label] = true
		case extraction.DisagreeItemNotFound:
			notFound[dis.Label] = true
		}
	}
	for _, l := range d.Lines {
		// A repeat of an earlier bill's line is never paid again (ADR 0022).
		if l.DuplicateOf != "" {
			continue
		}
		if l.Quantity == nil || l.UnitPrice == nil || l.Amount == nil {
			add(review.ReasonExtractionCheckFailed)
			continue
		}
		cl, ok := byLabel[l.Label]
		if !ok {
			if c.Valid {
				add(review.ReasonClassificationInvalid)
			}
			continue
		}
		line := rules.Line{
			ID: l.Label, Category: cl.Category, Quantity: *l.Quantity,
			UnitPrice: money.Paise(*l.UnitPrice), Amount: money.Paise(*l.Amount),
			ItemList: cl.ItemList, PackageRate: cl.PackageRate,
			Treatment: rules.Treatment{Kind: cl.Treatment, Eye: cl.Eye},
		}
		if l.ServiceDate != nil {
			line.ServiceDate = date(*l.ServiceDate, review.ReasonExtractionCheckFailed)
		}
		// The model can't make a line not payable on its own say-so: an item
		// the lookup doesn't find for the line runs as unlisted (ADR 0022).
		if notFound[l.Label] {
			line.ItemList = ""
		}
		if (missed[l.Label] || notFound[l.Label]) && line.ItemList == "" {
			if list, ok := notPayableCandidate(l, lists); ok {
				line.ItemList = list
			}
		}
		facts.Lines = append(facts.Lines, line)
	}

	cond := c.Condition
	facts.Condition = rules.Condition{
		ListedGroup: cond.ListedGroup,
		// An unknown runs as the claim as presented, and routes (ADR 0022).
		PreExisting: cond.PreExisting == "yes",
	}
	switch {
	case d.Claim.Accident != nil:
		facts.Condition.Accident = *d.Claim.Accident
	default:
		facts.Condition.Accident = cond.Accident == "yes"
	}
	if d.Claim.Onset != nil {
		facts.Condition.Onset = date(*d.Claim.Onset, review.ReasonConditionJudgment)
	}

	if len(why) > 0 {
		slices.Sort(why)
		return rules.Facts{}, &NotComputableError{Reasons: why}
	}
	return facts, nil
}

// notPayableCandidate is the list of the line's first Annexure A candidate
// whose note says it is not payable, if any.
func notPayableCandidate(l extraction.DraftLine, lists *rulepacks.Lists) (string, bool) {
	if lists == nil {
		return "", false
	}
	for _, cand := range l.Items {
		it, ok := lists.Item(cand.ID)
		if ok && strings.Contains(strings.ToLower(it.Note), "not payable") {
			return it.List, true
		}
	}
	return "", false
}

// engineRefusal maps an input the engine refuses to the reason that says why,
// by the field it names. A refusal of the cover is ours, not the claim's, and
// stays an error.
func engineRefusal(err error) ([]string, error) {
	var ie *rules.InputError
	if !errors.As(err, &ie) {
		return nil, err
	}
	switch {
	case strings.HasPrefix(ie.Field, "Facts.Segments"), strings.HasPrefix(ie.Field, "Facts.Admission"),
		strings.HasPrefix(ie.Field, "Facts.Discharge"):
		return []string{review.ReasonStayUnclear}, nil
	case strings.HasPrefix(ie.Field, "Facts.Lines") && strings.HasSuffix(ie.Field, ".Treatment.Eye"):
		// A cataract line with no eye, or an eye on a line that isn't one: the
		// treatment's eye is what's wrong, not the extraction (week 6, item 5(a)).
		return []string{review.ReasonTreatmentEyeUnknown}, nil
	case strings.HasPrefix(ie.Field, "Facts.Lines"), strings.HasPrefix(ie.Field, "Facts.BillDiscount"):
		return []string{review.ReasonExtractionCheckFailed}, nil
	case strings.HasPrefix(ie.Field, "Facts.Condition"):
		return []string{review.ReasonConditionJudgment}, nil
	case strings.HasPrefix(ie.Field, "Facts."):
		return []string{review.ReasonExtractionCheckFailed}, nil
	}
	return nil, fmt.Errorf("agent: the engine refused input that isn't the claim's: %w", err)
}
