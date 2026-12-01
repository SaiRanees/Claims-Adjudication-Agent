package extraction

import "github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"

// The line classifier's projection (week 5, session 1; ADR 0020). The
// classifier's request is built from the normalised draft, but it must not
// carry the whole draft: a model never sees an amount, a unit price, a payable,
// a discount, a flag, a file name or a page number. Amounts are the engine's;
// flags go straight to routing in code, so a later change to a check can't move
// a recorded request; and a file name or page number is a location the model
// has no use for.
//
// ClassifierInputOf builds the projection field by field. It never embeds a
// DraftLine or a Draft, so a field added to either later is left out until
// someone adds it here on purpose, and a golden file and a reflection test
// pin what is in.

// ClassifierInput is what the line classifier's request holds about a claim.
type ClassifierInput struct {
	// Condition is what the discharge summary prints, as printed. A field is
	// null when no summary printed it.
	Condition ClassifierCondition `json:"condition"`
	// Stay is the stay's segments, the kinds of room by day.
	Stay  []ClassifierSegment `json:"stay"`
	Lines []ClassifierLine    `json:"lines"`
}

// ClassifierCondition is the claim's diagnosis, procedure, onset, history and
// accident answer, each as printed and capped.
type ClassifierCondition struct {
	Diagnosis *string `json:"diagnosis"`
	Procedure *string `json:"procedure"`
	Accident  *bool   `json:"accident"`
	Onset     *string `json:"onset"`
	History   *string `json:"history"`
}

// ClassifierSegment is a run of days in one kind of room, from and to
// inclusive.
type ClassifierSegment struct {
	From string            `json:"from"`
	To   string            `json:"to"`
	Kind rules.SegmentKind `json:"kind"`
}

// ClassifierLine is one bill line as the classifier sees it: what it is
// called, which kind of bill it is on, when it was given, how many, and what
// the code-side rules proposed. The description is text from a document, so
// the request marks it untrusted (it is capped like every copied string).
type ClassifierLine struct {
	Label       string  `json:"label"`
	BillType    string  `json:"bill_type"`
	ServiceDate *string `json:"service_date"`
	Description string  `json:"description"`
	Quantity    *int64  `json:"quantity"`
	// Category, Items and Treatment are the code-side candidates, each with
	// the rule that fired. They hold names and rules, never money.
	Category  *CategoryCandidate  `json:"category_candidate"`
	Items     []ItemCandidate     `json:"item_candidates"`
	Treatment *TreatmentCandidate `json:"treatment_candidate"`
}

// ClassifierInputOf projects a draft. It is pure, and the same draft always
// gives the same input.
func ClassifierInputOf(d Draft) ClassifierInput {
	in := ClassifierInput{
		Condition: ClassifierCondition{
			Diagnosis: copiedText(d.Claim.Diagnosis),
			Procedure: copiedText(d.Claim.Procedure),
			Accident:  d.Claim.Accident,
			Onset:     d.Claim.Onset,
			History:   copiedText(d.Claim.History),
		},
		Stay:  make([]ClassifierSegment, 0, len(d.Segments)),
		Lines: make([]ClassifierLine, 0, len(d.Lines)),
	}
	for _, s := range d.Segments {
		// A conversion, not a literal: a field added to DraftSegment stops this
		// compiling, so it can't reach the model without someone deciding it should.
		in.Stay = append(in.Stay, ClassifierSegment(s))
	}
	for _, l := range d.Lines {
		line := ClassifierLine{
			Label:       l.Label,
			BillType:    string(l.BillType),
			ServiceDate: l.ServiceDate,
			Description: l.Description.Text,
			Quantity:    l.Quantity,
			Category:    l.Category,
			Items:       make([]ItemCandidate, 0, len(l.Items)),
			Treatment:   l.Treatment,
		}
		line.Items = append(line.Items, l.Items...)
		in.Lines = append(in.Lines, line)
	}
	return in
}

func copiedText(c *Copied) *string {
	if c == nil {
		return nil
	}
	s := c.Text
	return &s
}
