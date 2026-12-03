package endtoend

import "testing"

// TestDecide holds Decide to the rule written before the loop ran: the loop wins
// only with no more silent errors on both counts and a strictly higher payable
// exact match; a tie in payable exact match goes to the single call, and a
// lower one or more silent errors keeps the single call.
func TestDecide(t *testing.T) {
	m := func(exact, silent, silentIgnoring int) ModeMetrics {
		return ModeMetrics{Payable: Ratio{N: exact, Of: 57}, SilentErrors: silent, SilentErrorsIgnoringIncompletePacket: silentIgnoring}
	}
	tests := []struct {
		name         string
		single, loop ModeMetrics
		want         string
		note         bool
	}{
		{"loop higher, same silent errors", m(42, 0, 0), m(43, 0, 0), ModeLoop, false},
		{"loop higher, fewer silent errors", m(42, 1, 1), m(45, 0, 0), ModeLoop, false},
		{"tie with equal silent errors", m(42, 0, 0), m(42, 0, 0), ModeSingle, false},
		{"tie with fewer loop silent errors is still a tie", m(42, 1, 1), m(42, 0, 0), ModeSingle, true},
		{"loop lower", m(42, 0, 0), m(41, 0, 0), ModeSingle, false},
		{"loop higher with more silent errors", m(42, 0, 0), m(50, 1, 1), ModeSingle, false},
		{"loop higher with more silent errors ignoring incomplete_packet only", m(42, 1, 0), m(50, 1, 1), ModeSingle, false},
		{"loop higher with more silent errors on every reason only", m(42, 0, 1), m(50, 1, 1), ModeSingle, false},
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
