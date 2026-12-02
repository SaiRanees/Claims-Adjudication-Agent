package extraction

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
)

// implantMissedCondition is the dev claim whose listed 36-month condition (a
// total hip replacement) the classifier didn't propose, at confidence 90
// (session 1). ADR 0022's backstop must route it.
const implantMissedCondition = "seeded-surgery-implant-05"

// TestDevAdjudication runs the dev half, replayed from the committed
// cassettes, through the classifier's answer, the engine on the truth's cover
// and routing, and prints payable exact match, silent errors and the share
// routed (week 5, session 2). The thresholds in routing.yaml are set from this
// printout. It gates the run's shape only: every claim has an adjudication or
// the reasons it has none, every draft flag is one routing knows, and the
// claim with the missed listed condition is routed with condition_judgment.
// The figures are the end-to-end eval's to gate (session 7).
func TestDevAdjudication(t *testing.T) {
	res, _ := replayDevHalf(t)
	cfg, err := review.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	all, err := AdjudicateAll(res, preparedDevHalf(t), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 57 {
		t.Errorf("%d claims adjudicated, want the dev half's 57", len(all))
	}
	known := jobs.DraftFlags()
	var b strings.Builder
	var computed, exact, routed, silent, mismatched int
	reasons := map[string]int{}
	causes := map[string]int{}
	var differ, notComputable []ClaimAdjudication
	fmt.Fprintf(&b, "%-40s %-7s %14s %14s  %s\n", "claim", "group", "payable", "truth", "reasons")
	for _, a := range all {
		o := a.Outcome
		for _, f := range a.Draft.Draft.Flags {
			if !slices.Contains(known, f) {
				t.Errorf("%s: draft flag %q isn't in extraction.DraftFlags", a.Packet, f)
			}
		}
		for _, l := range a.Draft.Draft.Lines {
			for _, f := range l.Flags {
				if !slices.Contains(known, f) {
					t.Errorf("%s %s: line flag %q isn't in extraction.DraftFlags", a.Packet, l.Label, f)
				}
			}
		}
		for _, r := range o.Reasons {
			reasons[r]++
			if !slices.Contains(review.Reasons(), r) {
				t.Errorf("%s: reason %q isn't in the closed set", a.Packet, r)
			}
		}
		if len(o.Reasons) > 0 {
			routed++
		}
		if slices.Contains(o.Reasons, review.ReasonClaimedAmountMismatch) {
			mismatched++
		}
		got := "-"
		switch {
		case o.Result != nil:
			computed++
			got = fmt.Sprint(int64(o.Result.Payable))
			if o.Result.Payable == a.Truth.Payable {
				exact++
			} else {
				differ = append(differ, a)
				if len(o.Reasons) == 0 {
					silent++
				}
			}
		case len(o.NotComputable) == 0:
			t.Errorf("%s: no adjudication and no reason why", a.Packet)
		default:
			notComputable = append(notComputable, a)
			if !slices.Contains(o.Reasons, review.ReasonNotComputable) {
				t.Errorf("%s: not computable but not routed with %s", a.Packet, review.ReasonNotComputable)
			}
		}
		for _, c := range conditionCauses(a) {
			causes[c]++
		}
		fmt.Fprintf(&b, "%-40s %-7s %14s %14d  %s\n", a.Packet, a.Group, got, int64(a.Truth.Payable), strings.Join(o.Reasons, " "))
	}

	fmt.Fprintf(&b, "\ncomputed %d of %d; payable exact %d of %d computed; routed (a reason) %d of %d; silent errors (payable wrong, no reason) %d\n",
		computed, len(all), exact, computed, routed, len(all), silent)
	fmt.Fprintf(&b, "claimed_amount_mismatch on %d claims\n", mismatched)
	b.WriteString("\nreasons by claims:\n")
	for _, r := range slices.SortedFunc(maps.Keys(reasons), func(x, y string) int { return cmp.Or(cmp.Compare(reasons[y], reasons[x]), cmp.Compare(x, y)) }) {
		fmt.Fprintf(&b, "  %-32s %d\n", r, reasons[r])
	}
	b.WriteString("\ncondition_judgment by cause (a claim can have several):\n")
	for _, c := range slices.Sorted(maps.Keys(causes)) {
		fmt.Fprintf(&b, "  %-40s %d\n", c, causes[c])
	}
	b.WriteString("\nclaims whose payable differs from the truth's:\n")
	for _, a := range differ {
		fmt.Fprintf(&b, "  %s: payable %d, truth %d (%+d); reasons %v\n", a.Packet, int64(a.Outcome.Result.Payable), int64(a.Truth.Payable),
			int64(a.Outcome.Result.Payable)-int64(a.Truth.Payable), a.Outcome.Reasons)
		for _, d := range a.LineDifferences() {
			fmt.Fprintf(&b, "    %s (truth %s) %q: ran as %s, truth %s; payable %d, truth %d\n",
				d.Label, orNone(d.TruthID), d.Description, d.Got, d.Want, d.GotPaise, d.WantPaise)
		}
	}
	b.WriteString("\nwhat the checklist finds missing, on claims routed with incomplete_packet:\n")
	for _, a := range all {
		if len(a.Missing) > 0 {
			fmt.Fprintf(&b, "  %s: %v\n", a.Packet, a.Missing)
		}
	}
	b.WriteString("\nclaims the engine couldn't run:\n")
	for _, a := range notComputable {
		fmt.Fprintf(&b, "  %s: %v; reasons %v\n", a.Packet, a.Outcome.NotComputable, a.Outcome.Reasons)
	}
	t.Log("\n" + b.String())

	i := slices.IndexFunc(all, func(a ClaimAdjudication) bool { return a.Packet == implantMissedCondition })
	if i < 0 {
		t.Fatalf("%s isn't in the dev half", implantMissedCondition)
	}
	a := all[i]
	if !slices.Contains(a.Outcome.Reasons, review.ReasonConditionJudgment) {
		t.Errorf("%s: reasons %v, want %s (the listed condition the classifier missed)", a.Packet, a.Outcome.Reasons, review.ReasonConditionJudgment)
	}
	t.Logf("%s: classifier condition %+v; lookup groups %v; condition causes %v",
		a.Packet, a.Classification.Condition, a.Outcome.LookupGroups, conditionCauses(a))
}

// conditionCauses names why a claim has condition_judgment: what the
// classifier answered, the accident flag, and the backstop.
func conditionCauses(a ClaimAdjudication) []string {
	var out []string
	c := a.Classification
	if c != nil && c.Valid {
		cond := c.Condition
		if cond.ListedGroup != "" {
			out = append(out, "classifier proposes a listed condition")
		}
		switch cond.PreExisting {
		case "yes":
			out = append(out, "pre-existing yes")
		case "unknown":
			out = append(out, "pre-existing unknown")
		}
		if cond.ListedGroup == "" && cond.PreExisting == "no" && review.ConditionNeedsJudgment(cond, a.Draft.Draft.Claim.Accident) {
			out = append(out, "accident reading")
		}
	}
	if slices.Contains(a.Draft.Draft.Flags, jobs.FlagAccidentUnrecognised) {
		out = append(out, "accident_unrecognised")
	}
	proposed := ""
	if c != nil && c.Valid {
		proposed = c.Condition.ListedGroup
	}
	for _, g := range a.Outcome.LookupGroups {
		if g != proposed {
			out = append(out, "backstop: lookup finds "+g)
		}
	}
	return out
}
