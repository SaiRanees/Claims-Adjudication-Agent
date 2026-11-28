package extraction

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// billInputs builds the bills to extract from a packet's parts: every part
// typed as a hospital or pharmacy bill, with its prepared pages, in claim
// order.
func billInputs(pk devPacket, parts []jobs.Part) ([]jobs.BillInput, error) {
	adm, err := rules.ParseDate(pk.truth.Claim.Admission)
	if err != nil {
		return nil, fmt.Errorf("%s: admission: %w", pk.id, err)
	}
	var out []jobs.BillInput
	for _, p := range parts {
		if p.Type != jobs.PageHospitalBill && p.Type != jobs.PagePharmacyBill {
			continue
		}
		in := jobs.BillInput{Part: p, Admission: adm}
		for _, pg := range pk.pages {
			if pg.ID.File == p.File && pg.ID.Page >= p.FirstPage && pg.ID.Page <= p.LastPage {
				in.FileSHA256 = pg.FileSHA256
				in.Pages = append(in.Pages, pg.Page)
			}
		}
		out = append(out, in)
	}
	return out, nil
}

// truthParts are a packet's parts as its truth has them.
func truthParts(tr datagen.Truth) []jobs.Part {
	var parts []jobs.Part
	for _, f := range tr.Files {
		for _, p := range f.Parts {
			parts = append(parts, jobs.Part{File: f.Name, Type: pageType(p.Type), FirstPage: p.FirstPage, LastPage: p.LastPage})
		}
	}
	return parts
}

// truthBill finds the truth's bill for a part.
func truthBill(tr datagen.Truth, p jobs.Part) (datagen.TruthBill, bool) {
	for _, b := range tr.Bills {
		if b.File == p.File && b.FirstPage == p.FirstPage && b.LastPage == p.LastPage {
			return b, true
		}
	}
	return datagen.TruthBill{}, false
}

func ptr(s string) *string { return &s }

// truthAnswers are the answers a perfect model would give: every printed
// value copied from the truth, one answer per range, with the totals only
// on the range that holds the page printing them.
func truthAnswers(in jobs.BillInput, b datagen.TruthBill) []jobs.RangeAnswer {
	var answers []jobs.RangeAnswer
	for _, r := range in.Ranges() {
		a := jobs.RangeAnswer{First: r[0], Last: r[1]}
		a.Items.Bill = jobs.BillHeader{BillNumber: ptr(b.Number), BillDate: ptr(b.Date.Printed), PatientName: ptr(b.Patient)}
		if t := b.Totals; t.Page >= r[0] && t.Page <= r[1] {
			a.Items.Bill.GrossTotal = ptr(t.Gross.Printed)
			a.Items.Bill.NetTotal = ptr(t.Net.Printed)
			if t.Discount != nil {
				a.Items.Bill.Discount = ptr(t.Discount.Printed)
			}
		}
		a.Items.Lines = []jobs.Line{}
		a.Items.InstructionLikeText = []string{}
		for _, l := range b.Lines {
			if l.Page < r[0] || l.Page > r[1] {
				continue
			}
			line := jobs.Line{
				Page:        strconv.Itoa(l.Page - r[0] + 1),
				Description: l.Description,
				Quantity:    ptr(l.Quantity.Printed),
				UnitPrice:   ptr(l.UnitPrice.Printed),
				Amount:      ptr(l.Amount.Printed),
			}
			if l.ServiceDate != nil {
				line.ServiceDate = ptr(l.ServiceDate.Printed)
			}
			a.Items.Lines = append(a.Items.Lines, line)
		}
		answers = append(answers, a)
	}
	return answers
}

// TestAssembleOnTruth runs the parsers and checks on every dev-half bill
// as a perfect model would copy it: each printed value must parse to the
// truth's own figure and date, ground in its page's PDFium text, and pass
// the arithmetic and totals checks. A failure here is the code's, so a
// failure in the eval is the model's.
func TestAssembleOnTruth(t *testing.T) {
	bills := 0
	for _, pk := range preparedDevHalf(t) {
		ins, err := billInputs(pk, truthParts(pk.truth))
		if err != nil {
			t.Fatal(err)
		}
		for _, in := range ins {
			tb, ok := truthBill(pk.truth, in.Part)
			if !ok {
				t.Fatalf("%s: no truth bill for %+v", pk.id, in.Part)
			}
			bills++
			name := fmt.Sprintf("%s %s pages %d to %d", pk.id, in.Part.File, in.Part.FirstPage, in.Part.LastPage)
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
	if bills != 84 {
		t.Errorf("%d dev-half bills, want 84", bills)
	}
	t.Logf("%d dev-half bills assembled from their truth", bills)
}
