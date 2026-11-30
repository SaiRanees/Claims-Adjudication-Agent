package extraction

import (
	"slices"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// The code-side rules of normalisation (week 4, session 4). Each proposes a
// category, an Annexure A item or a treatment for a line and records the rule
// that fired. None decides: the classifier does (week 5), and a disagreement
// with a rule is a routing reason. Their words were chosen with the dev
// half's lines in view, and the test half's were never read.

// The rules, as the draft records them.
const (
	// RuleDefinition24 is Definition 24 (ICU charges): intensivist charges and
	// critical-care nursing are ICU charges when dated in an ICU segment.
	RuleDefinition24 = "definition-24"
	// RuleRoadAmbulanceName: the description names a road ambulance.
	RuleRoadAmbulanceName = "road-ambulance-name"
	// RuleImplantWords: the description names an implant or a device the
	// wording's category implants-devices covers. It exists for the packet
	// checklist (ADR 0017): an implant billed needs an implant invoice.
	RuleImplantWords = "implant-words"
	// RuleClaimTreatment ties a road-ambulance line to the claim's treatment,
	// which the discharge summary's procedure names (ADR 0012).
	RuleClaimTreatment = "claim-treatment"
	// RuleBillTreatment ties it to a cataract the bill's own lines name, for a
	// claim with no copied procedure (a packet with no discharge summary).
	RuleBillTreatment = "bill-treatment"
)

// hasWord reports whether any of the words is among the folded words.
func hasWord(words []string, any ...string) bool {
	return slices.ContainsFunc(any, func(w string) bool { return slices.Contains(words, w) })
}

// hasAll reports whether every one of the words is among the folded words.
func hasAll(words []string, all ...string) bool {
	return !slices.ContainsFunc(all, func(w string) bool { return !slices.Contains(words, w) })
}

// definition24 reports whether a description names an intensivist, or
// critical-care nursing: nursing with the ICU, critical care or intensive
// care. Plain nursing charges aren't: they stay the classifier's, even on an
// ICU day, and the engine flags the mismatch.
func definition24(words []string) bool {
	if hasWord(words, "intensivist") {
		return true
	}
	critical := hasWord(words, "icu") || hasAll(words, "critical", "care") || hasAll(words, "intensive", "care")
	return critical && hasWord(words, "nursing", "nurse")
}

// bucketKind reads which kind of room a line's description names, for
// inferring a stay (inferStayKind) and for nothing else: it is not a
// category. ICU wins over a bed.
func bucketKind(words []string) (rules.SegmentKind, bool) {
	switch {
	case hasWord(words, "icu", "intensivist") || hasAll(words, "critical", "care") || hasAll(words, "intensive", "care"):
		return rules.SegmentICU, true
	case hasWord(words, "operation", "theatre", "theater", "ot"):
		return "", false
	case hasWord(words, "room", "ward", "bed"):
		return rules.SegmentRoom, true
	}
	return "", false
}

// inferStayKind infers the kind of a stay nobody printed: the kind of the
// bills' room and ICU lines, when there is at least one and they are all of
// one kind. With none, or with both, nothing is inferred: a kind read from
// no line would be a guess from the absence of text (ADR 0019).
func inferStayKind(bills []ExtractedBill) (rules.SegmentKind, bool) {
	var kind rules.SegmentKind
	for _, b := range bills {
		for _, l := range b.Lines {
			k, ok := bucketKind(policyFold(l.Description.Text))
			switch {
			case !ok:
			case kind == "":
				kind = k
			case kind != k:
				return "", false
			}
		}
	}
	return kind, kind != ""
}

// implantWords name what an implants-devices line bills.
var implantWords = []string{"implant", "prosthesis", "stent", "pacemaker", "iol", "lens", "screw", "plate"}

func isImplant(words []string) bool {
	return hasWord(words, implantWords...) || hasAll(words, "tension", "band")
}

// claimTreatmentFact is the treatment the claim's procedure names.
type claimTreatmentFact struct {
	kind rules.TreatmentKind
	// eye is set for a cataract whose procedure names one eye.
	eye rules.Eye
	// rule says where the treatment was read: RuleClaimTreatment from the
	// copied procedure, RuleBillTreatment from the bill's own lines.
	rule string
}

// claimTreatment reads the treatment a copied procedure names: a cataract
// (phacoemulsification is its surgery), or a C.I.6 modern treatment by the
// lookup. It is nil with no procedure, and for a procedure with neither.
func claimTreatment(procedure *Copied, idx *policy.Index) *claimTreatmentFact {
	if procedure == nil || procedure.Text == "" {
		return nil
	}
	words := policyFold(procedure.Text)
	switch {
	case hasWord(words, "cataract", "phacoemulsification"):
		return &claimTreatmentFact{kind: rules.TreatmentCataract, eye: eyeNamed(words), rule: RuleClaimTreatment}
	case idx != nil && len(idx.ModernTreatment(procedure.Text)) > 0:
		return &claimTreatmentFact{kind: rules.TreatmentModernTreatment, rule: RuleClaimTreatment}
	}
	return nil
}

// billTreatment is the treatment a claim with no copied procedure shows on
// its bills: a cataract, when a line's description names cataract surgery.
// It is the only evidence such a claim has (a packet with no discharge
// summary prints no procedure), so the tie it supports is recorded under its
// own rule, RuleBillTreatment. The eye is the one the cataract lines name, or
// none when they name neither or name both. Only a cataract is read this way:
// a C.I.6 treatment needs a procedure to match.
func billTreatment(bills []ExtractedBill) *claimTreatmentFact {
	found, conflict := false, false
	var eye rules.Eye
	for _, b := range bills {
		for _, l := range b.Lines {
			words := policyFold(l.Description.Text)
			if !hasWord(words, "cataract", "phacoemulsification") {
				continue
			}
			found = true
			switch e := eyeNamed(words); {
			case e == rules.EyeNone:
			case eye == rules.EyeNone:
				eye = e
			case eye != e:
				conflict = true
			}
		}
	}
	switch {
	case !found:
		return nil
	case conflict:
		eye = rules.EyeNone
	}
	return &claimTreatmentFact{kind: rules.TreatmentCataract, eye: eye, rule: RuleBillTreatment}
}

// eyeNamed is the eye words name, or none when they name neither or both.
func eyeNamed(words []string) rules.Eye {
	left, right := hasAll(words, "left", "eye"), hasAll(words, "right", "eye")
	switch {
	case left && !right:
		return rules.EyeLeft
	case right && !left:
		return rules.EyeRight
	}
	return rules.EyeNone
}

// inICU reports whether a date is in an ICU segment.
func inICU(segs []rules.Segment, d rules.Date) bool {
	return slices.ContainsFunc(segs, func(s rules.Segment) bool {
		return s.Kind == rules.SegmentICU && !d.Before(s.From) && !d.After(s.To)
	})
}

// applyCodeRules runs the rules on one line and records what they propose.
// A line gets at most one category candidate, the first of: Definition 24,
// a road ambulance, an implant. An ambulance line follows the claim's
// treatment (ADR 0012); the Annexure A lookup is run on every line.
func applyCodeRules(out *DraftLine, l ExtractedLine, segs []rules.Segment, treatment *claimTreatmentFact, idx *policy.Index) {
	words := policyFold(l.Description.Text)
	switch {
	case definition24(words) && l.ServiceDate != nil && inICU(segs, *l.ServiceDate):
		out.Category = &CategoryCandidate{Category: rules.CategoryICUCharges, Rule: RuleDefinition24, Clause: "Definition 24"}
	case hasAll(words, "road", "ambulance"):
		out.Category = &CategoryCandidate{Category: rules.CategoryRoadAmbulance, Rule: RuleRoadAmbulanceName, Clause: "C.I.1.1(v)"}
		if treatment != nil {
			eye := treatment.eye
			if treatment.kind == rules.TreatmentCataract && eye == rules.EyeNone {
				eye = eyeNamed(words)
			}
			if treatment.kind == rules.TreatmentCataract && eye == rules.EyeNone {
				out.Flags = addFlag(out.Flags, FlagTreatmentEyeUnknown)
			} else {
				out.Treatment = &TreatmentCandidate{Kind: treatment.kind, Eye: eye, Rule: treatment.rule}
			}
		}
	case isImplant(words):
		out.Category = &CategoryCandidate{Category: rules.CategoryImplantsDevices, Rule: RuleImplantWords}
	}
	if idx != nil {
		for _, m := range idx.Annexure(l.Description.Text) {
			out.Items = append(out.Items, ItemCandidate{ID: m.Item.ID(), List: m.Item.List, Rule: string(m.Rule), Matched: m.Matched})
		}
	}
}

// policyFold folds a description into the lower-case words the lookups use.
func policyFold(s string) []string { return policy.Fold(s) }
