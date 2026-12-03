package extraction

import (
	"strconv"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
)

// The bill a perfect model would copy, shared by the tests and the end-to-end
// eval's fixture lines (week 5, session 7), so both read the same copy.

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

func ptr(s string) *string { return &s }
