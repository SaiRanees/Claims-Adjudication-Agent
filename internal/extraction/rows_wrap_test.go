package extraction

import (
	"slices"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
)

// wrappedSpans are two lines whose descriptions wrap, as the generator prints
// them: the first words beside the numbers, the rest alone on a row 11 points
// below, the next line a full row under that.
//
//	Tab. Paracetamol        1  12.00  12.00
//	650 mg
//	Cap. Omeprazole         2   8.00  16.00
//	20 mg
func wrappedSpans() []documents.TextSpan {
	return []documents.TextSpan{
		cellAt("Tab. Paracetamol ", 40, 708.2, 700.0),
		cellAt("1 ", 300, 708.2, 702.0),
		cellAt("12.00 ", 400, 708.3, 700.9),
		cellAt("12.00", 520, 708.3, 700.9),
		cellAt("650 mg", 40, 697.2, 689.0),

		cellAt("Cap. Omeprazole ", 40, 676.2, 668.0),
		cellAt("2 ", 300, 676.2, 670.0),
		cellAt("8.00 ", 400, 676.3, 668.9),
		cellAt("16.00", 520, 676.3, 668.9),
		cellAt("20 mg", 40, 665.2, 657.0),
	}
}

const (
	paracetamol = "Tab. Paracetamol 650 mg"
	omeprazole  = "Cap. Omeprazole 20 mg"
)

func TestWrappedRows(t *testing.T) {
	want := []string{
		"Tab. Paracetamol 1 12.00 12.00",
		"650 mg",
		"Cap. Omeprazole 2 8.00 16.00",
		"20 mg",
	}
	if got := pageRows(wrappedSpans()); !slices.Equal(got, want) {
		t.Fatalf("rows %q, want %q", got, want)
	}
}

func TestOnRowWrappedDescription(t *testing.T) {
	rows := pageRows(wrappedSpans())
	// The numbers sit on the first row; the rest of the description is alone.
	if !onRow(rows, paracetamol, 1200) {
		t.Error("the paracetamol amount, on the first row, isn't grounded")
	}
	if !onRow(rows, omeprazole, 1600) {
		t.Error("the omeprazole amount, on the first row, isn't grounded")
	}

	t.Run("an amount on the second row grounds too", func(t *testing.T) {
		spans := wrappedSpans()
		spans[4] = cellAt("650 mg ", 40, 697.2, 689.0)
		spans = append(spans, cellAt("12.00", 520, 697.3, 689.9))
		spans = slices.Delete(spans, 2, 4) // the first row keeps no unit price or amount
		rows := pageRows(spans)
		if !slices.Contains(rows, "650 mg 12.00") {
			t.Fatalf("rows %q", rows)
		}
		if !onRow(rows, paracetamol, 1200) {
			t.Error("an amount on the second of a wrapped description's rows isn't grounded")
		}
		if onRow(rows, paracetamol, 1600) {
			t.Error("another line's amount grounds the paracetamol")
		}
	})

	t.Run("a number in the rest of the description doesn't ground an amount", func(t *testing.T) {
		// 650 is printed in the description's rest, and 20 in the other's. The
		// premise: a bare integer on the page is read as an amount, so only the
		// rule keeps these out.
		if !PageNumbers("650 mg")[65000] || !PageNumbers("20 mg")[2000] {
			t.Fatal("a bare integer isn't read as an amount, so this test would prove nothing")
		}
		if onRow(rows, paracetamol, 65000) {
			t.Error("650, the strength the description wraps in front of, grounds an amount of 650.00")
		}
		if onRow(rows, omeprazole, 2000) {
			t.Error("20, the strength, grounds an amount of 20.00")
		}
	})

	t.Run("an amount that is on no row of the description doesn't ground", func(t *testing.T) {
		if onRow(rows, paracetamol, 777) {
			t.Error("a number that isn't on the page grounds")
		}
	})
}

// TestOnRowWrappedSwappedAmounts is the swap check for wrapped lines: each
// line's amount is a number on the page, but on the other line's rows.
func TestOnRowWrappedSwappedAmounts(t *testing.T) {
	rows := pageRows(wrappedSpans())
	if onRow(rows, paracetamol, 1600) {
		t.Error("the omeprazole amount grounds the paracetamol line")
	}
	if onRow(rows, omeprazole, 1200) {
		t.Error("the paracetamol amount grounds the omeprazole line")
	}
	// The unit price of one is on the other's row too.
	if onRow(rows, paracetamol, 800) || onRow(rows, omeprazole, 1200) {
		t.Error("a unit price from the other line grounds")
	}
}

// TestOnRowNeverWidensAWholeDescription: a description that is whole on a row
// is judged on that row alone, however the rows below look.
func TestOnRowNeverWidensAWholeDescription(t *testing.T) {
	t.Run("a first part alone, with its amount on the rows below", func(t *testing.T) {
		spans := []documents.TextSpan{
			cellAt("Tab. Paracetamol ", 40, 708.2, 700.0),
			cellAt("1 ", 300, 708.2, 702.0),
			cellAt("650 mg ", 40, 697.2, 689.0),
			cellAt("12.00", 520, 697.3, 689.9),
		}
		rows := pageRows(spans)
		if !slices.Equal(rows, []string{"Tab. Paracetamol 1", "650 mg 12.00"}) {
			t.Fatalf("rows %q", rows)
		}
		// "Tab. Paracetamol" is whole on the first row, where 12.00 isn't.
		if onRow(rows, "Tab. Paracetamol", 1200) {
			t.Error("a single-row description took an amount from the row below")
		}
		// Wrapped, the same amount is on one of its two rows.
		if !onRow(rows, paracetamol, 1200) {
			t.Error("the wrapped description's amount, on its second row, isn't grounded")
		}
	})

	t.Run("the swapped lines of an ordinary bill still fail", func(t *testing.T) {
		rows := pageRows(tableSpans())
		if onRow(rows, "Room Rent", 350000) || onRow(rows, "CT Scan", 400000) {
			t.Error("swapped amounts of single-row descriptions ground")
		}
	})
}

func TestOnRowTwoRowsNeedsWholeWordsInOrder(t *testing.T) {
	tests := []struct {
		name  string
		spans []documents.TextSpan
		desc  string
		paise int64
		want  bool
	}{
		{"the first part inside a longer word", []documents.TextSpan{
			cellAt("Tab. Paracetamolx ", 40, 708.2, 700.0), cellAt("12.00", 520, 708.3, 700.9),
			cellAt("650 mg", 40, 697.2, 689.0),
		}, paracetamol, 1200, false},
		{"the rest starting inside a longer word", []documents.TextSpan{
			cellAt("Tab. Paracetamol ", 40, 708.2, 700.0), cellAt("12.00", 520, 708.3, 700.9),
			cellAt("650 mgs", 40, 697.2, 689.0),
		}, paracetamol, 1200, false},
		{"the rest above the first part", []documents.TextSpan{
			cellAt("650 mg", 40, 720.2, 712.0),
			cellAt("Tab. Paracetamol ", 40, 708.2, 700.0), cellAt("12.00", 520, 708.3, 700.9),
		}, paracetamol, 1200, false},
		{"the rest two rows below", []documents.TextSpan{
			cellAt("Tab. Paracetamol ", 40, 708.2, 700.0), cellAt("12.00", 520, 708.3, 700.9),
			cellAt("Gross Amount", 40, 689.2, 681.0),
			cellAt("650 mg", 40, 670.2, 662.0),
		}, paracetamol, 1200, false},
		{"the rest on a row that doesn't start with it", []documents.TextSpan{
			cellAt("Tab. Paracetamol ", 40, 708.2, 700.0), cellAt("12.00", 520, 708.3, 700.9),
			cellAt("1 ", 20, 697.2, 689.0), cellAt("650 mg", 40, 697.2, 689.0),
		}, paracetamol, 1200, false},
		{"found over two rows", []documents.TextSpan{
			cellAt("Tab. Paracetamol ", 40, 708.2, 700.0), cellAt("12.00", 520, 708.3, 700.9),
			cellAt("650 mg", 40, 697.2, 689.0),
		}, paracetamol, 1200, true},
		{"a description on no row at all", []documents.TextSpan{
			cellAt("Room Rent", 40, 708.2, 700.0), cellAt("12.00", 520, 708.3, 700.9),
			cellAt("650 mg", 40, 697.2, 689.0),
		}, paracetamol, 1200, false},
		{"one row, nothing to join", []documents.TextSpan{
			cellAt("Tab. Paracetamol ", 40, 708.2, 700.0), cellAt("12.00", 520, 708.3, 700.9),
		}, paracetamol, 1200, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := onRow(pageRows(tt.spans), tt.desc, tt.paise); got != tt.want {
				t.Errorf("onRow = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestRowGroundingOfWrappedLines runs the rule through Assemble: the right
// amounts of two wrapped lines pass, the swapped ones both fail, and the draft
// flags them.
func TestRowGroundingOfWrappedLines(t *testing.T) {
	in := rowBill(t, wrappedSpans(), true)
	in.Pages[0].Text = "Tab. Paracetamol 1 12.00 12.00\n650 mg\nCap. Omeprazole 2 8.00 16.00\n20 mg\n"

	right := assembleRows(in,
		line("1", paracetamol, "1", "12.00", "12.00"),
		line("1", omeprazole, "2", "8.00", "16.00"))
	if got := lineChecks(right, CheckAmountOnRow); !slices.Equal(got, []Outcome{Pass, Pass}) {
		t.Errorf("right amounts of wrapped lines: %v, want both passing", got)
	}
	if got := lineChecks(right, CheckUnitPriceOnRow); !slices.Equal(got, []Outcome{Pass, Pass}) {
		t.Errorf("right unit prices of wrapped lines: %v, want both passing", got)
	}

	swapped := assembleRows(in,
		line("1", paracetamol, "1", "12.00", "16.00"),
		line("1", omeprazole, "2", "8.00", "12.00"))
	if got := lineChecks(swapped, CheckAmountGrounded); !slices.Equal(got, []Outcome{Pass, Pass}) {
		t.Fatalf("page grounding of the swapped amounts: %v, want both passing", got)
	}
	if got := lineChecks(swapped, CheckAmountOnRow); !slices.Equal(got, []Outcome{Fail, Fail}) {
		t.Errorf("swapped amounts of wrapped lines: %v, want both failing", got)
	}
}
