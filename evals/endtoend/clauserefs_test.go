package endtoend

import (
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// TestClauseOf: an adjustment counts as citing its clause only when it names one and the pack has
// it. A rule with no clause, a clause the pack lacks and a missing pack don't count.
func TestClauseOf(t *testing.T) {
	pack := &rules.Pack{Clauses: []rules.Clause{{ID: "C.I.6"}, {ID: "Excl02"}}}
	for _, tc := range []struct {
		name string
		pack *rules.Pack
		id   string
		want bool
	}{
		{"a clause the pack has", pack, "C.I.6", true},
		{"another it has", pack, "Excl02", true},
		{"a clause it lacks", pack, "C.I.7", false},
		{"an unmodelled rule, which cites none", pack, "", false},
		{"no pack", nil, "C.I.6", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, got := clauseOf(tc.pack, tc.id); got != tc.want {
				t.Errorf("clauseOf(%q) = %v, want %v", tc.id, got, tc.want)
			}
		})
	}
}

// TestClauseRefsAreHeld: the share's numerator is floored and its denominator pinned in every mode.
func TestClauseRefsAreHeld(t *testing.T) {
	r := baseline()
	for _, mode := range Modes {
		m := r.Metrics.Modes[mode]
		m.ClauseRefs = Ratio{N: 120, Of: 120}
		r.Metrics.Modes[mode] = m
	}
	th, err := GenerateThresholds(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range Modes {
		if got := th.Pinned["/metrics/modes/"+mode+"/clause_refs/of"]; got != 120 {
			t.Errorf("%s: clause_refs/of pinned at %d, want 120", mode, got)
		}
		if got := th.Floors["/metrics/modes/"+mode+"/clause_refs/n"]; got != 120 {
			t.Errorf("%s: clause_refs/n floored at %d, want 120", mode, got)
		}
	}
}
