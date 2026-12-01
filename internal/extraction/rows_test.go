package extraction

import (
	"slices"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
)

// cellAt is one table cell as PDFium reports it: a run of text with its box.
// Top is above Bottom, as on the generated bills.
func cellAt(text string, left, top, bottom float64) documents.TextSpan {
	return documents.TextSpan{Text: text, Left: left, Top: top, Right: left + 10*float64(len(text)), Bottom: bottom}
}

// tableSpans are two rows of a bill's table, with the one-or-two-point
// differences between cells of a row that the generated bills have, and the
// cells given out of order.
func tableSpans() []documents.TextSpan {
	return []documents.TextSpan{
		cellAt("Gross Amount ", 330, 591.6, 584.9),
		cellAt("3,500.00", 520, 615.3, 607.9), // the second row's amount, first in the list
		cellAt("CT Scan ", 40, 615.2, 607.0),
		cellAt("1 ", 300, 615.2, 609.0),
		cellAt("3,500.00 ", 400, 615.3, 607.9),
		cellAt("Room Rent ", 40, 631.6, 623.0),
		cellAt("2 ", 300, 631.2, 624.9),
		cellAt("2,000.00 ", 400, 631.3, 623.9),
		cellAt("4,000.00", 520, 631.3, 623.9),
		cellAt("7,500.00", 520, 591.6, 583.8),
	}
}

func TestPageRows(t *testing.T) {
	got := pageRows(tableSpans())
	want := []string{
		"Room Rent 2 2,000.00 4,000.00",
		"CT Scan 1 3,500.00 3,500.00",
		"Gross Amount 7,500.00",
	}
	if !slices.Equal(got, want) {
		t.Errorf("rows %q, want %q", got, want)
	}

	t.Run("a page whose y axis runs the other way gives the same rows", func(t *testing.T) {
		flipped := tableSpans()
		for i := range flipped {
			flipped[i].Top, flipped[i].Bottom = -flipped[i].Top, -flipped[i].Bottom
		}
		if got := pageRows(flipped); !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))) {
			t.Errorf("rows %q, want the same rows as %q", got, want)
		}
	})
	t.Run("rows a line apart don't merge, and a row's cells that are a point off do", func(t *testing.T) {
		got := pageRows([]documents.TextSpan{
			cellAt("a", 10, 100, 92), cellAt("b", 50, 99, 91.5),
			cellAt("c", 10, 84, 76), cellAt("d", 50, 83.5, 76),
		})
		if want := []string{"a b", "c d"}; !slices.Equal(got, want) {
			t.Errorf("rows %q, want %q", got, want)
		}
	})
	t.Run("no spans, no rows", func(t *testing.T) {
		if got := pageRows(nil); len(got) != 0 {
			t.Errorf("rows %q", got)
		}
	})
}

// rowBill is a one-page bill whose page has the table above, with its text.
func rowBill(t *testing.T, spans []documents.TextSpan, layer bool) BillInput {
	t.Helper()
	text := "Room Rent 2 2,000.00 4,000.00\nCT Scan 1 3,500.00 3,500.00\nGross Amount 7,500.00\n"
	if !layer {
		text = ""
	}
	return BillInput{
		Part:       Part{File: "hospital-bill.pdf", Type: PageHospitalBill, FirstPage: 1, LastPage: 1},
		FileSHA256: fileSHA,
		Admission:  mustDate(t, "2025-09-20"),
		Pages: []documents.Page{{PageRead: documents.PageRead{
			Number: 1, Text: text, Spans: spans, HasTextLayer: documents.HasTextLayer(text),
		}}},
	}
}

func lineChecks(b ExtractedBill, name CheckName) []Outcome {
	var out []Outcome
	for _, c := range b.Checks {
		if c.Name == name {
			out = append(out, c.Outcome)
		}
	}
	return out
}

func assembleRows(in BillInput, lines ...Line) ExtractedBill {
	return Assemble(in, []RangeAnswer{{First: 1, Last: 1, Items: LineItems{
		Bill: totals("7,500.00", "", "7,500.00"), Lines: lines,
	}}})
}

// TestRowGroundingSwappedAmounts: two amounts swapped between two lines are
// both numbers on the page, so page grounding passes them; row grounding,
// which needs each beside its own description, fails both, and the draft flags
// both lines.
func TestRowGroundingSwappedAmounts(t *testing.T) {
	in := rowBill(t, tableSpans(), true)
	right := assembleRows(in,
		line("1", "Room Rent", "2", "2,000.00", "4,000.00"),
		line("1", "CT Scan", "1", "3,500.00", "3,500.00"))
	if got := lineChecks(right, CheckAmountOnRow); !slices.Equal(got, []Outcome{Pass, Pass}) {
		t.Errorf("right amounts on their rows: %v", got)
	}
	if got := lineChecks(right, CheckUnitPriceOnRow); !slices.Equal(got, []Outcome{Pass, Pass}) {
		t.Errorf("right unit prices on their rows: %v", got)
	}

	swapped := assembleRows(in,
		line("1", "Room Rent", "2", "2,000.00", "3,500.00"),
		line("1", "CT Scan", "1", "3,500.00", "4,000.00"))
	if got := lineChecks(swapped, CheckAmountGrounded); !slices.Equal(got, []Outcome{Pass, Pass}) {
		t.Fatalf("page grounding of the swapped amounts: %v, want both passing, which is why row grounding exists", got)
	}
	if got := lineChecks(swapped, CheckAmountOnRow); !slices.Equal(got, []Outcome{Fail, Fail}) {
		t.Errorf("swapped amounts on their rows: %v, want both failing", got)
	}
	// The unit prices weren't swapped.
	if got := lineChecks(swapped, CheckUnitPriceOnRow); !slices.Equal(got, []Outcome{Pass, Pass}) {
		t.Errorf("unit prices on their rows: %v", got)
	}

	claim := ClaimInput{Admission: nd(t, "2025-09-20"), Discharge: nd(t, "2025-09-22")}
	d := Normalize(NormalizeInput{Claim: claim, Files: []string{"hospital-bill.pdf"}, Parts: nparts([]ExtractedBill{swapped}),
		Bills: []ExtractedBill{swapped}, Register: nregister})
	if len(d.Lines) != 2 {
		t.Fatalf("%d draft lines", len(d.Lines))
	}
	for _, l := range d.Lines {
		// The swap also breaks quantity times unit price, so the flags hold more than the row's.
		if !slices.Contains(l.Flags, "check_amount_on_row") {
			t.Errorf("line %s is flagged %v, want check_amount_on_row among them", l.Label, l.Flags)
		}
	}
	d = Normalize(NormalizeInput{Claim: claim, Files: []string{"hospital-bill.pdf"}, Parts: nparts([]ExtractedBill{right}),
		Bills: []ExtractedBill{right}, Register: nregister})
	for _, l := range d.Lines {
		for _, f := range l.Flags {
			if f == "check_amount_on_row" || f == "check_unit_price_on_row" {
				t.Errorf("line %s of the right bill is flagged %s", l.Label, f)
			}
		}
	}
}

// TestRowGroundingNeedsMoreThanADescriptionsDigits: a number inside the
// description (a strength, a size) can't ground an amount equal to it.
func TestRowGroundingNeedsMoreThanADescriptionsDigits(t *testing.T) {
	spans := []documents.TextSpan{
		cellAt("Tab. Paracetamol 650 mg ", 40, 631.6, 623.0),
		cellAt("1 ", 300, 631.2, 624.9),
		cellAt("12.00 ", 400, 631.3, 623.9),
		cellAt("12.00", 520, 631.3, 623.9),
	}
	in := rowBill(t, spans, true)
	in.Pages[0].Text = "Tab. Paracetamol 650 mg 1 12.00 12.00\n"
	b := assembleRows(in, line("1", "Tab. Paracetamol 650 mg", "1", "12.00", "650.00"))
	if got := lineChecks(b, CheckAmountGrounded); !slices.Equal(got, []Outcome{Pass}) {
		t.Fatalf("page grounding: %v, want pass (650 is on the page)", got)
	}
	if got := lineChecks(b, CheckAmountOnRow); !slices.Equal(got, []Outcome{Fail}) {
		t.Errorf("row grounding of 650.00: %v, want fail", got)
	}
	b = assembleRows(in, line("1", "Tab. Paracetamol 650 mg", "1", "12.00", "12.00"))
	if got := lineChecks(b, CheckAmountOnRow); !slices.Equal(got, []Outcome{Pass}) {
		t.Errorf("row grounding of 12.00: %v, want pass", got)
	}
}

// TestRowGroundingNotChecked: with no text layer, or no text positions, a row
// can't be found, and the check says so instead of passing or failing.
func TestRowGroundingNotChecked(t *testing.T) {
	l := line("1", "Room Rent", "2", "2,000.00", "4,000.00")
	for _, tc := range []struct {
		name string
		in   BillInput
	}{
		{"no text layer", rowBill(t, tableSpans(), false)},
		{"no spans", rowBill(t, nil, true)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := assembleRows(tc.in, l)
			if got := lineChecks(b, CheckAmountOnRow); !slices.Equal(got, []Outcome{NotChecked}) {
				t.Errorf("amount on its row: %v", got)
			}
			if got := lineChecks(b, CheckUnitPriceOnRow); !slices.Equal(got, []Outcome{NotChecked}) {
				t.Errorf("unit price on its row: %v", got)
			}
		})
	}
	t.Run("a value the line doesn't print", func(t *testing.T) {
		b := assembleRows(rowBill(t, tableSpans(), true), Line{Page: "1", Description: "Room Rent", Amount: ptr("4,000.00")})
		if got := lineChecks(b, CheckUnitPriceOnRow); !slices.Equal(got, []Outcome{NotChecked}) {
			t.Errorf("unit price on its row: %v", got)
		}
		if got := lineChecks(b, CheckAmountOnRow); !slices.Equal(got, []Outcome{Pass}) {
			t.Errorf("amount on its row: %v", got)
		}
	})
}
