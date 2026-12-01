package extraction

import (
	"cmp"
	"slices"
	"strings"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
)

// Row grounding (week 4, session 8). Page grounding says an amount is a number
// somewhere on its page, so two amounts swapped between two lines pass it. Row
// grounding says the line's description and its amount (or unit price) sit on
// one text row of the page, where a row is the page's text spans grouped by
// where they are vertically. It reads the spans PDFium reports, never what the
// model says about layout.

// pageRows groups a page's spans into text rows, top of the page first, and
// returns each row's text: its spans left to right, white space folded and
// joined by one space. A span joins a row when at least half of its height lies
// within the row's vertical extent, so a row's cells line up even when their
// boxes differ by a point or two, and rows a line apart never merge.
//
// The boxes are in points as PDFium reports them. Which of Top and Bottom is
// larger depends on the page's axes, so each span's extent is taken as the
// range between them.
func pageRows(spans []documents.TextSpan) []string {
	type cell struct {
		text   string
		left   float64
		lo, hi float64
	}
	cells := make([]cell, 0, len(spans))
	for _, s := range spans {
		text := foldSpace(s.Text)
		if text == "" {
			continue
		}
		cells = append(cells, cell{text, s.Left, min(s.Top, s.Bottom), max(s.Top, s.Bottom)})
	}
	mid := func(c cell) float64 { return (c.lo + c.hi) / 2 }
	slices.SortStableFunc(cells, func(a, b cell) int {
		return cmp.Or(cmp.Compare(mid(b), mid(a)), cmp.Compare(a.left, b.left))
	})

	type row struct {
		lo, hi float64
		cells  []cell
	}
	var rows []row
	for _, c := range cells {
		if n := len(rows); n > 0 {
			r := &rows[n-1]
			height := c.hi - c.lo
			overlap := min(c.hi, r.hi) - max(c.lo, r.lo)
			if (height <= 0 && c.lo >= r.lo && c.lo <= r.hi) || (height > 0 && overlap*2 >= height) {
				r.lo, r.hi = min(r.lo, c.lo), max(r.hi, c.hi)
				r.cells = append(r.cells, c)
				continue
			}
		}
		rows = append(rows, row{lo: c.lo, hi: c.hi, cells: []cell{c}})
	}

	out := make([]string, len(rows))
	for i, r := range rows {
		slices.SortStableFunc(r.cells, func(a, b cell) int { return cmp.Compare(a.left, b.left) })
		parts := make([]string, len(r.cells))
		for j, c := range r.cells {
			parts[j] = c.text
		}
		out[i] = strings.Join(parts, " ")
	}
	return out
}

// onRow reports whether some row holds the description and, outside the
// description's own text, a number equal to paise. A description's digits (a
// strength, a size) therefore can't stand in for the amount.
//
// A description that is on no row whole may be one printed over two (week 5,
// session 1: a real bill wraps a long description under its column). It
// counts as found only by onTwoRows' narrow rule, and a description that is
// whole on any row never takes that road: if its amount isn't on that row, it
// isn't on its row, however many rows follow.
func onRow(rows []string, description string, paise int64) bool {
	desc := foldSpace(description)
	if desc == "" {
		return false
	}
	whole := false
	for _, r := range rows {
		i := strings.Index(r, desc)
		if i < 0 {
			continue
		}
		whole = true
		if PageNumbers(r[:i] + " " + r[i+len(desc):])[paise] {
			return true
		}
	}
	return !whole && onTwoRows(rows, desc, paise)
}

// onTwoRows is the rule for a wrapped description, and desc is folded and on
// no single row. Some word boundary cuts it into a first part and a rest such
// that row i holds the first part and row i+1 starts with the rest, each on
// whole words. The amount may then be a number on either of those two rows,
// outside the description's own text: the first part is cut out of row i, and
// the rest off the front of row i+1. So the digits of a strength that the
// description wraps in front of (650 in "Tab. Paracetamol / 650 mg") can't stand
// in for an amount either.
//
// Rows are in the order pageRows gives them, top of the page first, which is
// how PDFium reports a page whose y axis points up, as the generated bills and
// ordinary PDFs do. On a page whose axis runs the other way the rows come
// bottom first, no wrapped description is found, and its lines are flagged for
// a person, which is the safe way to fail.
//
// What the rule doesn't catch: two adjacent lines' descriptions merged into
// one, when the second line's row starts with its description (the compact
// layout). Row grounding can't tell that from a continuation, and the bill's
// gross check, which then finds a line missing, does.
func onTwoRows(rows []string, desc string, paise int64) bool {
	words := strings.Fields(desc)
	for i := 0; i+1 < len(rows); i++ {
		for k := 1; k < len(words); k++ {
			first, rest := strings.Join(words[:k], " "), strings.Join(words[k:], " ")
			at := indexWords(rows[i], first)
			if at < 0 || !startsWithWords(rows[i+1], rest) {
				continue
			}
			if PageNumbers(rows[i][:at] + " " + rows[i][at+len(first):] + " " + rows[i+1][len(rest):])[paise] {
				return true
			}
		}
	}
	return false
}

// indexWords is strings.Index for text made of whole words: the match must
// start and end at a space or an end of the row. It returns -1 for none.
func indexWords(row, words string) int {
	for from := 0; from <= len(row); {
		j := strings.Index(row[from:], words)
		if j < 0 {
			return -1
		}
		at := from + j
		if (at == 0 || row[at-1] == ' ') && (at+len(words) == len(row) || row[at+len(words)] == ' ') {
			return at
		}
		from = at + 1
	}
	return -1
}

// startsWithWords reports whether row begins with words as whole words.
func startsWithWords(row, words string) bool {
	return strings.HasPrefix(row, words) && (len(row) == len(words) || row[len(words)] == ' ')
}
