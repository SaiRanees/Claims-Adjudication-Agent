package extraction

import (
	"fmt"
	"testing"

	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
)

// TestAssembleOnTruth runs the parsers and checks on every dev-half bill
// as a perfect model would copy it: each printed value must parse to the
// truth's own figure and date, ground in its page's PDFium text, and pass
// the arithmetic and totals checks. A failure here is the code's, so a
// failure in the eval is the model's.
func TestAssembleOnTruth(t *testing.T) {
	bills := 0
	for _, pk := range preparedDevHalf(t) {
		ins, err := BillInputs(pk, TruthParts(pk.Truth))
		if err != nil {
			t.Fatal(err)
		}
		for _, in := range ins {
			tb, ok := TruthBill(pk.Truth, in.Part)
			if !ok {
				t.Fatalf("%s: no truth bill for %+v", pk.ID, in.Part)
			}
			bills++
			name := fmt.Sprintf("%s %s pages %d to %d", pk.ID, in.Part.File, in.Part.FirstPage, in.Part.LastPage)
			b := jobs.Assemble(in, truthAnswers(in, tb))
			for _, c := range b.Checks {
				if c.Outcome != jobs.Pass {
					t.Errorf("%s: %+v", name, c)
				}
			}
			if len(b.Lines) != len(tb.Lines) {
				t.Fatalf("%s: %d lines, truth %d", name, len(b.Lines), len(tb.Lines))
			}
			for i, l := range b.Lines {
				want := tb.Lines[i]
				var qv int64
				whole := false
				if l.Quantity != nil {
					qv, whole = l.Quantity.Whole()
				}
				switch {
				case l.Page != want.Page:
					t.Errorf("%s line %d: page %d, truth %d", name, i, l.Page, want.Page)
				case l.Amount == nil || l.Amount.Paise != want.Amount.Paise:
					t.Errorf("%s line %d: amount %+v, truth %d", name, i, l.Amount, want.Amount.Paise)
				case l.UnitPrice == nil || l.UnitPrice.Paise != want.UnitPrice.Paise:
					t.Errorf("%s line %d: unit price %+v, truth %d", name, i, l.UnitPrice, want.UnitPrice.Paise)
				case !whole || qv != want.Quantity.Value:
					t.Errorf("%s line %d: quantity %+v, truth %d", name, i, l.Quantity, want.Quantity.Value)
				case (want.ServiceDate == nil) != (l.ServiceDate == nil):
					t.Errorf("%s line %d: service date %v, truth %v", name, i, l.ServiceDate, want.ServiceDate)
				case want.ServiceDate != nil && l.ServiceDate.String() != want.ServiceDate.Date:
					t.Errorf("%s line %d: service date %s, truth %s", name, i, l.ServiceDate, want.ServiceDate.Date)
				case l.Description.Text != want.Description:
					t.Errorf("%s line %d: description %q, truth %q", name, i, l.Description.Text, want.Description)
				}
			}
			if b.Date == nil || b.Date.String() != tb.Date.Date {
				t.Errorf("%s: bill date %v, truth %s", name, b.Date, tb.Date.Date)
			}
			if b.Gross == nil || b.Gross.Paise != tb.Totals.Gross.Paise || b.Net == nil || b.Net.Paise != tb.Totals.Net.Paise {
				t.Errorf("%s: gross %+v net %+v, truth %d and %d", name, b.Gross, b.Net, tb.Totals.Gross.Paise, tb.Totals.Net.Paise)
			}
		}
	}
	if bills != 97 {
		t.Errorf("%d dev-half bills, want 97", bills)
	}
	t.Logf("%d dev-half bills assembled from their truth", bills)
}
