package extraction

import (
	"strings"
	"testing"

	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
)

// TestClassifierSectionOfTheReport: a report with classifier metrics has the
// section, with each field as n of N, the disagreements by kind, the wrong
// values by confidence and the tokens and dollars per claim; a report without
// them renders as it always did.
func TestClassifierSectionOfTheReport(t *testing.T) {
	without := Report{Setup: Setup{Half: HalfDev}}
	if md := string(without.Markdown()); strings.Contains(md, "Line classifier") {
		t.Error("a report with no classifier metrics has a classifier section")
	}

	c := newClassifier()
	c.Claims, c.Lines, c.Invalid, c.Reasked, c.WrongSure, c.ConditionWrongSure, c.Applied = 57, 753, 1, 2, 3, 4, 5
	c.Category = Ratio{N: 750, Of: 753}
	c.ListedGroup = Ratio{N: 9, Of: 10}
	c.Disagreements[jobs.DisagreeItemMissed] = 6
	c.Right["90-100"], c.Wrong["90-100"] = 700, 3
	with := Report{Setup: Setup{Half: HalfDev}, Metrics: Metrics{
		LineClassifier: map[string]Classifier{GroupGolden: newClassifier(), GroupSeeded: c, GroupAll: c},
		Usage:          []Usage{{Job: jobs.JobLineClassifier, Model: "gemini-3.5-flash-lite", Calls: 58, InputTokens: 580_000, OutputTokens: 29_000, ThinkingTokens: 0, CostMicros: 5_800, Packets: 57}},
	}}
	md := string(with.Markdown())
	for _, want := range []string{
		"## Line classifier",
		"| Category | 0/0 (n/a) | 750/753 (99.6%) | 750/753 (99.6%) |",
		"| Wrong lines at confidence 90 or more | 0 | 3 | 3 |",
		"| Wrong conditions at confidence 90 or more | 0 | 4 | 4 |",
		"| Invalid after the re-ask | 0 | 1 | 1 |",
		"| " + jobs.DisagreeItemMissed + " | 6 |",
		"| 90-100 | 700 | 3 |",
		"### Tokens and dollars per claim",
		"10175.4 input", // 580000 / 57 claims
		"$0.000101 a claim",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("the report lacks %q", want)
		}
	}
}
