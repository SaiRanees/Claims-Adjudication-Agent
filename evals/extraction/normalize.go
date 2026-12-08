package extraction

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

// Normalisation in the eval (week 4, session 4): the draft of the engine's
// facts that jobs.Normalize makes from what extraction gave, scored against
// the truth's engine facts (ADR 0019). The claim's own dates and amount, and
// the hospital register, are inputs, as the cover is: the truth supplies them,
// and extraction doesn't produce them.

// ClaimedAmountOf is the amount the claim asks for: the claim form's, or with
// no claim form the bills' net totals added.
func ClaimedAmountOf(tr datagen.Truth) (int64, error) {
	for _, d := range tr.Other {
		for _, f := range d.Fields {
			if d.Type == datagen.DocClaimForm && f.Name == "claimed_amount" {
				v, err := strconv.ParseInt(f.Value, 10, 64)
				if err != nil {
					return 0, fmt.Errorf("claimed amount %q: %w", f.Value, err)
				}
				return v, nil
			}
		}
	}
	var sum int64
	for _, b := range tr.Bills {
		sum += b.Totals.Net.Paise
	}
	return sum, nil
}

// ClaimInputOf is the claim's own record, as the truth has it.
func ClaimInputOf(tr datagen.Truth) (jobs.ClaimInput, error) {
	adm, err := rules.ParseDate(tr.Claim.Admission)
	if err != nil {
		return jobs.ClaimInput{}, fmt.Errorf("%s: admission: %w", tr.Scenario, err)
	}
	dis, err := rules.ParseDate(tr.Claim.Discharge)
	if err != nil {
		return jobs.ClaimInput{}, fmt.Errorf("%s: discharge: %w", tr.Scenario, err)
	}
	amount, err := ClaimedAmountOf(tr)
	if err != nil {
		return jobs.ClaimInput{}, err
	}
	return jobs.ClaimInput{Admission: adm, Discharge: dis, ClaimedPaise: amount}, nil
}

// RegisterOf is the hospital register the specs imply: each scenario's
// hospital, by the registration number its pages print, with the spec's
// differential billing. A registration number two specs share must agree.
func RegisterOf(specs []datagen.Spec) ([]jobs.Hospital, error) {
	var out []jobs.Hospital
	for _, s := range specs {
		h := jobs.Hospital{Registration: s.Hospital.Registration, Name: s.Hospital.Name, DifferentialBilling: rules.Answer(s.Facts.DifferentialBilling)}
		i := slices.IndexFunc(out, func(o jobs.Hospital) bool { return o.Registration == h.Registration })
		switch {
		case i < 0:
			out = append(out, h)
		case out[i].DifferentialBilling != h.DifferentialBilling:
			return nil, fmt.Errorf("%s: registration %s has differential billing %q, an earlier spec has %q", s.ID, h.Registration, h.DifferentialBilling, out[i].DifferentialBilling)
		}
	}
	slices.SortFunc(out, func(a, b jobs.Hospital) int { return cmp.Compare(a.Registration, b.Registration) })
	return out, nil
}

// PacketDraft is one packet's draft and the context the checklist derives
// from it.
type PacketDraft struct {
	Packet  string
	Group   string
	Input   jobs.NormalizeInput
	Draft   jobs.Draft
	Context jobs.ClaimContext
}

// NormalizePacket normalises one packet from its parts, the pages as the
// classifier saw them, and what extraction gave, with the register and the
// wording's lookups.
func NormalizePacket(pk Packet, pages []jobs.ClassifiedPage, parts []jobs.Part, bills []jobs.ExtractedBill, facts []jobs.ExtractedFacts,
	register []jobs.Hospital, idx *policy.Index) (PacketDraft, error) {
	claim, err := ClaimInputOf(pk.Truth)
	if err != nil {
		return PacketDraft{}, err
	}
	claim.MemberName = pk.Member
	in := jobs.NormalizeInput{Claim: claim, Files: pk.FileNames(), Parts: parts, Pages: pages, Bills: bills, Facts: facts, Register: register, Index: idx}
	d := jobs.Normalize(in)
	return PacketDraft{Packet: pk.ID, Group: pk.Group, Input: in, Draft: d, Context: d.ClaimContext(claim.ClaimedPaise, parts)}, nil
}

// FlagCount is how many packets carry a flag.
type FlagCount struct {
	Flag    string `json:"flag"`
	Packets int    `json:"packets"`
}

// Rules scores the code-side rules, as n of N.
type Rules struct {
	// Definition24Decided: a line the rule made icu-charges is icu-charges in
	// the truth. Definition24Expected: every truth icu-charges line that names
	// an intensivist was made so.
	Definition24Decided  Ratio `json:"definition_24_decided"`
	Definition24Expected Ratio `json:"definition_24_expected"`
	// TiesDecided: a tie the rule made is the truth's. TiesExpected: every
	// truth road-ambulance line tied to a treatment was tied to it.
	TiesDecided  Ratio `json:"ties_decided"`
	TiesExpected Ratio `json:"ties_expected"`
	// AnnexureListed: every truth line that matches an Annexure A item has it
	// among its candidates. AnnexureUnlisted counts lines the truth doesn't
	// list that have a candidate.
	AnnexureListed   Ratio `json:"annexure_listed"`
	AnnexureUnlisted int   `json:"annexure_unlisted_with_a_candidate"`
	// ImplantLines: every truth implants-devices line has the implant
	// candidate. ImplantExtra counts other lines that have it.
	ImplantLines Ratio `json:"implant_lines"`
	ImplantExtra int   `json:"implant_candidates_on_other_lines"`
}

func (r *Rules) plus(o Rules) {
	r.Definition24Decided.plus(o.Definition24Decided)
	r.Definition24Expected.plus(o.Definition24Expected)
	r.TiesDecided.plus(o.TiesDecided)
	r.TiesExpected.plus(o.TiesExpected)
	r.AnnexureListed.plus(o.AnnexureListed)
	r.AnnexureUnlisted += o.AnnexureUnlisted
	r.ImplantLines.plus(o.ImplantLines)
	r.ImplantExtra += o.ImplantExtra
}

// Normalization scores the draft against the truth's engine facts. A field
// is scored only on the packets that print it: the dates and the condition
// facts on a packet with a discharge summary, the stay on one that prints it,
// and the register's answer where a registration number was copied.
type Normalization struct {
	Packets int `json:"packets"`
	// Skipped are packets not normalised, because a bill or a discharge
	// summary has no answer yet or its step failed.
	Skipped int `json:"packets_skipped"`
	// Dates: both dates equal the truth's, on packets whose discharge summary
	// prints them. ClaimDates counts packets that took the claim's own.
	Dates      Ratio `json:"dates"`
	ClaimDates int   `json:"packets_with_the_claims_own_dates"`
	// Stay: the printed stay equals the truth's segments. Inferred: the
	// inferred segment is the truth's stay with same-kind neighbours merged,
	// scored on its own. NoStay counts packets left with no stay.
	Stay     Ratio `json:"stay_printed"`
	Inferred Ratio `json:"stay_inferred"`
	NoStay   int   `json:"stay_none"`
	// LineCount: the draft has as many lines as the truth. Lines: each truth
	// line has a draft line on its page, in order, with its date, quantity,
	// unit price, amount and description.
	LineCount Ratio `json:"line_count"`
	Lines     Ratio `json:"lines"`
	Discount  Ratio `json:"bill_discount"`
	// Differential: the register's answer where a registration number was
	// copied, and unknown where none was.
	Differential Ratio `json:"differential_billing"`
	Accident     Ratio `json:"accident"`
	Onset        Ratio `json:"onset"`
	Rules        Rules `json:"rules"`
	// SurgeryDiffers and ImplantDiffers count packets whose derived checklist
	// context differs from the truth's, which moves the checklist's items.
	SurgeryDiffers int         `json:"checklist_surgery_differs_from_truth"`
	ImplantDiffers int         `json:"checklist_implant_differs_from_truth"`
	Flags          []FlagCount `json:"flags"`
}

func (n *Normalization) plus(o Normalization) {
	n.Packets += o.Packets
	n.Skipped += o.Skipped
	n.Dates.plus(o.Dates)
	n.ClaimDates += o.ClaimDates
	n.Stay.plus(o.Stay)
	n.Inferred.plus(o.Inferred)
	n.NoStay += o.NoStay
	n.LineCount.plus(o.LineCount)
	n.Lines.plus(o.Lines)
	n.Discount.plus(o.Discount)
	n.Differential.plus(o.Differential)
	n.Accident.plus(o.Accident)
	n.Onset.plus(o.Onset)
	n.Rules.plus(o.Rules)
	n.SurgeryDiffers += o.SurgeryDiffers
	n.ImplantDiffers += o.ImplantDiffers
	for _, f := range o.Flags {
		i := slices.IndexFunc(n.Flags, func(c FlagCount) bool { return c.Flag == f.Flag })
		if i < 0 {
			n.Flags = append(n.Flags, f)
		} else {
			n.Flags[i].Packets += f.Packets
		}
	}
	slices.SortFunc(n.Flags, func(a, b FlagCount) int { return cmp.Compare(a.Flag, b.Flag) })
}

// truthLinePair is a truth bill line with the engine fact it prints.
type truthLinePair struct {
	line datagen.TruthLine
	fact datagen.LineSpec
}

// pairTruthLines lists the truth's bill lines with their engine facts, keyed
// by the file and page that print them, each page's lines in printed order.
func pairTruthLines(tr datagen.Truth) map[string][]truthLinePair {
	facts := map[string]datagen.LineSpec{}
	for _, l := range tr.Engine.Facts.Lines {
		facts[l.ID] = l
	}
	out := map[string][]truthLinePair{}
	for _, b := range tr.Bills {
		for _, l := range b.Lines {
			k := pageKey(b.File, l.Page)
			out[k] = append(out[k], truthLinePair{line: l, fact: facts[l.Line]})
		}
	}
	return out
}

// mergeStay joins neighbouring segments of one kind: a stay that is one kind
// of room throughout, however its rows were cut.
func mergeStay(segs []datagen.SegmentSpec) []datagen.SegmentSpec {
	var out []datagen.SegmentSpec
	for _, s := range segs {
		if n := len(out); n > 0 && out[n-1].Kind == s.Kind {
			out[n-1].To = s.To
			continue
		}
		out = append(out, s)
	}
	return out
}

func sameSegments(got []jobs.DraftSegment, want []datagen.SegmentSpec) bool {
	return slices.EqualFunc(got, want, func(g jobs.DraftSegment, w datagen.SegmentSpec) bool {
		return g.From == w.From && g.To == w.To && string(g.Kind) == w.Kind
	})
}

// scoreNormalization scores one packet's draft against its truth.
func scoreNormalization(pd PacketDraft, tr datagen.Truth) (Normalization, error) {
	var s Normalization
	s.Packets = 1
	d := pd.Draft
	printed := PrintedFacts(tr)
	facts := tr.Engine.Facts

	if printed.Fields[FactAdmission] && printed.Fields[FactDischarge] {
		s.Dates.add(d.Admission == tr.Claim.Admission && d.Discharge == tr.Claim.Discharge)
	} else {
		s.ClaimDates = 1
	}
	switch {
	case printed.Fields[FactStay]:
		s.Stay.add(sameSegments(d.Segments, facts.Segments))
	case slices.Contains(d.Flags, jobs.FlagStayInferred):
		merged := mergeStay(facts.Segments)
		s.Inferred.add(len(merged) == 1 && sameSegments(d.Segments, merged))
	case slices.Contains(d.Flags, jobs.FlagNoStay):
		s.NoStay = 1
	}
	s.Discount.add(d.BillDiscountPaise == facts.BillDiscount)
	if printed.Fields[FactRegistration] {
		s.Differential.add(string(d.DifferentialBilling) == facts.DifferentialBilling)
	} else {
		s.Differential.add(d.DifferentialBilling == rules.AnswerUnknown)
	}
	if printed.Fields[FactAccident] {
		s.Accident.add(d.Claim.Accident != nil && *d.Claim.Accident == tr.Claim.Accident)
	}
	if printed.Fields[FactOnset] {
		s.Onset.add(d.Claim.Onset != nil && *d.Claim.Onset == tr.Claim.Onset)
	}

	// The lines, matched to the truth's by the page that prints them and their
	// order on it.
	byPage := map[string][]jobs.DraftLine{}
	for _, l := range d.Lines {
		k := pageKey(l.File, l.Page)
		byPage[k] = append(byPage[k], l)
	}
	truthByPage := pairTruthLines(tr)
	total := 0
	for _, k := range slices.Sorted(func(yield func(string) bool) {
		for k := range truthByPage {
			if !yield(k) {
				return
			}
		}
	}) {
		want, got := truthByPage[k], byPage[k]
		total += len(want)
		for i, w := range want {
			var l *jobs.DraftLine
			if i < len(got) {
				l = &got[i]
			}
			s.Lines.add(l != nil && lineEqual(*l, w.line))
			s.Rules.plus(scoreRules(l, w))
		}
		for _, l := range got[min(len(got), len(want)):] {
			s.Rules.plus(scoreExtraLine(l))
		}
	}
	for k, got := range byPage {
		if _, ok := truthByPage[k]; !ok {
			for _, l := range got {
				s.Rules.plus(scoreExtraLine(l))
			}
		}
	}
	s.LineCount.add(len(d.Lines) == total)

	truthCtx, err := ClaimContextOf(tr)
	if err != nil {
		return s, err
	}
	s.SurgeryDiffers = boolInt(pd.Context.Surgery != truthCtx.Surgery)
	s.ImplantDiffers = boolInt(pd.Context.ImplantBilled != truthCtx.ImplantBilled)
	for _, f := range d.Flags {
		s.Flags = append(s.Flags, FlagCount{Flag: f, Packets: 1})
	}
	return s, nil
}

// lineEqual: a draft line has the printed line's date, quantity, unit price,
// amount and description.
func lineEqual(l jobs.DraftLine, w datagen.TruthLine) bool {
	sameDate := l.ServiceDate == nil && w.ServiceDate == nil ||
		l.ServiceDate != nil && w.ServiceDate != nil && *l.ServiceDate == w.ServiceDate.Date
	return sameDate &&
		l.Quantity != nil && *l.Quantity == w.Quantity.Value &&
		l.UnitPrice != nil && *l.UnitPrice == w.UnitPrice.Paise &&
		l.Amount != nil && *l.Amount == w.Amount.Paise &&
		l.Description.Text == w.Description
}

// scoreRules scores the code-side rules on one truth line and the draft line
// matched to it, which is nil when the draft has none.
func scoreRules(l *jobs.DraftLine, w truthLinePair) Rules {
	var r Rules
	cat := rules.Category(w.fact.Category)
	if cat == rules.CategoryICUCharges && strings.Contains(strings.ToLower(w.line.Description), "intensivist") {
		r.Definition24Expected.add(l != nil && l.Category != nil && l.Category.Rule == jobs.RuleDefinition24 && l.Category.Category == rules.CategoryICUCharges)
	}
	if cat == rules.CategoryRoadAmbulance && w.fact.Treatment.Kind != "" {
		r.TiesExpected.add(l != nil && l.Treatment != nil && string(l.Treatment.Kind) == w.fact.Treatment.Kind && string(l.Treatment.Eye) == w.fact.Treatment.Eye)
	}
	if w.line.Annexure != "" {
		r.AnnexureListed.add(l != nil && slices.ContainsFunc(l.Items, func(c jobs.ItemCandidate) bool { return c.ID == w.line.Annexure }))
	} else if l != nil && len(l.Items) > 0 {
		r.AnnexureUnlisted++
	}
	if cat == rules.CategoryImplantsDevices {
		r.ImplantLines.add(l != nil && l.Category != nil && l.Category.Category == rules.CategoryImplantsDevices)
	}
	if l == nil {
		return r
	}
	if l.Category != nil && l.Category.Rule == jobs.RuleDefinition24 {
		r.Definition24Decided.add(cat == rules.CategoryICUCharges)
	}
	if l.Treatment != nil {
		r.TiesDecided.add(string(l.Treatment.Kind) == w.fact.Treatment.Kind && string(l.Treatment.Eye) == w.fact.Treatment.Eye)
	}
	if l.Category != nil && l.Category.Category == rules.CategoryImplantsDevices && cat != rules.CategoryImplantsDevices {
		r.ImplantExtra++
	}
	return r
}

// scoreExtraLine scores a draft line that has no truth line: whatever a rule
// decided on it is wrong.
func scoreExtraLine(l jobs.DraftLine) Rules {
	var r Rules
	if l.Category != nil && l.Category.Rule == jobs.RuleDefinition24 {
		r.Definition24Decided.add(false)
	}
	if l.Treatment != nil {
		r.TiesDecided.add(false)
	}
	if l.Category != nil && l.Category.Category == rules.CategoryImplantsDevices {
		r.ImplantExtra++
	}
	if len(l.Items) > 0 {
		r.AnnexureUnlisted++
	}
	return r
}

// scoreChecklist compares the checklist the packet derives with the one the
// truth requires, item by item over every type either requires: an item is
// right when both require it and agree on whether it is present. The truth's
// checklist is built from the truth's own documents and context, the derived
// one from the parts grouping made and the draft's context.
func scoreChecklist(tr datagen.Truth, parts []jobs.Part, derived jobs.ClaimContext) (Ratio, error) {
	truthCtx, err := ClaimContextOf(tr)
	if err != nil {
		return Ratio{}, err
	}
	var truthDocs []jobs.PageType
	for _, d := range tr.Documents {
		truthDocs = append(truthDocs, PageTypeOf(d))
	}
	want := jobs.Checklist(truthDocs, truthCtx)
	got := jobs.Checklist(jobs.PartTypes(parts), derived)
	var r Ratio
	for _, w := range want {
		i := slices.IndexFunc(got, func(g jobs.ChecklistItem) bool { return g.Type == w.Type })
		r.add(i >= 0 && got[i] == w)
	}
	for _, g := range got {
		if !slices.ContainsFunc(want, func(w jobs.ChecklistItem) bool { return w.Type == g.Type }) {
			r.add(false)
		}
	}
	return r, nil
}

// wordingUIN is the wording the eval's packets are drawn from.
const wordingUIN = "GODHLIP24179V022324"

// registerFor is the register of the packets' own specs, from the scenarios
// and the adversarial set, so a half never reads the other's specs.
func registerFor(packets []Packet) ([]jobs.Hospital, error) {
	specs, err := Specs()
	if err != nil {
		return nil, err
	}
	adversarial, err := Adversarial()
	if err != nil {
		return nil, err
	}
	inRun := map[string]bool{}
	for _, pk := range packets {
		inRun[pk.ID] = true
	}
	specs = slices.DeleteFunc(append(specs, adversarial...), func(s datagen.Spec) bool { return !inRun[s.ID] })
	return RegisterOf(specs)
}

// normalizeAll normalises every packet whose bills and discharge summaries
// all have an answer, and scores the drafts and the checklist each derives.
// A packet with a part still unanswered is counted as skipped, and its
// checklist isn't scored.
func normalizeAll(res *Result, m *Metrics, packets []Packet, bills LineRun, facts FactsRun) error {
	register, err := registerFor(packets)
	if err != nil {
		return err
	}
	idx, err := policy.ForWording(wordingUIN)
	if err != nil {
		return err
	}
	for _, c := range res.Classified {
		pk := c.Packet
		expectedBills, err := Bills(c)
		if err != nil {
			return err
		}
		expectedFacts, err := FactsItems(c)
		if err != nil {
			return err
		}
		var gotBills []jobs.ExtractedBill
		answeredBills, answeredFacts := 0, 0
		for _, r := range bills.Results {
			if r.Bill.Packet == pk.ID {
				answeredBills++
				if !r.Failed {
					gotBills = append(gotBills, r.Got)
				}
			}
		}
		var gotFacts []jobs.ExtractedFacts
		for _, r := range facts.Results {
			if r.Item.Packet == pk.ID {
				answeredFacts++
				if !r.Failed {
					gotFacts = append(gotFacts, r.Got)
				}
			}
		}
		if !c.Complete() || answeredBills < len(expectedBills) || answeredFacts < len(expectedFacts) {
			for _, g := range []string{pk.Group, GroupAll} {
				n := m.Normalization[g]
				n.plus(Normalization{Packets: 1, Skipped: 1})
				m.Normalization[g] = n
			}
			continue
		}
		pd, err := NormalizePacket(pk, c.Pages, c.Parts, gotBills, gotFacts, register, idx)
		if err != nil {
			return err
		}
		res.Drafts = append(res.Drafts, pd)
		s, err := scoreNormalization(pd, pk.Truth)
		if err != nil {
			return err
		}
		checklist, err := scoreChecklist(pk.Truth, c.Parts, pd.Context)
		if err != nil {
			return err
		}
		checklistV2, err := scoreChecklistV2(pk.Truth, c.Parts, pd.Context)
		if err != nil {
			return err
		}
		for _, g := range []string{pk.Group, GroupAll} {
			n := m.Normalization[g]
			n.plus(s)
			m.Normalization[g] = n
			cs := m.Classification[g]
			cs.Checklist.plus(checklist)
			cs.ChecklistV2.plus(checklistV2)
			m.Classification[g] = cs
		}
	}
	// Every group is listed, so a group with no packet reads 0.
	for _, g := range []string{GroupGolden, GroupSeeded, GroupAll} {
		n := m.Normalization[g]
		if n.Flags == nil {
			n.Flags = []FlagCount{}
		}
		m.Normalization[g] = n
	}
	return nil
}

// TruthPayable is what the engine pays on the packet's truth: the amount checklist_v2 judges KYC
// by (ADR 0025).
func TruthPayable(tr datagen.Truth) (int64, error) {
	reg, err := rulepacks.Registry()
	if err != nil {
		return 0, err
	}
	e := tr.Engine
	period, cover, facts, err := datagen.EngineInput(e.Policy, e.Cover, e.Facts)
	if err != nil {
		return 0, err
	}
	pack, err := reg.Select(period, facts.Admission)
	if err != nil {
		return 0, err
	}
	res, err := rules.Adjudicate(pack, facts, cover)
	if err != nil {
		return 0, fmt.Errorf("the engine on the truth: %w", err)
	}
	return int64(res.Payable), nil
}

// scoreChecklistV2 compares checklist_v2 as the packet derives it with the truth's, item by item
// over every item either requires: an item is right when both require it and agree on whether it
// is present. The truth requires surgery, an implant, an investigation and KYC from its own
// engine facts and the engine's payable. The packet derives the first two from the draft and
// KYC from the claimed amount, as the ask does, and derives no investigation requirement before
// the line classifier runs (ADR 0025).
func scoreChecklistV2(tr datagen.Truth, parts []jobs.Part, derived jobs.ClaimContext) (Ratio, error) {
	truthCtx, err := ClaimContextOf(tr)
	if err != nil {
		return Ratio{}, err
	}
	payable, err := TruthPayable(tr)
	if err != nil {
		return Ratio{}, err
	}
	v2 := jobs.ContextV2{Surgery: truthCtx.Surgery, ImplantBilled: truthCtx.ImplantBilled, KYCAmountPaise: payable}
	for _, l := range tr.Engine.Facts.Lines {
		if rules.Category(l.Category) == rules.CategoryDiagnostics {
			v2.InvestigationBilled = true
		}
	}
	var truthDocs []jobs.PageType
	for _, d := range tr.Documents {
		truthDocs = append(truthDocs, PageTypeOf(d))
	}
	want := jobs.ChecklistV2(truthDocs, v2)
	got := jobs.ChecklistV2(jobs.PartTypes(parts), jobs.ContextV2{
		Surgery: derived.Surgery, ImplantBilled: derived.ImplantBilled, KYCAmountPaise: derived.ClaimedPaise,
	})
	var r Ratio
	for i, w := range want {
		if !w.Required && !got[i].Required {
			continue
		}
		r.add(w == got[i])
	}
	return r, nil
}
