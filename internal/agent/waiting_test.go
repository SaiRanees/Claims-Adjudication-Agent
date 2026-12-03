package agent

import (
	"slices"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/engine"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

// TestWaitingPeriodsAgreeWithTheEngine holds check_waiting_period to the engine on every
// golden case: a tranche inside a wait exactly when the engine excludes one (tranche_excluded),
// every tranche inside one exactly when it pays nothing for that reason, and onset before cover
// exactly when the engine flags it. The tool restates the engine's eligibility test because
// internal/rules exports none, so this is what keeps the two from drifting apart.
func TestWaitingPeriodsAgreeWithTheEngine(t *testing.T) {
	cases, err := engine.Cases()
	if err != nil {
		t.Fatal(err)
	}
	reg, err := rulepacks.Registry()
	if err != nil {
		t.Fatal(err)
	}
	inside, every, before := 0, 0, 0
	for _, c := range cases {
		pack, err := reg.Select(c.Period, c.Facts.Admission)
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		res, err := rules.Adjudicate(pack, c.Facts, c.Cover)
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		has := func(code rules.FlagCode) bool {
			return slices.ContainsFunc(res.Flags, func(f rules.Flag) bool { return f.Code == code })
		}
		got, err := WaitingPeriods(pack, c.Cover, c.Facts.Admission, c.Facts.Condition)
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		anyInside := slices.ContainsFunc(got.Tranches, func(tw TrancheWaits) bool { return tw.InsideAWait })
		if anyInside != has(rules.FlagTrancheExcluded) {
			t.Errorf("%s: a tranche inside a wait %v, the engine's tranche_excluded %v", c.ID, anyInside, has(rules.FlagTrancheExcluded))
		}
		if got.EveryTrancheInsideAWait && res.Payable != 0 {
			t.Errorf("%s: every tranche inside a wait, but the engine pays %d", c.ID, res.Payable)
		}
		if got.EveryTrancheInsideAWait != (has(rules.FlagTrancheExcluded) && has(rules.FlagProposedDenial) && res.Payable == 0) {
			t.Errorf("%s: every tranche inside a wait %v; the engine: excluded %v, proposed denial %v, payable %d",
				c.ID, got.EveryTrancheInsideAWait, has(rules.FlagTrancheExcluded), has(rules.FlagProposedDenial), res.Payable)
		}
		if got.OnsetBeforeCover != has(rules.FlagOnsetBeforeCover) {
			t.Errorf("%s: onset before cover %v, the engine's flag %v", c.ID, got.OnsetBeforeCover, has(rules.FlagOnsetBeforeCover))
		}
		if anyInside {
			inside++
		}
		if got.EveryTrancheInsideAWait {
			every++
		}
		if got.OnsetBeforeCover {
			before++
		}
	}
	// The cases must exercise each verdict, or agreement proves nothing.
	if inside == 0 || every == 0 || before == 0 {
		t.Errorf("of %d cases, %d have a tranche inside a wait, %d every tranche, %d an onset before cover: each must be some", len(cases), inside, every, before)
	}
	t.Logf("%d golden cases: %d with a tranche inside a wait, %d with every tranche, %d with an onset before cover", len(cases), inside, every, before)
}
