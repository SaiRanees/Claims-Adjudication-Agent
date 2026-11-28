package extraction

import (
	"cmp"
	"slices"
	"strings"
	"unicode"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
)

// Matching an extracted bill's lines to its true lines (week 3, session 8)
// is deterministic and uses no floating point:
//
//  1. Each extracted line, in order, matches a true line on the same page
//     with the same amount, choosing the most alike description when
//     several do, and the first of those.
//  2. The lines left match by description, when their similarity is at
//     least 0.8: best first, ties broken by the extracted line's position,
//     then the true line's.
//
// Each true line matches once; the lines left over are missed (true) or
// invented (extracted).

// similarity is a Jaccard similarity as a fraction: shared over union.
type similarity struct{ shared, union int }

// less compares two similarities exactly, by cross-multiplying.
func (a similarity) less(b similarity) bool { return a.shared*b.union < b.shared*a.union }

// alike reports a similarity of at least 0.8: 5 × shared ≥ 4 × union.
func (a similarity) alike() bool { return a.union > 0 && 5*a.shared >= 4*a.union }

// Tokens are a description's word tokens: lower-cased runs of letters and
// digits, as a set. Everything else separates tokens.
func Tokens(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		out[w] = true
	}
	return out
}

// Jaccard is the similarity of two token sets. Two empty sets share
// nothing, so they are never alike.
func jaccard(a, b map[string]bool) similarity {
	shared := 0
	for w := range a {
		if b[w] {
			shared++
		}
	}
	return similarity{shared: shared, union: len(a) + len(b) - shared}
}

// MatchLines matches a bill's extracted lines to its true lines. It
// returns, for each true line, the index of the extracted line it matched,
// or -1.
func MatchLines(got []jobs.ExtractedLine, truth []datagen.TruthLine) []int {
	match := make([]int, len(truth))
	for j := range match {
		match[j] = -1
	}
	used := make([]bool, len(got))
	gotTok := make([]map[string]bool, len(got))
	for i, l := range got {
		gotTok[i] = Tokens(l.Description.Text)
	}
	truthTok := make([]map[string]bool, len(truth))
	for j, t := range truth {
		truthTok[j] = Tokens(t.Description)
	}

	// 1. Same page, same amount.
	for i, l := range got {
		if l.Amount == nil {
			continue
		}
		best := -1
		var bestSim similarity
		for j, t := range truth {
			if match[j] >= 0 || t.Page != l.Page || t.Amount.Paise != l.Amount.Paise {
				continue
			}
			s := jaccard(gotTok[i], truthTok[j])
			if best < 0 || bestSim.less(s) {
				best, bestSim = j, s
			}
		}
		if best >= 0 {
			match[best] = i
			used[i] = true
		}
	}

	// 2. Descriptions at least 0.8 alike, best first.
	type pair struct {
		i, j int
		s    similarity
	}
	var pairs []pair
	for i := range got {
		if used[i] {
			continue
		}
		for j := range truth {
			if match[j] >= 0 {
				continue
			}
			if s := jaccard(gotTok[i], truthTok[j]); s.alike() {
				pairs = append(pairs, pair{i, j, s})
			}
		}
	}
	slices.SortStableFunc(pairs, func(a, b pair) int {
		switch {
		case b.s.less(a.s):
			return -1
		case a.s.less(b.s):
			return 1
		}
		return cmp.Or(cmp.Compare(a.i, b.i), cmp.Compare(a.j, b.j))
	})
	for _, p := range pairs {
		if !used[p.i] && match[p.j] < 0 {
			used[p.i] = true
			match[p.j] = p.i
		}
	}
	return match
}
