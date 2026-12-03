package endtoend

import "testing"

// TestDecide holds Decide to the rule written before the loop ran, with week 6's
// stricter count added: the loop wins only with no more silent errors on every
// count, the stricter one included, and a strictly higher payable exact match;
// a tie in payable exact match goes to the single call, and a lower one or more
// silent errors on any count keeps the single call.
func TestDecide(t *testing.T) {
	m := func(exact, silent, silentIgnoring, strict int) ModeMetrics {
		return ModeMetrics{Payable: Ratio{N: exact, Of: 57}, SilentErrors: silent, SilentErrorsIgnoringIncompletePacket: silentIgnoring,
			SilentErrorsStrict: strict}
	}
	tests := []struct {
		name         string
		single, loop ModeMetrics
		want         string
		note         bool
	}{
		{"loop higher, same silent errors", m(42, 0, 0, 0), m(43, 0, 0, 0), ModeLoop, false},
		{"loop higher, fewer silent errors", m(42, 1, 1, 2), m(45, 0, 0, 1), ModeLoop, false},
		{"tie with equal silent errors", m(42, 0, 0, 0), m(42, 0, 0, 0), ModeSingle, false},
		{"tie with fewer loop silent errors is still a tie", m(42, 1, 1, 1), m(42, 0, 0, 1), ModeSingle, true},
		{"loop lower", m(42, 0, 0, 0), m(41, 0, 0, 0), ModeSingle, false},
		{"loop higher with more silent errors", m(42, 0, 0, 0), m(50, 1, 1, 1), ModeSingle, false},
		{"loop higher with more silent errors ignoring incomplete_packet only", m(42, 1, 0, 1), m(50, 1, 1, 1), ModeSingle, false},
		{"loop higher with more silent errors on every reason only", m(42, 0, 1, 1), m(50, 1, 1, 1), ModeSingle, false},
		// Week 6, "Decide first" item 3.
		{"strict: equal counts, loop higher, the loop wins", m(42, 0, 0, 2), m(44, 0, 0, 2), ModeLoop, false},
		{"strict: a loss on the stricter count alone keeps the single call", m(42, 0, 0, 2), m(44, 0, 0, 3), ModeSingle, false},
		{"strict: fewer strict errors, loop higher, the loop wins", m(42, 0, 0, 3), m(44, 0, 0, 2), ModeLoop, false},
		{"strict: fewer strict errors alone, payable tied, is a tie", m(42, 0, 0, 3), m(42, 0, 0, 2), ModeSingle, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := Decide(tt.single, tt.loop)
			if v.Default != tt.want {
				t.Errorf("default %s, want %s (%s)", v.Default, tt.want, v.Why)
			}
			if (v.Note != "") != tt.note {
				t.Errorf("note %q, want one: %v", v.Note, tt.note)
			}
			if v.Rule != VerdictRule || v.Why == "" {
				t.Errorf("rule %q, why %q", v.Rule, v.Why)
			}
		})
	}
}
