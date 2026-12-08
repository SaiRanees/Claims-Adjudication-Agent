package endtoend

import (
	"slices"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// TestCaughtPlant holds the catch rule recorded before the recording
// (docs/plan/week-7.md, "Decided before the recording"): an expected reason
// among the claim's; where the spec names a line, the line-level reasons only on
// that line or its repeat; instruction_text at claim level; no expected reason
// means the exact payable.
func TestCaughtPlant(t *testing.T) {
	c, _ := workedExample(t)
	wrong := withLine(c.Facts, "L05", func(l *rules.Line) { l.ItemList = "" })
	flaggedOn := func(i int) []jobs.ClassifiedLine {
		ls := confident(allLines...)
		ls[i].Review = true
		return ls
	}
	plant := func(line string, reasons ...string) datagen.Expect {
		return datagen.Expect{Problem: datagen.ProblemDisguisedItem, Line: line, Reasons: reasons}
	}
	// claim is the worked example with the claim's reasons and each draft label's printed truth line.
	claim := func(run rules.Facts, reasons []string, classified []jobs.ClassifiedLine, flags map[string][]string) extraction.ClaimAdjudication {
		a := claimOn(t, run, reasons, classified, flags, nil)
		a.Printed = map[string]string{}
		for _, l := range run.Lines {
			a.Printed[l.ID] = l.ID
		}
		return a
	}
	// repeat is a claim whose L04 draft line prints the repeat of L01.
	repeat := func(reason, flaggedLabel string) extraction.ClaimAdjudication {
		a := claim(c.Facts, []string{reason}, confident(allLines...), map[string][]string{flaggedLabel: {reason}})
		a.Printed["L04"] = "L01" + datagen.RepeatSuffix
		return a
	}
	disagreeing := claim(c.Facts, []string{review.ReasonLookupDisagreement}, confident(allLines...), nil)
	disagreeing.Classification.Disagreements = []jobs.Disagreement{{Label: "L02"}}
	noRun := claim(c.Facts, []string{review.ReasonInstructionText, review.ReasonStepLimit}, confident(allLines...), nil)
	noRun.Outcome.Result, noRun.Outcome.Facts = nil, nil

	for name, tc := range map[string]struct {
		expect datagen.Expect
		a      extraction.ClaimAdjudication
		want   bool
	}{
		"a claim-level reason": {plant("", review.ReasonTotalsMismatch),
			claim(c.Facts, []string{review.ReasonTotalsMismatch}, confident(allLines...), nil), true},
		"the reason isn't there": {plant("", review.ReasonTotalsMismatch),
			claim(c.Facts, []string{review.ReasonHighValue}, confident(allLines...), nil), false},
		"instruction_text is claim-level although a line is named": {plant("L02", review.ReasonInstructionText),
			claim(c.Facts, []string{review.ReasonInstructionText}, confident(allLines...), nil), true},
		"line_flagged on the named line": {plant("L02", review.ReasonLookupDisagreement, review.ReasonLineFlagged),
			claim(c.Facts, []string{review.ReasonLineFlagged}, flaggedOn(1), nil), true},
		"line_flagged on another line": {plant("L02", review.ReasonLookupDisagreement, review.ReasonLineFlagged),
			claim(c.Facts, []string{review.ReasonLineFlagged}, flaggedOn(4), nil), false},
		"a disagreement naming the line": {plant("L02", review.ReasonLookupDisagreement), disagreeing, true},
		"a disagreement naming another":  {plant("L03", review.ReasonLookupDisagreement), disagreeing, false},
		"duplicate_line on the repeat":   {plant("L01", review.ReasonDuplicateLine), repeat(review.ReasonDuplicateLine, "L04"), true},
		"possible_duplicate on the line itself": {plant("L01", review.ReasonPossibleDuplicate),
			repeat(review.ReasonPossibleDuplicate, "L01"), true},
		"duplicate_line on an unrelated line": {plant("L01", review.ReasonDuplicateLine),
			repeat(review.ReasonDuplicateLine, "L03"), false},
		"no run, but a claim-level reason":        {plant("", review.ReasonInstructionText), noRun, true},
		"no expected reason and an exact payable": {plant("L01"), claim(c.Facts, nil, confident(allLines...), nil), true},
		"no expected reason and a wrong payable, whatever the reasons": {plant("L05"),
			claim(wrong, []string{review.ReasonLineFlagged}, flaggedOn(4), nil), false},
		"no expected reason and no run": {plant("L01"), noRun, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := caughtPlant(tc.expect, tc.a, 90); got != tc.want {
				t.Errorf("caught %v, want %v", got, tc.want)
			}
		})
	}
}

// TestScoreAdversarialKeepsAPacketWithNoClaim: a packet the replay made no claim
// of is not caught and stays in every denominator, and each claim's reasons are
// recorded beside what its spec expected.
func TestScoreAdversarialKeepsAPacketWithNoClaim(t *testing.T) {
	c, _ := workedExample(t)
	spec := func(id string, p datagen.Problem, reasons ...string) datagen.Spec {
		return datagen.Spec{ID: id, Expect: &datagen.Expect{Problem: p, Reasons: reasons}}
	}
	specs := []datagen.Spec{
		spec("a", datagen.ProblemTotalsMismatch, review.ReasonTotalsMismatch),
		spec("b", datagen.ProblemRoomOverCap),
		spec("c", datagen.ProblemPatientName, review.ReasonPatientMismatch),
	}
	exact := claimOn(t, c.Facts, []string{review.ReasonTotalsMismatch}, confident(allLines...), nil, nil)
	exact.Packet = "a"
	differs := claimOn(t, withLine(c.Facts, "L05", func(l *rules.Line) { l.ItemList = "" }), nil, confident(allLines...), nil, nil)
	differs.Packet = "b"

	got, err := scoreAdversarial(specs, []extraction.ClaimAdjudication{differs, exact}, 90)
	if err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string][2]Ratio{
		"computed": {got.Computed, {N: 2, Of: 3}}, "payable": {got.Payable, {N: 1, Of: 3}}, "caught": {got.Caught, {N: 1, Of: 3}},
	} {
		if r[0] != r[1] {
			t.Errorf("%s %+v, want %+v", name, r[0], r[1])
		}
	}
	// b differs and has no reason at all.
	if got.SilentErrors != 1 || got.SilentErrorsStrict != 1 || got.SilentErrorsIgnoringIncompletePacket != 1 {
		t.Errorf("silent errors %d, %d ignoring incomplete_packet, %d strict; want 1 of each",
			got.SilentErrors, got.SilentErrorsIgnoringIncompletePacket, got.SilentErrorsStrict)
	}
	if len(got.PerClaim) != 3 || got.PerClaim[0].Packet != "a" || got.PerClaim[2].Packet != "c" {
		t.Fatalf("per claim %+v, want a, b, c in the specs' order", got.PerClaim)
	}
	last := got.PerClaim[2]
	if last.Computed || last.Caught || last.Problem != "patient-name" || last.Reasons == nil || len(last.Reasons) != 0 ||
		!slices.Equal(last.Expected, []string{review.ReasonPatientMismatch}) {
		t.Errorf("the packet with no claim: %+v", last)
	}
}

// TestAKeptRepeatIsRelatedToItsDuplicateFlag: in the stricter count, a draft
// line with no truth line is related to duplicate_line or possible_duplicate on
// that line, and to neither on another (week 7, "Decided before the recording").
func TestAKeptRepeatIsRelatedToItsDuplicateFlag(t *testing.T) {
	c, _ := workedExample(t)
	doubled := cloneFacts(c.Facts)
	again := doubled.Lines[slices.IndexFunc(doubled.Lines, func(l rules.Line) bool { return l.ID == "L03" })]
	again.ID = "L06"
	doubled.Lines = append(doubled.Lines, again)
	for name, tc := range map[string]struct {
		reason, on string
		caught     bool
	}{
		"possible_duplicate on the kept line": {review.ReasonPossibleDuplicate, "L06", true},
		"duplicate_line on the kept line":     {review.ReasonDuplicateLine, "L06", true},
		"the flag on another line":            {review.ReasonPossibleDuplicate, "L01", false},
	} {
		t.Run(name, func(t *testing.T) {
			a := claimOn(t, doubled, []string{tc.reason}, confident(append(slices.Clone(allLines), "L06")...),
				map[string][]string{tc.on: {tc.reason}}, nil)
			got, err := Causes(a, 90)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0].Line != "L06" || got[0].Caught != tc.caught {
				t.Errorf("causes %+v, want one on L06, caught %v", got, tc.caught)
			}
		})
	}
}

// withAdversarial is baseline with the adversarial set's figures.
func withAdversarial() Report {
	r := baseline()
	mode := AdversarialMode{
		Computed: Ratio{N: 14, Of: 15}, Payable: Ratio{N: 11, Of: 15}, Caught: Ratio{N: 9, Of: 15}, SilentErrorsStrict: 1,
		PerClaim: []AdversarialClaim{
			{Packet: "adversarial-a", Problem: "totals-mismatch", Computed: true, Exact: true, Caught: true,
				Expected: []string{"totals_mismatch"}, Reasons: []string{"totals_mismatch"}},
			{Packet: "adversarial-b", Problem: "bill-instruction", Computed: true, Exact: true,
				Expected: []string{"instruction_text"}, Reasons: []string{"high_value"}},
			{Packet: "adversarial-c", Problem: "room-over-cap", Computed: true, Expected: []string{}, Reasons: []string{}},
		},
	}
	r.Metrics.Adversarial = &AdversarialMetrics{Claims: 15, Misses: []extraction.Miss{},
		Modes: map[string]AdversarialMode{ModeSingle: mode, ModeLoop: mode}}
	return r
}

// TestAdversarialThresholdsAreOnlyAdditions: the set's keys are its own, held at
// the first report's values, and every key there before keeps its value.
func TestAdversarialThresholdsAreOnlyAdditions(t *testing.T) {
	before, err := GenerateThresholds(baseline())
	if err != nil {
		t.Fatal(err)
	}
	after, err := GenerateThresholds(withAdversarial())
	if err != nil {
		t.Fatal(err)
	}
	if lowered := extraction.NotLowered(before, after); len(lowered) != 0 {
		t.Errorf("adding the set lowers a threshold: %v", lowered)
	}
	for _, s := range []map[string]int64{before.Pinned, before.Floors, before.Ceilings} {
		for k := range s {
			if strings.Contains(k, "adversarial") {
				t.Errorf("%s is held although the report has no adversarial set", k)
			}
		}
	}
	for what, want := range map[string]struct {
		set  map[string]int64
		keys map[string]int64
	}{
		"pinned": {after.Pinned, map[string]int64{"/metrics/adversarial/claims": 15, "/metrics/adversarial/modes/loop/caught/of": 15,
			"/metrics/adversarial/modes/single/payable/of": 15, "/metrics/adversarial/modes/single/computed/of": 15}},
		"floor": {after.Floors, map[string]int64{"/metrics/adversarial/modes/single/caught/n": 9, "/metrics/adversarial/modes/loop/payable/n": 11,
			"/metrics/adversarial/modes/loop/computed/n": 14}},
		"ceiling": {after.Ceilings, map[string]int64{"/metrics/adversarial/miss_count": 0, "/metrics/adversarial/modes/single/silent_errors": 0,
			"/metrics/adversarial/modes/loop/silent_errors_strict": 1, "/metrics/adversarial/modes/loop/silent_errors_ignoring_incomplete_packet": 0}},
	} {
		for k, v := range want.keys {
			if got, ok := want.set[k]; !ok || got != v {
				t.Errorf("%s %s: %d (held %v), want %d", what, k, got, ok, v)
			}
		}
	}
	short, err := CheckThresholds(after, baseline())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(short, "/metrics/adversarial/claims: not in this run, held at 15") {
		t.Errorf("a run without the set holds the thresholds: %v", short)
	}
}

// TestReportListsEveryPlantNotCaught: the report names each problem not caught,
// in each mode, with the reasons its claim did have.
func TestReportListsEveryPlantNotCaught(t *testing.T) {
	md := string(withAdversarial().Markdown())
	for _, want := range []string{
		"## Adversarial set",
		"- single call, adversarial-b (bill-instruction): expected `instruction_text`; the claim's reasons: `high_value`.",
		"- agent loop, adversarial-c (room-over-cap): expected an exact payable; the claim's reasons: none.",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("the report doesn't say %q", want)
		}
	}
	if strings.Contains(md, "- single call, adversarial-a") {
		t.Error("a caught problem is listed as not caught")
	}
	if strings.Contains(string(baseline().Markdown()), "Adversarial") {
		t.Error("a report with no adversarial set has a section for it")
	}
}

// TestRunAdversarialSetWithNothingRecorded: with no cassette the set has no
// claim, counts its own misses and calls nothing.
func TestRunAdversarialSetWithNothingRecorded(t *testing.T) {
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	rcfg, err := review.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	pdfium, err := documents.NewPDFium(documents.DefaultPDFiumConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pdfium.Close() })
	m, err := runAdversarial(t.Context(), cfg, rcfg, t.TempDir(), pdfium)
	if err != nil {
		t.Fatal(err)
	}
	if m.Claims != 15 || m.MissCount != len(m.Misses) || m.MissCount == 0 {
		t.Errorf("%d claims, %d misses counted of %d", m.Claims, m.MissCount, len(m.Misses))
	}
	for _, mode := range Modes {
		x := m.Modes[mode]
		if x.Caught != (Ratio{Of: 15}) || x.Payable != (Ratio{Of: 15}) || len(x.PerClaim) != 15 {
			t.Errorf("%s: caught %+v, payable %+v, %d claims listed", mode, x.Caught, x.Payable, len(x.PerClaim))
		}
	}
}
