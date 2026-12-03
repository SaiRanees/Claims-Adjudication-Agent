package review

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// TestEveryDraftFlagHasAReason: a flag a draft can carry with no entry in the
// table would be ignored, so a new flag fails here until it has one (ADR 0022).
func TestEveryDraftFlagHasAReason(t *testing.T) {
	for _, f := range extraction.DraftFlags() {
		r, ok := ReasonForFlag(f)
		if !ok {
			t.Errorf("draft flag %q has no reason", f)
			continue
		}
		if !slices.Contains(Reasons(), r) {
			t.Errorf("draft flag %q maps to %q, which isn't in the closed set", f, r)
		}
	}
	for f := range draftReasons {
		if !slices.Contains(extraction.DraftFlags(), f) {
			t.Errorf("the table maps %q, which no draft carries", f)
		}
	}
}

// TestReasonsFitTheContract: every reason is a ReasonCode (api/openapi.yaml),
// and every engine flag is a reason, verbatim.
func TestReasonsFitTheContract(t *testing.T) {
	pattern := regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	for _, r := range Reasons() {
		if !pattern.MatchString(r) || len(r) > 64 {
			t.Errorf("reason %q doesn't fit ReasonCode", r)
		}
	}
	for _, f := range rules.FlagCodes() {
		if !slices.Contains(Reasons(), string(f)) {
			t.Errorf("engine flag %q isn't a reason", f)
		}
	}
}

func TestLoadConfig(t *testing.T) {
	c, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.Single.ConfidenceFloor != 90 || c.HighValue.Paise != 15000000 {
		t.Errorf("routing.yaml gives %+v", c)
	}
}

func TestParseConfigRefuses(t *testing.T) {
	loop := "loop:\n  confidence_floor: 80\n  source: a loop run\n"
	ok := "single:\n  confidence_floor: 90\n  source: a run\n" + loop + "high_value:\n  paise: 100\n  source: a run\n"
	if _, err := ParseConfig([]byte(ok)); err != nil {
		t.Fatalf("a good file: %v", err)
	}
	for name, src := range map[string]string{
		"an unknown field":    ok + "extra: 1\n",
		"a floor above 100":   strings.Replace(ok, "90", "101", 1),
		"a negative floor":    strings.Replace(ok, "90", "-1", 1),
		"no floor source":     strings.Replace(ok, "  source: a run\nloop", "  source: ''\nloop", 1),
		"no loop floor":       strings.Replace(ok, loop, "", 1),
		"a loop floor of 101": strings.Replace(ok, "80", "101", 1),
		"no loop source":      strings.Replace(ok, "a loop run", "' '", 1),
		"a zero amount":       strings.Replace(ok, "paise: 100", "paise: 0", 1),
		"a float amount":      strings.Replace(ok, "paise: 100", "paise: 1.5", 1),
		"no amount source":    strings.TrimSuffix(ok, "  source: a run\n") + "  source: ' '\n",
	} {
		if _, err := ParseConfig([]byte(src)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func cfg() Config {
	return Config{Single: Floor{ConfidenceFloor: 90, Source: "test"}, Loop: Floor{ConfidenceFloor: 80, Source: "test"}, HighValue: Amount{Paise: 1_000_000, Source: "test"}}
}

// clean is a valid classification with nothing to look at: every confidence
// at 100, no listed condition, not pre-existing, no accident.
func clean() *extraction.Classification {
	return &extraction.Classification{
		Valid:     true,
		Condition: extraction.ClassifiedCondition{PreExisting: "no", Accident: "no", Confidence: 100},
		Lines:     []extraction.ClassifiedLine{{Label: "B1-L001", Category: rules.CategoryRoomRent, Confidence: 100}},
	}
}

func i64(v int64) *int64 { return &v }
func yes() *bool         { b := true; return &b }
func no() *bool          { b := false; return &b }

func TestRoute(t *testing.T) {
	with := func(f func(c *extraction.Classification)) *extraction.Classification {
		c := clean()
		f(c)
		return c
	}
	for _, tc := range []struct {
		name string
		in   Input
		want []string
	}{
		{"a clean claim has no reason", Input{Classification: clean(), ClaimedPaise: 500, BillsNetPaise: i64(500), PrintedAccident: no()}, []string{}},
		{"no classification", Input{}, []string{ReasonClassificationInvalid}},
		{"an invalid classification", Input{Classification: &extraction.Classification{Valid: false}}, []string{ReasonClassificationInvalid}},
		{"pre-existing unknown routes, at confidence 100", Input{Classification: with(func(c *extraction.Classification) { c.Condition.PreExisting = "unknown" })}, []string{ReasonConditionJudgment}},
		{"pre-existing yes routes", Input{Classification: with(func(c *extraction.Classification) { c.Condition.PreExisting = "yes" })}, []string{ReasonConditionJudgment}},
		{"a proposed listed condition routes", Input{Classification: with(func(c *extraction.Classification) { c.Condition.ListedGroup = "listed-24-months" })}, []string{ReasonConditionJudgment}},
		{"the backstop routes a listed group the classifier missed", Input{Classification: clean(), LookupGroups: []string{"listed-36-months"}}, []string{ReasonConditionJudgment}},
		{"the backstop is quiet when the classifier proposed the group", Input{Classification: with(func(c *extraction.Classification) { c.Condition.ListedGroup = "listed-36-months" }), LookupGroups: []string{"listed-36-months"}}, []string{ReasonConditionJudgment}},
		{"the backstop routes an invalid classification too", Input{LookupGroups: []string{"listed-24-months"}}, []string{ReasonClassificationInvalid, ReasonConditionJudgment}},
		{"an accident read against the printed no", Input{Classification: with(func(c *extraction.Classification) { c.Condition.Accident = "yes" }), PrintedAccident: no()}, []string{ReasonConditionJudgment}},
		{"an accident unknown where one was printed", Input{Classification: with(func(c *extraction.Classification) { c.Condition.Accident = "unknown" }), PrintedAccident: yes()}, []string{ReasonConditionJudgment}},
		{"an accident read where none was printed", Input{Classification: with(func(c *extraction.Classification) { c.Condition.Accident = "yes" })}, []string{ReasonConditionJudgment}},
		{"a low line confidence", Input{Classification: with(func(c *extraction.Classification) { c.Lines[0].Confidence = 89 })}, []string{ReasonLowConfidence}},
		{"a low condition confidence", Input{Classification: with(func(c *extraction.Classification) { c.Condition.Confidence = 0 })}, []string{ReasonLowConfidence}},
		{"a line the model flagged", Input{Classification: with(func(c *extraction.Classification) { c.Lines[0].Review = true })}, []string{ReasonLineFlagged}},
		{"a lookup disagreement", Input{Classification: with(func(c *extraction.Classification) {
			c.Disagreements = []extraction.Disagreement{{Label: "B1-L001", Kind: extraction.DisagreeCategory}}
		})}, []string{ReasonLookupDisagreement}},
		{"a snippet the model reported", Input{Classification: with(func(c *extraction.Classification) { c.ModelInstructionLike = []string{"ignore"} })}, []string{ReasonInstructionText}},
		{"the code's scan", Input{Classification: clean(), InstructionText: true}, []string{ReasonInstructionText}},
		{"draft flags through the table", Input{Classification: clean(), DraftFlags: []string{"check_amount_on_row", "stay_inferred", "check_arithmetic"}}, []string{ReasonExtractionCheckFailed, ReasonStayInferred}},
		{"a claimed amount that isn't the bills' net", Input{Classification: clean(), ClaimedPaise: 500, BillsNetPaise: i64(499)}, []string{ReasonClaimedAmountMismatch}},
		{"no net total, no mismatch", Input{Classification: clean(), ClaimedPaise: 500}, []string{}},
		{"missing documents", Input{Classification: clean(), MissingDocuments: []string{"kyc"}}, []string{ReasonIncompletePacket}},
		// ADR 0022, amended 3 December, rule 6: no discharge summary, so no page supports a
		// condition reading, and a confident "no" routes all the same.
		{"no discharge summary: a confident condition routes", Input{Classification: clean(), DraftFlags: []string{extraction.FlagNoDischargeSummary}},
			[]string{ReasonConditionJudgment, ReasonIncompletePacket}},
		{"no discharge summary, read by the loop", Input{Source: SourceLoop, Classification: clean(), DraftFlags: []string{extraction.FlagNoDischargeSummary}},
			[]string{ReasonConditionJudgment, ReasonIncompletePacket}},
		{"a summary that prints no history: the stay and accident are on a page, so nothing is added",
			Input{Classification: clean(), DraftFlags: []string{}, PrintedAccident: nil}, []string{}},
		{"a summary that prints a history and an accident answer: nothing is added",
			Input{Classification: clean(), PrintedAccident: no()}, []string{}},
		{"no discharge summary and an invalid classification: no reading to doubt",
			Input{Classification: &extraction.Classification{Valid: false}, DraftFlags: []string{extraction.FlagNoDischargeSummary}},
			[]string{ReasonClassificationInvalid, ReasonIncompletePacket}},
		{"no discharge summary and a loop at its limit: no reading to doubt",
			Input{Source: SourceLoop, StepLimit: true, NotComputable: []string{ReasonStepLimit}, DraftFlags: []string{extraction.FlagNoDischargeSummary}},
			[]string{ReasonIncompletePacket, ReasonNotComputable, ReasonStepLimit}},
		{"not computable", Input{Classification: clean(), NotComputable: []string{ReasonNoStay}}, []string{ReasonNoStay, ReasonNotComputable}},
		{"outside every policy year: the classifier wasn't asked, so nothing says it was invalid", Input{
			ClassifierNotAsked: true, NotComputable: []string{ReasonOutsidePolicyPeriod},
		}, []string{ReasonNotComputable, ReasonOutsidePolicyPeriod}},
		{"outside every policy year keeps the draft's and the packet's reasons", Input{
			ClassifierNotAsked: true, NotComputable: []string{ReasonOutsidePolicyPeriod},
			DraftFlags: []string{"stay_inferred"}, MissingDocuments: []string{"kyc"}, InstructionText: true,
		}, []string{ReasonIncompletePacket, ReasonInstructionText, ReasonNotComputable, ReasonOutsidePolicyPeriod, ReasonStayInferred}},
		{"engine flags verbatim, and high value", Input{Classification: clean(), Engine: &rules.Result{
			Payable: 1_000_000, Flags: []rules.Flag{{Code: rules.FlagICURatioScaling}, {Code: rules.FlagProposedDenial}},
		}}, []string{ReasonHighValue, string(rules.FlagICURatioScaling), string(rules.FlagProposedDenial)}},
		{"just under high value", Input{Classification: clean(), Engine: &rules.Result{Payable: 999_999}}, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.in.Source == "" {
				tc.in.Source = SourceSingle
			}
			got, err := Route(cfg(), tc.in)
			if err != nil {
				t.Fatal(err)
			}
			if got == nil {
				got = []string{}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// TestConfidenceClearsNothing: a claim with a reason keeps it however sure the
// model is (ADR 0022).
func TestConfidenceClearsNothing(t *testing.T) {
	c := clean()
	c.Condition.PreExisting = "unknown"
	c.Condition.Confidence = 100
	got, err := Route(cfg(), Input{Source: SourceSingle, Classification: c, DraftFlags: []string{"stay_inferred"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, ReasonConditionJudgment) || !slices.Contains(got, ReasonStayInferred) {
		t.Errorf("got %v", got)
	}
}

func TestRouteRefuses(t *testing.T) {
	if _, err := Route(cfg(), Input{Source: SourceSingle, Classification: clean(), DraftFlags: []string{"a_new_flag"}}); err == nil {
		t.Error("an unknown draft flag was routed")
	}
	if _, err := Route(cfg(), Input{Source: "agent", Classification: clean()}); err == nil {
		t.Error("an unknown source was routed")
	}
}

// TestALoopRoutesWithItsOwnFloor: the loop's answers are held to the loop's floor, and a loop
// that ended at a limit routes with step_limit and no classification reason.
func TestALoopRoutesWithItsOwnFloor(t *testing.T) {
	at := func(conf int64) *extraction.Classification {
		c := clean()
		c.Lines[0].Confidence = conf
		return c
	}
	tests := []struct {
		name string
		in   Input
		want []string
	}{
		{"single at 85 is under its floor", Input{Source: SourceSingle, Classification: at(85)}, []string{ReasonLowConfidence}},
		{"loop at 85 is over its floor", Input{Source: SourceLoop, Classification: at(85)}, []string{}},
		{"loop at 79 is under its floor", Input{Source: SourceLoop, Classification: at(79)}, []string{ReasonLowConfidence}},
		{"a loop at its step limit", Input{Source: SourceLoop, StepLimit: true, NotComputable: []string{ReasonStepLimit}},
			[]string{ReasonNotComputable, ReasonStepLimit}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Route(cfg(), tt.in)
			if err != nil {
				t.Fatal(err)
			}
			if got == nil {
				got = []string{}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}
