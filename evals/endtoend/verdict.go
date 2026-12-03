package endtoend

import "fmt"

// VerdictRule is the rule the loop's verdict is decided by: docs/plan/week-5.md's
// "Decide first" item 12, written on 1 December 2026 before the loop ran and
// recorded in ADR 0020's addendum, with docs/plan/week-6.md's item 3 added on
// 3 December, before the stricter count's first run. Decide implements it; the
// words here are the report's.
const VerdictRule = "The agent loop becomes the workflow's default (AGENT_MODE=loop) only if, " +
	"on the dev half, it has no more silent errors than the single call, counted with every reason " +
	"and again ignoring incomplete_packet, and its payable exact match is more than the single call's. " +
	"Equal payable exact match is a tie, and a tie goes to the single call, which costs about a fifth " +
	"of the requests. Since week 6, the loop must also have no more silent errors than the single call " +
	"on the stricter count, where a wrong payable is caught only by a reason related to each of its causes."

// Verdict is which mode the workflow's default should be, and why.
type Verdict struct {
	Default string `json:"default"`
	Rule    string `json:"rule"`
	Why     string `json:"why"`
	// Note is set when the reading of the rule matters: payable exact match
	// tied, but the loop had fewer silent errors. The tie still goes to the
	// single call; the note says so for a person to see.
	Note string `json:"note,omitempty"`
}

// Decide applies VerdictRule to the two modes' figures.
func Decide(single, loop ModeMetrics) Verdict {
	v := Verdict{Default: ModeSingle, Rule: VerdictRule}
	fewerOrEqual := loop.SilentErrors <= single.SilentErrors &&
		loop.SilentErrorsIgnoringIncompletePacket <= single.SilentErrorsIgnoringIncompletePacket
	fewer := fewerOrEqual && (loop.SilentErrors < single.SilentErrors ||
		loop.SilentErrorsIgnoringIncompletePacket < single.SilentErrorsIgnoringIncompletePacket ||
		loop.SilentErrorsStrict < single.SilentErrorsStrict)
	strictOK := loop.SilentErrorsStrict <= single.SilentErrorsStrict
	silent := fmt.Sprintf("silent errors %d and %d ignoring incomplete_packet for the loop, %d and %d for the single call",
		loop.SilentErrors, loop.SilentErrorsIgnoringIncompletePacket, single.SilentErrors, single.SilentErrorsIgnoringIncompletePacket)
	strict := fmt.Sprintf("strict silent errors %d for the loop, %d for the single call", loop.SilentErrorsStrict, single.SilentErrorsStrict)
	exact := fmt.Sprintf("payable exact %d of %d for the loop, %d of %d for the single call",
		loop.Payable.N, loop.Payable.Of, single.Payable.N, single.Payable.Of)
	switch {
	case !fewerOrEqual:
		v.Why = "the loop has more silent errors: " + silent + "; " + strict + "; " + exact
	case !strictOK:
		v.Why = "the loop has more silent errors on the stricter count: " + strict + "; " + silent + "; " + exact
	case loop.Payable.N > single.Payable.N:
		v.Default = ModeLoop
		v.Why = "the loop has no more silent errors on any count and a higher payable exact match: " + silent + "; " + strict + "; " + exact
	case loop.Payable.N == single.Payable.N:
		v.Why = "payable exact match is tied, and a tie goes to the single call: " + exact + "; " + silent + "; " + strict
		if fewer {
			v.Note = "the loop had fewer silent errors with the same payable exact match; by the rule as written this is a tie, so the single call stays the default"
		}
	default:
		v.Why = "the loop's payable exact match is lower: " + exact + "; " + silent + "; " + strict
	}
	return v
}
