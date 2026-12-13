package extraction

import (
	"fmt"
	"math"
	"math/bits"
	"regexp"
	"strconv"
	"strings"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// Outcome is a check's result.
type Outcome string

// The outcomes. NotChecked means the check couldn't run, and says why: a
// value wasn't printed, or a page has no text layer to ground it in.
const (
	Pass       Outcome = "pass"
	Fail       Outcome = "fail"
	NotChecked Outcome = "not_checked"
)

// CheckName names a check.
type CheckName string

// The checks, on every line and bill (ADR 0015).
const (
	// CheckParsed: a printed value parsed. A required value the model
	// returned as null fails it too.
	CheckParsed CheckName = "parsed"
	// CheckAmountGrounded and CheckUnitPriceGrounded: the value equals, as
	// a parsed value, a number in the text of the line's page.
	CheckAmountGrounded    CheckName = "amount_grounded"
	CheckUnitPriceGrounded CheckName = "unit_price_grounded"
	// CheckAmountOnRow and CheckUnitPriceOnRow, row grounding: the value is a
	// number on the same text row of the page as the line's description, rows
	// being the page's PDFium spans grouped by their place on the page. A line
	// grounded on its page but not on its row has two amounts swapped, or a
	// description copied from one row and a value from another. A failure
	// flags the line (check_amount_on_row), and the eval no longer counts a
	// wrong amount that fails it as a silent error.
	CheckAmountOnRow    CheckName = "amount_on_row"
	CheckUnitPriceOnRow CheckName = "unit_price_on_row"
	// CheckArithmetic: quantity times unit price is the amount, exactly.
	CheckArithmetic CheckName = "arithmetic"
	// CheckWholeQuantity: the quantity is a whole number. A fraction is
	// kept as printed and fails it, for review.
	CheckWholeQuantity CheckName = "whole_quantity"
	// CheckGross: the bill's lines add up to its gross total.
	CheckGross CheckName = "lines_add_up_to_gross"
	// CheckNet: the gross total less the discount is the net total.
	CheckNet CheckName = "gross_less_discount_is_net"
	// CheckTotalsAgree: every range that prints totals prints the same.
	CheckTotalsAgree CheckName = "ranges_agree_on_totals"
)

// Check is one check's result. Line indexes the bill's lines, or is -1 for
// a check on the bill.
type Check struct {
	Name    CheckName `json:"name"`
	Line    int       `json:"line"`
	Field   string    `json:"field,omitempty"`
	Outcome Outcome   `json:"outcome"`
	Detail  string    `json:"detail,omitempty"`
}

// Amount is an amount as printed and in paise.
type Amount struct {
	Printed string `json:"printed"`
	Paise   int64  `json:"paise"`
}

// ExtractedLine is one charge line, parsed. A value that wasn't printed,
// or didn't parse, is nil; its Check says which.
type ExtractedLine struct {
	// Page is the file's page that prints the line.
	Page               int         `json:"page"`
	ServiceDatePrinted *string     `json:"service_date_printed"`
	ServiceDate        *rules.Date `json:"-"`
	Description        Description `json:"description"`
	Quantity           *Quantity   `json:"quantity"`
	UnitPrice          *Amount     `json:"unit_price"`
	Amount             *Amount     `json:"amount"`
	// Flags are for review, such as totals_mismatch.
	Flags []string `json:"flags,omitempty"`
}

// FlagTotalsMismatch marks the lines of a bill whose totals still didn't
// add up after its re-extraction.
const FlagTotalsMismatch = "totals_mismatch"

// ExtractedBill is one bill's lines and totals, parsed and checked.
type ExtractedBill struct {
	Part        Part            `json:"part"`
	Number      *string         `json:"number"`
	DatePrinted *string         `json:"date_printed"`
	Date        *rules.Date     `json:"-"`
	Patient     *string         `json:"patient"`
	Hospital    *string         `json:"hospital"`
	Gross       *Amount         `json:"gross"`
	Discount    *Amount         `json:"discount"`
	Net         *Amount         `json:"net"`
	Lines       []ExtractedLine `json:"lines"`
	// ModelInstructionLike is what the model copied as instruction-like
	// text; CodeInstructionLike is what ScanInstructionLike found on the
	// bill's pages. M3 routes both to review.
	ModelInstructionLike []string         `json:"model_instruction_like"`
	CodeInstructionLike  []InstructionHit `json:"code_instruction_like"`
	Checks               []Check          `json:"checks"`
	Attempts             []Attempt        `json:"attempts"`
	// Reextraction is set when the totals didn't add up the first time.
	Reextraction *Reextraction `json:"reextraction,omitempty"`
	// SecondPass is set when a range of the bill includes a page with no text layer: the
	// second reading and how it compared (ADR 0028).
	SecondPass *SecondPass `json:"second_pass,omitempty"`
}

// Figures are what the totals checks compare.
type Figures struct {
	// LinesSum is nil when a line has no amount, or the sum overflows.
	LinesSum *int64  `json:"lines_sum"`
	Gross    *Amount `json:"gross"`
	Discount *Amount `json:"discount"`
	Net      *Amount `json:"net"`
}

// Reextraction records a totals re-extraction: the first extraction's
// figures, and why the re-extraction failed, if it did.
type Reextraction struct {
	First  Figures `json:"first"`
	Failed string  `json:"failed,omitempty"`
}

// Figures returns the bill's lines' sum and its printed totals.
func (b ExtractedBill) Figures() Figures {
	f := Figures{Gross: b.Gross, Discount: b.Discount, Net: b.Net}
	var sum int64
	for _, l := range b.Lines {
		if l.Amount == nil {
			return f
		}
		s, ok := addExact(sum, l.Amount.Paise)
		if !ok {
			return f
		}
		sum = s
	}
	f.LinesSum = &sum
	return f
}

// Failed lists the checks that failed.
func (b ExtractedBill) Failed() []Check {
	var out []Check
	for _, c := range b.Checks {
		if c.Outcome == Fail {
			out = append(out, c)
		}
	}
	return out
}

func (b *ExtractedBill) flagLines() {
	for i := range b.Lines {
		b.Lines[i].Flags = append(b.Lines[i].Flags, FlagTotalsMismatch)
	}
}

func addExact(a, b int64) (int64, bool) {
	if b > 0 && a > math.MaxInt64-b {
		return 0, false
	}
	return a + b, true
}

// Assemble stitches a bill's range answers in page order, parses every
// printed value and runs the checks. It is pure: the same bill and answers
// always give the same result. Header fields come from the first range
// that prints them; the totals from the range holding the bill's last
// page, and any other range that prints different totals fails
// CheckTotalsAgree.
func Assemble(in BillInput, answers []RangeAnswer) ExtractedBill {
	b := ExtractedBill{Part: in.Part, ModelInstructionLike: []string{}, CodeInstructionLike: []InstructionHit{}}
	add := func(c Check) { b.Checks = append(b.Checks, c) }
	parseTotal := func(field string, s *string) *Amount {
		if s == nil {
			return nil
		}
		p, err := ParseAmount(*s)
		if err != nil {
			add(Check{Name: CheckParsed, Line: -1, Field: field, Outcome: Fail, Detail: err.Error()})
			return nil
		}
		return &Amount{Printed: *s, Paise: p}
	}
	for _, a := range answers {
		h := a.Items.Bill
		b.Number = firstSet(b.Number, h.BillNumber)
		b.DatePrinted = firstSet(b.DatePrinted, h.BillDate)
		b.Patient = firstSet(b.Patient, h.PatientName)
		b.Hospital = firstSet(b.Hospital, h.HospitalName)
		for _, s := range a.Items.InstructionLikeText {
			b.ModelInstructionLike = append(b.ModelInstructionLike, capSnippet(s))
		}
	}
	if b.DatePrinted != nil {
		d, err := ParseDate(*b.DatePrinted, in.Admission)
		if err != nil {
			add(Check{Name: CheckParsed, Line: -1, Field: "bill_date", Outcome: Fail, Detail: err.Error()})
		} else {
			b.Date = &d
		}
	}
	// The totals, from the range holding the bill's last page.
	var last *RangeAnswer
	for i := range answers {
		if answers[i].Last == in.Part.LastPage {
			last = &answers[i]
		}
	}
	if last != nil {
		h := last.Items.Bill
		b.Gross = parseTotal("gross_total", h.GrossTotal)
		b.Discount = parseTotal("discount", h.Discount)
		b.Net = parseTotal("net_total", h.NetTotal)
	}
	if len(answers) > 1 {
		agree := Check{Name: CheckTotalsAgree, Line: -1, Outcome: Pass}
		for _, a := range answers {
			if last != nil && a.First == last.First {
				continue
			}
			h := a.Items.Bill
			for _, t := range []struct {
				field   string
				printed *string
				final   *Amount
			}{{"gross_total", h.GrossTotal, b.Gross}, {"discount", h.Discount, b.Discount}, {"net_total", h.NetTotal, b.Net}} {
				if t.printed == nil {
					continue
				}
				p, err := ParseAmount(*t.printed)
				if err == nil && t.final != nil && p == t.final.Paise {
					continue
				}
				final := "nothing"
				if t.final != nil {
					final = t.final.Printed
				}
				agree.Outcome = Fail
				agree.Detail += fmt.Sprintf("pages %d to %d print %s %q, the last page's range %s; ", a.First, a.Last, t.field, *t.printed, final)
			}
		}
		agree.Detail = strings.TrimSuffix(agree.Detail, "; ")
		add(agree)
	}
	// The lines, in page order.
	numbers := map[int]map[int64]bool{}
	rows := map[int][]string{}
	for _, a := range answers {
		for _, l := range a.Items.Lines {
			i := len(b.Lines)
			k, err := strconv.Atoi(l.Page)
			page := a.First + k - 1
			if err != nil || k < 1 || page > a.Last {
				// Decode holds the page to the request's enum, so this is
				// a bug, not the model's mistake.
				add(Check{Name: CheckParsed, Line: i, Field: "page", Outcome: Fail, Detail: fmt.Sprintf("page %q outside pages 1 to %d", l.Page, a.Last-a.First+1)})
				page = a.First
			}
			line := ExtractedLine{Page: page, ServiceDatePrinted: l.ServiceDate, Description: NormalizeDescription(l.Description)}
			if l.ServiceDate != nil {
				d, err := ParseDate(*l.ServiceDate, in.Admission)
				if err != nil {
					add(Check{Name: CheckParsed, Line: i, Field: "service_date", Outcome: Fail, Detail: err.Error()})
				} else {
					line.ServiceDate = &d
				}
			}
			if l.Quantity != nil {
				q, err := ParseQuantity(*l.Quantity)
				if err != nil {
					add(Check{Name: CheckParsed, Line: i, Field: "quantity", Outcome: Fail, Detail: err.Error()})
				} else {
					line.Quantity = &q
				}
			}
			for _, f := range []struct {
				field   string
				printed *string
				dst     **Amount
			}{{"unit_price", l.UnitPrice, &line.UnitPrice}, {"amount", l.Amount, &line.Amount}} {
				switch {
				case f.printed == nil && f.field == "amount":
					add(Check{Name: CheckParsed, Line: i, Field: f.field, Outcome: Fail, Detail: "a charge line needs an amount; the model returned none"})
				case f.printed != nil:
					p, err := ParseAmount(*f.printed)
					if err != nil {
						add(Check{Name: CheckParsed, Line: i, Field: f.field, Outcome: Fail, Detail: err.Error()})
					} else {
						*f.dst = &Amount{Printed: *f.printed, Paise: p}
					}
				}
			}
			pg := in.page(page)
			if numbers[page] == nil {
				numbers[page] = PageNumbers(pg.Text)
			}
			for _, g := range []struct {
				name CheckName
				v    *Amount
			}{{CheckAmountGrounded, line.Amount}, {CheckUnitPriceGrounded, line.UnitPrice}} {
				c := Check{Name: g.name, Line: i}
				switch {
				case g.v == nil:
					c.Outcome, c.Detail = NotChecked, "no value"
				case !pg.HasTextLayer:
					// The second pass over the range (ADR 0028) is the only agreement such a page gets.
					c.Outcome, c.Detail = NotChecked, fmt.Sprintf("page %d has no text layer", page)
				case numbers[page][g.v.Paise]:
					c.Outcome = Pass
				default:
					c.Outcome, c.Detail = Fail, fmt.Sprintf("%q isn't a number on page %d", g.v.Printed, page)
				}
				add(c)
			}
			if rows[page] == nil && pg.HasTextLayer {
				rows[page] = pageRows(pg.Spans)
			}
			for _, g := range []struct {
				name CheckName
				v    *Amount
			}{{CheckAmountOnRow, line.Amount}, {CheckUnitPriceOnRow, line.UnitPrice}} {
				c := Check{Name: g.name, Line: i}
				switch {
				case g.v == nil:
					c.Outcome, c.Detail = NotChecked, "no value"
				case !pg.HasTextLayer:
					c.Outcome, c.Detail = NotChecked, fmt.Sprintf("page %d has no text layer", page)
				case len(rows[page]) == 0:
					c.Outcome, c.Detail = NotChecked, fmt.Sprintf("page %d has no text positions", page)
				case onRow(rows[page], line.Description.Text, g.v.Paise):
					c.Outcome = Pass
				default:
					c.Outcome, c.Detail = Fail, fmt.Sprintf("the description and %q aren't on one text row of page %d", g.v.Printed, page)
				}
				add(c)
			}
			add(arithmetic(i, line))
			if line.Quantity != nil {
				c := Check{Name: CheckWholeQuantity, Line: i, Outcome: Pass}
				if _, whole := line.Quantity.Whole(); !whole {
					c.Outcome, c.Detail = Fail, fmt.Sprintf("quantity %q is a fraction, kept as printed", line.Quantity.Printed)
				}
				add(c)
			}
			b.Lines = append(b.Lines, line)
		}
	}
	for _, pg := range in.Pages {
		b.CodeInstructionLike = append(b.CodeInstructionLike, ScanInstructionLike(pg.Text)...)
	}
	// The totals checks.
	f := b.Figures()
	gross := Check{Name: CheckGross, Line: -1}
	switch {
	case f.Gross == nil:
		gross.Outcome, gross.Detail = Fail, "no gross total on the bill's last page"
	case f.LinesSum == nil:
		gross.Outcome, gross.Detail = NotChecked, "a line has no amount"
	case *f.LinesSum == f.Gross.Paise:
		gross.Outcome = Pass
	default:
		gross.Outcome, gross.Detail = Fail, fmt.Sprintf("the lines add up to %s, the bill prints %q", FormatPaise(*f.LinesSum), f.Gross.Printed)
	}
	add(gross)
	net := Check{Name: CheckNet, Line: -1}
	switch {
	case f.Gross == nil || f.Net == nil:
		net.Outcome, net.Detail = NotChecked, "no gross or net total"
	default:
		var disc int64
		if f.Discount != nil {
			disc = f.Discount.Paise
		}
		if want := f.Gross.Paise - disc; want == f.Net.Paise {
			net.Outcome = Pass
		} else {
			net.Outcome, net.Detail = Fail, fmt.Sprintf("gross less discount is %s, the bill prints %q", FormatPaise(want), f.Net.Printed)
		}
	}
	add(net)
	return b
}

func firstSet(have, next *string) *string {
	if have != nil {
		return have
	}
	return next
}

// arithmetic checks quantity times unit price against the amount exactly,
// in 128 bits, including a fractional quantity: Units × price must equal
// amount × 10^Scale.
func arithmetic(i int, l ExtractedLine) Check {
	c := Check{Name: CheckArithmetic, Line: i}
	if l.Quantity == nil || l.UnitPrice == nil || l.Amount == nil {
		c.Outcome, c.Detail = NotChecked, "the line doesn't print quantity, unit price and amount"
		return c
	}
	units, price, amount := l.Quantity.Units, l.UnitPrice.Paise, l.Amount.Paise
	if units < 0 || price < 0 || amount < 0 {
		// The parsers never return a negative; this guards the conversions.
		c.Outcome, c.Detail = Fail, "a negative value"
		return c
	}
	lhsHi, lhsLo := bits.Mul64(uint64(units), uint64(price))
	rhsHi, rhsLo := uint64(0), uint64(amount)
	for range l.Quantity.Scale {
		hi, lo := bits.Mul64(rhsLo, 10)
		rhsHi, rhsLo = rhsHi*10+hi, lo
	}
	if lhsHi == rhsHi && lhsLo == rhsLo {
		c.Outcome = Pass
		return c
	}
	c.Outcome, c.Detail = Fail, fmt.Sprintf("%s × %s isn't %s", l.Quantity.Printed, l.UnitPrice.Printed, l.Amount.Printed)
	return c
}

// numberPattern finds runs that may be printed numbers: digits, commas
// and one decimal part. ParseAmount decides which are amounts.
var numberPattern = regexp.MustCompile(`[0-9][0-9,]*(?:\.[0-9]+)?`)

// PageNumbers returns every amount printed in a page's text, in paise: each
// run of digits that ParseAmount reads, with trailing commas dropped.
func PageNumbers(text string) map[int64]bool {
	out := map[int64]bool{}
	for _, m := range numberPattern.FindAllString(text, -1) {
		if p, err := ParseAmount(strings.TrimRight(m, ",")); err == nil {
			out[p] = true
		}
	}
	return out
}
