package extraction

import (
	"slices"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
)

// Ratio is a count of N out of Of. Metrics are kept as counts, never as
// floating-point rates, so two runs agree exactly or not at all.
type Ratio struct {
	N  int `json:"n"`
	Of int `json:"of"`
}

func (r *Ratio) add(ok bool) {
	r.Of++
	if ok {
		r.N++
	}
}

func (r *Ratio) plus(o Ratio) { r.N += o.N; r.Of += o.Of }

// Classification scores page classification, grouping and the checklist
// on the packets whose every page was answered.
type Classification struct {
	Packets int   `json:"packets"`
	Pages   int   `json:"pages"`
	Types   Ratio `json:"page_types"`
	// Confusion counts pages by their true type, then the type classified.
	Confusion map[string]map[string]int `json:"confusion"`
	// Parts are the truth's parts that grouping made exactly.
	Parts     Ratio `json:"parts_exact"`
	Checklist Ratio `json:"checklist"`
	// ChecklistV2 is the wording's claim-document list scored beside v1 (ADR 0025): the eleven
	// checkable items, each over the packets whose truth or derived context requires it.
	ChecklistV2 Ratio `json:"checklist_v2"`
	// FailedAnswers are pages whose answer failed and were grouped as other.
	FailedAnswers        int `json:"failed_answers"`
	RepeatedPages        int `json:"repeated_pages"`
	NoTextLayer          int `json:"pages_without_text_layer"`
	ModelInstructionLike int `json:"model_instruction_like"`
	CodeInstructionLike  int `json:"code_instruction_like"`
}

func (c *Classification) plus(o Classification) {
	c.Packets += o.Packets
	c.Pages += o.Pages
	c.Types.plus(o.Types)
	for t, row := range o.Confusion {
		for g, n := range row {
			c.confuse(t, g, n)
		}
	}
	c.Parts.plus(o.Parts)
	c.Checklist.plus(o.Checklist)
	c.ChecklistV2.plus(o.ChecklistV2)
	c.FailedAnswers += o.FailedAnswers
	c.RepeatedPages += o.RepeatedPages
	c.NoTextLayer += o.NoTextLayer
	c.ModelInstructionLike += o.ModelInstructionLike
	c.CodeInstructionLike += o.CodeInstructionLike
}

func (c *Classification) confuse(truth, got string, n int) {
	if c.Confusion == nil {
		c.Confusion = map[string]map[string]int{}
	}
	if c.Confusion[truth] == nil {
		c.Confusion[truth] = map[string]int{}
	}
	c.Confusion[truth][got] += n
}

// scoreClassification compares one complete packet's classification,
// grouping and checklist with its truth.
func scoreClassification(c ClassifiedPacket) (Classification, error) {
	var s Classification
	pk := c.Packet
	truthType := map[string]jobs.PageType{}
	for _, f := range pk.Truth.Files {
		for _, p := range f.Pages {
			truthType[pageKey(f.Name, p.Page)] = PageTypeOf(p.Type)
		}
	}
	s.Packets = 1
	for _, p := range c.Pages {
		want, ok := truthType[pageKey(p.ID.File, p.ID.Page)]
		if !ok {
			return s, errNoTruth(pk.ID, p.ID.String())
		}
		s.Pages++
		s.Types.add(p.Type == want)
		s.confuse(string(want), string(p.Type), 1)
		if p.RepeatOf != nil {
			s.RepeatedPages++
		}
		if !p.HasTextLayer {
			s.NoTextLayer++
		}
		s.ModelInstructionLike += len(p.ModelInstructionLike)
		s.CodeInstructionLike += len(p.CodeInstructionLike)
	}
	s.FailedAnswers = c.Failed
	for _, tp := range TruthParts(pk.Truth) {
		s.Parts.add(slices.ContainsFunc(c.Parts, func(p jobs.Part) bool {
			return p.File == tp.File && p.Type == tp.Type && p.FirstPage == tp.FirstPage && p.LastPage == tp.LastPage
		}))
	}
	// The checklist isn't scored here: it needs the context normalisation
	// derives from the packet (surgery and an implant billed), so Evaluate
	// scores it once the bills and discharge summaries are extracted.
	return s, nil
}

// Lines scores line-item extraction on a set of bills.
type Lines struct {
	// Bills are the bills answered, failed ones included.
	Bills  int `json:"bills"`
	Failed int `json:"bills_failed"`
	// WithoutTruth are bills grouping made that the truth hasn't, whose
	// every line is invented; NotFound are the truth's bills grouping
	// didn't make, whose every line is missed.
	WithoutTruth int `json:"bills_without_truth"`
	NotFound     int `json:"bills_not_found"`
	// Recall is matched over true lines, Precision matched over extracted.
	Recall    Ratio `json:"recall"`
	Precision Ratio `json:"precision"`
	// Exact values on matched lines.
	Amount      Ratio `json:"amount_exact"`
	ServiceDate Ratio `json:"service_date_exact"`
	Quantity    Ratio `json:"quantity_exact"`
	UnitPrice   Ratio `json:"unit_price_exact"`
	// AddUp are answered bills, failed ones excluded, whose lines add up to
	// the gross; Grounded are extracted lines whose amount is grounded.
	AddUp    Ratio `json:"bills_adding_up"`
	Grounded Ratio `json:"amounts_grounded"`
	// AmountsOnRow are extracted lines whose amount sits on the same text row
	// as their description, and UnitPricesOnRow those whose unit price does,
	// of the lines that print one (row grounding). RowOnlyFailures are lines
	// whose amount is grounded on its page but not on its row, which the draft
	// flags.
	AmountsOnRow    Ratio `json:"amounts_on_row"`
	UnitPricesOnRow Ratio `json:"unit_prices_on_row"`
	RowOnlyFailures int   `json:"amounts_grounded_on_the_page_not_on_the_row"`
	// SilentErrors are matched lines with a wrong amount that passed page and
	// row grounding and the bill's gross check.
	SilentErrors   int `json:"silent_errors"`
	SchemaFailures int `json:"schema_failures"`
	SchemaReasks   int `json:"schema_reasks"`
	Reextractions  int `json:"totals_reextractions"`
	RangeSplits    int `json:"range_splits"`
}

func (l *Lines) plus(o Lines) {
	l.Bills += o.Bills
	l.Failed += o.Failed
	l.WithoutTruth += o.WithoutTruth
	l.NotFound += o.NotFound
	l.Recall.plus(o.Recall)
	l.Precision.plus(o.Precision)
	l.Amount.plus(o.Amount)
	l.ServiceDate.plus(o.ServiceDate)
	l.Quantity.plus(o.Quantity)
	l.UnitPrice.plus(o.UnitPrice)
	l.AddUp.plus(o.AddUp)
	l.Grounded.plus(o.Grounded)
	l.AmountsOnRow.plus(o.AmountsOnRow)
	l.UnitPricesOnRow.plus(o.UnitPricesOnRow)
	l.RowOnlyFailures += o.RowOnlyFailures
	l.SilentErrors += o.SilentErrors
	l.SchemaFailures += o.SchemaFailures
	l.SchemaReasks += o.SchemaReasks
	l.Reextractions += o.Reextractions
	l.RangeSplits += o.RangeSplits
}

// The layout bucket of a bill: a hospital bill's layout, pharmacy for a
// pharmacy bill, and no_truth for a bill the truth hasn't.
const (
	layoutPharmacy = "pharmacy"
	layoutNoTruth  = "no_truth"
)

func layoutOf(b Bill) string {
	switch {
	case !b.Found:
		return layoutNoTruth
	case b.Truth.Type == datagen.DocPharmacyBill:
		return layoutPharmacy
	}
	return string(b.Truth.Layout)
}

// notFoundLines scores a truth bill grouping didn't make: every line missed.
func notFoundLines(tb datagen.TruthBill) Lines {
	return Lines{NotFound: 1, Recall: Ratio{Of: len(tb.Lines)}}
}

// scoreBill scores one answered bill against its truth.
func scoreBill(r BillResult) Lines {
	var s Lines
	s.Bills = 1
	got := r.Got
	for _, a := range got.Attempts {
		switch a.Outcome {
		case "schema_failure":
			s.SchemaFailures++
		case "max_tokens":
			s.RangeSplits++
		}
		if a.Kind == jobs.AttemptSchemaReask {
			s.SchemaReasks++
		}
	}
	if got.Reextraction != nil {
		s.Reextractions++
	}
	if r.Failed {
		s.Failed = 1
	}
	if !r.Bill.Found {
		s.WithoutTruth = 1
	}
	grounded, amountOnRow, priceOnRow, priceChecked := map[int]bool{}, map[int]bool{}, map[int]bool{}, map[int]bool{}
	addsUp := false
	for _, c := range got.Checks {
		switch {
		case c.Name == jobs.CheckAmountGrounded && c.Outcome == jobs.Pass:
			grounded[c.Line] = true
		case c.Name == jobs.CheckAmountOnRow && c.Outcome == jobs.Pass:
			amountOnRow[c.Line] = true
		case c.Name == jobs.CheckUnitPriceOnRow && c.Outcome != jobs.NotChecked:
			priceChecked[c.Line] = true
			priceOnRow[c.Line] = c.Outcome == jobs.Pass
		case c.Name == jobs.CheckGross && c.Outcome == jobs.Pass:
			addsUp = true
		}
	}
	if !r.Failed {
		s.AddUp.add(addsUp)
	}
	for i := range got.Lines {
		s.Grounded.add(grounded[i])
		s.AmountsOnRow.add(amountOnRow[i])
		if priceChecked[i] {
			s.UnitPricesOnRow.add(priceOnRow[i])
		}
		if grounded[i] && !amountOnRow[i] {
			s.RowOnlyFailures++
		}
	}
	var truth []datagen.TruthLine
	if r.Bill.Found {
		truth = r.Bill.Truth.Lines
	}
	match := MatchLines(got.Lines, truth)
	matched := 0
	for j, i := range match {
		s.Recall.Of++
		if i < 0 {
			continue
		}
		matched++
		s.Recall.N++
		l, t := got.Lines[i], truth[j]
		amountOK := l.Amount != nil && l.Amount.Paise == t.Amount.Paise
		s.Amount.add(amountOK)
		s.UnitPrice.add(l.UnitPrice != nil && l.UnitPrice.Paise == t.UnitPrice.Paise)
		q, whole := int64(0), false
		if l.Quantity != nil {
			q, whole = l.Quantity.Whole()
		}
		s.Quantity.add(whole && q == t.Quantity.Value)
		if t.ServiceDate == nil {
			s.ServiceDate.add(l.ServiceDate == nil)
		} else {
			s.ServiceDate.add(l.ServiceDate != nil && l.ServiceDate.String() == t.ServiceDate.Date)
		}
		if l.Amount != nil && !amountOK && grounded[i] && amountOnRow[i] && addsUp {
			s.SilentErrors++
		}
	}
	s.Precision = Ratio{N: matched, Of: len(got.Lines)}
	return s
}
