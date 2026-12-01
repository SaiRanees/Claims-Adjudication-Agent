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
func onRow(rows []string, description string, paise int64) bool {
	desc := foldSpace(description)
	if desc == "" {
		return false
	}
	for _, r := range rows {
		i := strings.Index(r, desc)
		if i < 0 {
			continue
		}
		if PageNumbers(r[:i] + " " + r[i+len(desc):])[paise] {
			return true
		}
	}
	return false
}
