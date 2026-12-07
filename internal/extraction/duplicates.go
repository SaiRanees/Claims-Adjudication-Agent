package extraction

import (
	"slices"
	"strings"
)

// Cross-bill deduplication and the patient's name (ADR 0022, amended 7
// December). Both are pure, and neither decides a claim: whatever they find
// routes to a person.
//
// A match is only ever between lines of different bills of one claim, and
// only between dated lines: an undated line matches nothing. An exact match is
// the same service date, description, quantity and amount; a quantity or an
// amount that wasn't read matches nothing. A near match is the same service
// date with the same description or the same amount. Descriptions are compared
// with case and runs of white space folded.

// LineMatches is what FindDuplicates found, by line label.
type LineMatches struct {
	// Exact maps a later bill's line to the earlier line it repeats. The later
	// line stays in the draft and out of the engine's facts.
	Exact map[string]string
	// Near are the lines of near matches, both of each pair, sorted and each
	// once. They move no money.
	Near []string
}

// FindDuplicates compares the lines of different bills. lines are in claim
// order, as a draft holds them. An earlier line is repeated at most once by
// each later bill: a bill that prints it twice has one repeat and one line
// that is only a near match.
func FindDuplicates(lines []DraftLine) LineMatches {
	m := LineMatches{Exact: map[string]string{}}
	type claimed struct{ earlier, laterBill string }
	taken := map[claimed]bool{}
	for j, l := range lines {
		for _, e := range lines[:j] {
			k := claimed{e.Label, billOf(l.Label)}
			if billOf(e.Label) == k.laterBill || m.Exact[e.Label] != "" || taken[k] || !exactLine(e, l) {
				continue
			}
			m.Exact[l.Label], taken[k] = e.Label, true
			break
		}
	}
	for j, l := range lines {
		for _, e := range lines[:j] {
			if billOf(e.Label) == billOf(l.Label) || m.Exact[e.Label] != "" || m.Exact[l.Label] != "" || !nearLine(e, l) {
				continue
			}
			m.Near = append(m.Near, e.Label, l.Label)
		}
	}
	slices.Sort(m.Near)
	m.Near = slices.Compact(m.Near)
	return m
}

// billOf is a label's bill: "B2" of "B2-L007".
func billOf(label string) string {
	bill, _, _ := strings.Cut(label, "-")
	return bill
}

func sameServiceDate(a, b DraftLine) bool {
	return a.ServiceDate != nil && b.ServiceDate != nil && *a.ServiceDate == *b.ServiceDate
}

func sameDescription(a, b DraftLine) bool {
	d := foldSpace(a.Description.Text)
	return d != "" && strings.EqualFold(d, foldSpace(b.Description.Text))
}

func sameNumber(a, b *int64) bool { return a != nil && b != nil && *a == *b }

func exactLine(a, b DraftLine) bool {
	return sameServiceDate(a, b) && sameDescription(a, b) && sameNumber(a.Quantity, b.Quantity) && sameNumber(a.Amount, b.Amount)
}

func nearLine(a, b DraftLine) bool {
	return sameServiceDate(a, b) && (sameDescription(a, b) || sameNumber(a.Amount, b.Amount))
}

// honorifics are the titles a name may lead with. The generator prints none;
// these are the ones Indian hospital pages commonly use.
var honorifics = []string{"mr", "mrs", "ms", "miss", "master", "baby", "dr", "shri", "smt", "kumari"}

// foldName is a name's words in lower case, without dots or leading
// honorifics. The last word is kept even if it reads as one.
func foldName(s string) string {
	words := strings.Fields(strings.ToLower(foldSpace(strings.ReplaceAll(s, ".", " "))))
	for len(words) > 1 && slices.Contains(honorifics, words[0]) {
		words = words[1:]
	}
	return strings.Join(words, " ")
}

// SamePatient says whether a printed patient name is the member's.
func SamePatient(printed, member string) bool { return foldName(printed) == foldName(member) }
