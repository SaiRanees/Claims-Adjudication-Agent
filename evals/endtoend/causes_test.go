package endtoend

import (
	"slices"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/engine"
	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

// workedExample is golden case 01 (architecture.md's worked example): a
// truth whose five lines L01 to L05 print on one bill.
func workedExample(t *testing.T) (engine.Case, *rules.Pack) {
	t.Helper()
	cases, err := engine.Cases()
	if err != nil {
		t.Fatal(err)
	}
	reg, err := rulepacks.Registry()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if c.ID == "01-worked-example" {
			pack, err := reg.Select(c.Period, c.Facts.Admission)
			if err != nil {
				t.Fatal(err)
			}
			return c, pack
		}
	}
	t.Fatal("no golden case 01")
	return engine.Case{}, nil
}

// claimOn adjudicates run facts against the worked example's truth, with the
// claim's reasons, the classified lines, the draft lines' flags by label and
// the draft's own flags.
func claimOn(t *testing.T, run rules.Facts, reasons []string, classified []jobs.ClassifiedLine, lineFlags map[string][]string, draftFlags []string) extraction.ClaimAdjudication {
	t.Helper()
	c, pack := workedExample(t)
	truth, err := rules.Adjudicate(pack, c.Facts, c.Cover)
	if err != nil {
		t.Fatal(err)
	}
	res, err := rules.Adjudicate(pack, run, c.Cover)
	if err != nil {
		t.Fatal(err)
	}
	a := extraction.ClaimAdjudication{
		Packet: "golden-01-worked-example", Truth: truth, TruthInput: c.Facts, Pack: pack, Cover: c.Cover,
		TruthLine: map[string]string{}, TruthFile: map[string]string{},
		Classification: &jobs.Classification{Valid: true, Lines: classified},
	}
	a.Outcome.Facts, a.Outcome.Result, a.Outcome.Reasons = &run, &res, reasons
	a.Draft.Draft.Flags = draftFlags
	for _, l := range c.Facts.Lines {
		a.TruthFile[l.ID] = "bill.pdf"
	}
	for _, l := range run.Lines {
		a.TruthLine[l.ID] = l.ID
		a.Draft.Draft.Lines = append(a.Draft.Draft.Lines, jobs.DraftLine{Label: l.ID, File: "bill.pdf", Flags: lineFlags[l.ID]})
	}
	return a
}

// withLine changes the line with the given ID in a copy of the facts.
func withLine(f rules.Facts, id string, set func(*rules.Line)) rules.Facts {
	f = cloneFacts(f)
	onLine(id, set)(&f)
	return f
}

func confident(labels ...string) []jobs.ClassifiedLine {
	var out []jobs.ClassifiedLine
	for _, l := range labels {
		out = append(out, jobs.ClassifiedLine{Label: l, Confidence: 100})
	}
	return out
}

var allLines = []string{"L01", "L02", "L03", "L04", "L05"}

// TestCauses holds the stricter count's attribution (docs/plan/week-6.md,
// "Decide first" item 1): a line cause is caught only by a reason on that line,
// never by the same code at claim level; a condition cause only by
// condition_judgment; an extraction cause by an extraction reason on its line
// or its bill; a difference that moves no money isn't a cause; and a wrong
// payable with no difference has one uncaught cause.
func TestCauses(t *testing.T) {
	c, _ := workedExample(t)
	unlisted := withLine(c.Facts, "L05", func(l *rules.Line) { l.ItemList = "" })
	flagged := confident(allLines...)
	flagged[4].Review = true
	otherFlagged := confident(allLines...)
	otherFlagged[1].Review = true
	preExisting := func() rules.Facts { f := cloneFacts(c.Facts); f.Condition.PreExisting = true; return f }()
	misread := withLine(c.Facts, "L03", func(l *rules.Line) { l.UnitPrice, l.Amount = 3500000, 3500000 })
	noL04 := cloneFacts(c.Facts)
	noL04.Lines = slices.DeleteFunc(noL04.Lines, func(l rules.Line) bool { return l.ID == "L04" })
	harmless := withLine(unlisted, "L04", func(l *rules.Line) { l.ServiceDate = c.Facts.Lines[2].ServiceDate })

	type want struct {
		kind, line, found string
		caught            bool
	}
	tests := []struct {
		name        string
		a           extraction.ClaimAdjudication
		want        []want
		claimCaught bool
	}{
		{"a line judgment flagged on that line is caught",
			claimOn(t, unlisted, []string{review.ReasonLineFlagged}, flagged, nil, nil),
			[]want{{CauseLineJudgment, "L05", FoundMoves, true}}, true},
		{"the same reason on another line leaves it uncaught",
			claimOn(t, unlisted, []string{review.ReasonLineFlagged}, otherFlagged, nil, nil),
			[]want{{CauseLineJudgment, "L05", FoundMoves, false}}, false},
		{"low confidence on that line, under the floor, catches it",
			claimOn(t, unlisted, []string{review.ReasonLowConfidence}, func() []jobs.ClassifiedLine {
				ls := confident(allLines...)
				ls[4].Confidence = 50
				return ls
			}(), nil, nil),
			[]want{{CauseLineJudgment, "L05", FoundMoves, true}}, true},
		{"a difference that moves nothing isn't a cause",
			claimOn(t, harmless, []string{review.ReasonLineFlagged}, flagged, nil, nil),
			[]want{{CauseLineJudgment, "L05", FoundMoves, true}}, true},
		{"a condition is caught by condition_judgment",
			claimOn(t, preExisting, []string{review.ReasonConditionJudgment}, confident(allLines...), nil, nil),
			[]want{{CauseCondition, "", FoundMoves, true}}, true},
		{"a condition with only unrelated reasons is uncaught",
			claimOn(t, preExisting, []string{review.ReasonIncompletePacket, string(rules.FlagTrancheExcluded), string(rules.FlagProposedDenial)},
				confident(allLines...), nil, nil),
			[]want{{CauseCondition, "", FoundMoves, false}}, false},
		{"an amount is caught by a check on its own line",
			claimOn(t, misread, []string{review.ReasonExtractionCheckFailed}, confident(allLines...),
				map[string][]string{"L03": {"check_" + string(jobs.CheckAmountOnRow)}}, nil),
			[]want{{CauseLineExtraction, "L03", FoundMoves, true}}, true},
		{"an amount is caught by totals_mismatch on its bill",
			claimOn(t, misread, []string{review.ReasonTotalsMismatch}, confident(allLines...),
				map[string][]string{"L01": {jobs.FlagTotalsMismatch}}, nil),
			[]want{{CauseLineExtraction, "L03", FoundMoves, true}}, true},
		{"an amount is not caught by a judgment reason on its line",
			claimOn(t, misread, []string{review.ReasonLineFlagged}, func() []jobs.ClassifiedLine {
				ls := confident(allLines...)
				ls[2].Review = true
				return ls
			}(), nil, nil),
			[]want{{CauseLineExtraction, "L03", FoundMoves, false}}, false},
		{"a truth line with no draft line is caught by its bill's extraction flag",
			claimOn(t, noL04, []string{review.ReasonTotalsMismatch}, confident("L01", "L02", "L03", "L05"),
				map[string][]string{"L02": {jobs.FlagTotalsMismatch}}, nil),
			[]want{{CauseLineExtraction, "truth-L04", FoundMoves, true}}, true},
		{"a truth line with no draft line, with no extraction reason, is uncaught",
			claimOn(t, noL04, []string{review.ReasonHighValue}, confident("L01", "L02", "L03", "L05"), nil, nil),
			[]want{{CauseLineExtraction, "truth-L04", FoundMoves, false}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Causes(tt.a, 90)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("causes %+v, want %+v", got, tt.want)
			}
			for i, w := range tt.want {
				g := got[i]
				if g.Kind != w.kind || g.Line != w.line || g.Found != w.found || g.Caught != w.caught {
					t.Errorf("cause %d: %+v, want %+v", i, g, w)
				}
			}
			if Caught(got) != tt.claimCaught {
				t.Errorf("caught %v, want %v", Caught(got), tt.claimCaught)
			}
		})
	}

	// A payable that differs with no difference in the input has one
	// unexplained cause, which nothing catches.
	a := claimOn(t, c.Facts, []string{review.ReasonLineFlagged, review.ReasonConditionJudgment}, flagged, nil, nil)
	a.Truth.Payable++
	got, err := Causes(a, 90)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Kind != CauseUnexplained || got[0].Caught {
		t.Errorf("unexplained: %+v", got)
	}

	// An exact payable has no causes.
	if got, err := Causes(claimOn(t, c.Facts, nil, confident(allLines...), nil, nil), 90); err != nil || got != nil {
		t.Errorf("exact: %+v %v", got, err)
	}
}
