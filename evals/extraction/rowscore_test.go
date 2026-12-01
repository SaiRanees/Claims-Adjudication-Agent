package extraction

import (
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
)

// TestScoreBillRowGrounding: a matched line with a wrong amount is a silent
// error only when nothing flagged it, and row grounding is one of the things
// that can. A wrong amount grounded on its page and on its row, on a bill that
// adds up, is silent; the same amount off its row is flagged, counted as
// grounded on the page only, and no longer silent. A row that couldn't be
// checked is no pass either, so it isn't silent.
func TestScoreBillRowGrounding(t *testing.T) {
	for _, tc := range []struct {
		name        string
		onRow       jobs.Outcome
		wantSilent  int
		wantRowOnly int
		wantOnRow   int
	}{
		{"on the row", jobs.Pass, 1, 0, 1},
		{"off the row", jobs.Fail, 0, 1, 0},
		{"not checked", jobs.NotChecked, 0, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := BillResult{
				Bill: Bill{Found: true, Truth: datagen.TruthBill{Lines: []datagen.TruthLine{tline(1, "Room Rent", 400000)}}},
				Got: jobs.ExtractedBill{
					// The model copied 3,500.00 from another row, a number the page does print.
					Lines: []jobs.ExtractedLine{line(1, "Room Rent", 350000)},
					Checks: []jobs.Check{
						{Name: jobs.CheckAmountGrounded, Line: 0, Outcome: jobs.Pass},
						{Name: jobs.CheckAmountOnRow, Line: 0, Outcome: tc.onRow},
						{Name: jobs.CheckGross, Line: -1, Outcome: jobs.Pass},
					},
				},
			}
			s := scoreBill(r)
			if s.SilentErrors != tc.wantSilent || s.RowOnlyFailures != tc.wantRowOnly || s.AmountsOnRow.N != tc.wantOnRow || s.AmountsOnRow.Of != 1 {
				t.Errorf("silent %d, grounded on the page only %d, on the row %v; want %d, %d, %d of 1",
					s.SilentErrors, s.RowOnlyFailures, s.AmountsOnRow, tc.wantSilent, tc.wantRowOnly, tc.wantOnRow)
			}
			if s.Amount.N != 0 || s.Amount.Of != 1 {
				t.Errorf("the amount should be matched and wrong: %+v", s.Amount)
			}
		})
	}
}
