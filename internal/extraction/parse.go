package extraction

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// The parsers turn what a bill prints into values, as ADR 0015 sets out:
// the model copies, code converts. They are pure, and a value they can't
// read is an error that names the printed text, never a guess.

// ErrUnparseable is wrapped by every parse failure.
var ErrUnparseable = errors.New("extraction: can't read the printed value")

func unparseable(kind, s, why string) error {
	return fmt.Errorf("%w: %s %q: %s", ErrUnparseable, kind, s, why)
}

// currencyMarks are the marks an amount may start with, longest first so
// "Rs." is tried before "Rs". They match without regard to case.
var currencyMarks = []string{"₹", "inr", "rs.", "rs"}

// ParseAmount reads a printed amount into paise. It accepts ₹, Rs., Rs or
// INR before the figure, a trailing /-, white space between mark and
// figure, Indian (1,23,456.00) or Western (123,456.00) grouping, and up to
// two decimals. A negative, an amount with three or more decimals, a
// grouping that is neither Indian nor Western, and one beyond int64 paise
// are errors.
func ParseAmount(s string) (int64, error) {
	body := strings.TrimSpace(s)
	lower := strings.ToLower(body)
	for _, m := range currencyMarks {
		if strings.HasPrefix(lower, m) {
			body = strings.TrimSpace(body[len(m):])
			break
		}
	}
	body = strings.TrimSpace(strings.TrimSuffix(body, "/-"))
	if body == "" {
		return 0, unparseable("amount", s, "no figure")
	}
	if body[0] == '-' || body[0] == '(' {
		return 0, unparseable("amount", s, "negative")
	}
	intPart, frac, hasPoint := strings.Cut(body, ".")
	if hasPoint && (len(frac) == 0 || len(frac) > 2) {
		return 0, unparseable("amount", s, "an amount has one or two decimals")
	}
	digits, err := ungroup(intPart)
	if err != nil {
		return 0, unparseable("amount", s, err.Error())
	}
	for _, r := range frac {
		if r < '0' || r > '9' {
			return 0, unparseable("amount", s, "a decimal that isn't a digit")
		}
	}
	switch len(frac) {
	case 0:
		frac = "00"
	case 1:
		frac += "0"
	}
	p, ok := decimalValue(digits + frac)
	if !ok {
		return 0, unparseable("amount", s, "beyond int64 paise")
	}
	return p, nil
}

// ungroup checks a whole number's digit grouping and returns its digits.
// With no commas any run of digits is accepted. With commas the last group
// has three digits and the others either all three (Western) or all two
// (Indian); the first has one to three digits, or one or two under Indian
// grouping with groups of two after it.
func ungroup(s string) (string, error) {
	if s == "" {
		return "", errors.New("no digits")
	}
	groups := strings.Split(s, ",")
	for _, g := range groups {
		if g == "" {
			return "", errors.New("an empty digit group")
		}
		for _, r := range g {
			if r < '0' || r > '9' {
				return "", fmt.Errorf("%q isn't a digit", r)
			}
		}
	}
	if len(groups) > 1 {
		first, mid, last := groups[0], groups[1:len(groups)-1], groups[len(groups)-1]
		western, indian := len(first) <= 3, len(first) <= 3
		if len(mid) > 0 {
			indian = len(first) <= 2
		}
		for _, g := range mid {
			western = western && len(g) == 3
			indian = indian && len(g) == 2
		}
		if len(last) != 3 || (!western && !indian) {
			return "", errors.New("the digit grouping is neither Indian nor Western")
		}
	}
	return strings.Join(groups, ""), nil
}

// decimalValue reads a string of ASCII digits as an int64, failing on
// overflow.
func decimalValue(digits string) (int64, bool) {
	var v int64
	for _, r := range digits {
		d := int64(r - '0')
		if v > (math.MaxInt64-d)/10 {
			return 0, false
		}
		v = v*10 + d
	}
	return v, true
}

// Quantity is a printed quantity. Whole quantities are what the engine
// takes; a fractional one is kept as printed, exactly as Units over
// 10^Scale, and flagged, never rounded (ADR 0015).
type Quantity struct {
	Printed string `json:"printed"`
	Units   int64  `json:"units"`
	Scale   int    `json:"scale"`
}

// Whole reports whether the quantity is a whole number, such as 2 or 2.00,
// and returns it.
func (q Quantity) Whole() (int64, bool) {
	v := q.Units
	for range q.Scale {
		if v%10 != 0 {
			return 0, false
		}
		v /= 10
	}
	return v, true
}

// maxQuantityScale bounds a quantity's decimals.
const maxQuantityScale = 3

// ParseQuantity reads a printed quantity: digits, grouped or not, with up
// to three decimals. A negative or unreadable quantity is an error.
func ParseQuantity(s string) (Quantity, error) {
	body := strings.TrimSpace(s)
	if body == "" {
		return Quantity{}, unparseable("quantity", s, "no figure")
	}
	if body[0] == '-' {
		return Quantity{}, unparseable("quantity", s, "negative")
	}
	intPart, frac, hasPoint := strings.Cut(body, ".")
	if hasPoint && (len(frac) == 0 || len(frac) > maxQuantityScale) {
		return Quantity{}, unparseable("quantity", s, "a quantity has at most three decimals")
	}
	digits, err := ungroup(intPart)
	if err != nil {
		return Quantity{}, unparseable("quantity", s, err.Error())
	}
	for _, r := range frac {
		if r < '0' || r > '9' {
			return Quantity{}, unparseable("quantity", s, "a decimal that isn't a digit")
		}
	}
	v, ok := decimalValue(digits + frac)
	if !ok {
		return Quantity{}, unparseable("quantity", s, "beyond int64")
	}
	return Quantity{Printed: s, Units: v, Scale: len(frac)}, nil
}

// months are the month names a date may print, matched without regard to
// case by their first three letters, in full, or as "Sept".
var months = func() map[string]time.Month {
	m := map[string]time.Month{"sept": time.September}
	for mo := time.January; mo <= time.December; mo++ {
		name := strings.ToLower(mo.String())
		m[name[:3]] = mo
		m[name] = mo
	}
	return m
}()

// ParseDate reads a printed date, day first: 22/09/2025, 22-09-2025,
// 22.09.2025, 22-Sep-2025, 22 Sep 2025 or 22 September 2025, each with a
// four- or two-digit year. A two-digit year takes the century that puts the
// date within a year of the admission, and is an error when none does.
func ParseDate(s string, admission rules.Date) (rules.Date, error) {
	fields := strings.FieldsFunc(strings.TrimSpace(s), func(r rune) bool {
		return r == '/' || r == '-' || r == '.' || r == ' ' || r == ','
	})
	if len(fields) != 3 {
		return rules.Date{}, unparseable("date", s, "want day, month and year")
	}
	day, ok := smallNumber(fields[0], 2)
	if !ok {
		return rules.Date{}, unparseable("date", s, "the day isn't one or two digits")
	}
	var month time.Month
	if m, ok := smallNumber(fields[1], 2); ok {
		month = time.Month(m)
	} else if m, ok := months[strings.ToLower(fields[1])]; ok {
		month = m
	} else {
		return rules.Date{}, unparseable("date", s, "the month is neither a number nor a month's name")
	}
	if month < time.January || month > time.December {
		return rules.Date{}, unparseable("date", s, "no such month")
	}
	yf := fields[2]
	year, ok := smallNumber(yf, 4)
	if !ok || (len(yf) != 2 && len(yf) != 4) {
		return rules.Date{}, unparseable("date", s, "the year isn't two or four digits")
	}
	if len(yf) == 4 {
		d, err := rules.NewDate(year, month, day)
		if err != nil {
			return rules.Date{}, unparseable("date", s, "no such day")
		}
		return d, nil
	}
	if admission.IsZero() {
		return rules.Date{}, unparseable("date", s, "a two-digit year needs the admission date")
	}
	lo, err1 := admission.AddMonths(-12)
	hi, err2 := admission.AddMonths(12)
	if err1 != nil || err2 != nil {
		return rules.Date{}, unparseable("date", s, "the admission is too near the calendar's ends")
	}
	century := admission.Year() / 100 * 100
	for _, c := range []int{century - 100, century, century + 100} {
		d, err := rules.NewDate(c+year, month, day)
		if err != nil {
			continue
		}
		if !d.Before(lo) && !d.After(hi) {
			return d, nil
		}
	}
	return rules.Date{}, unparseable("date", s, "a two-digit year more than a year from the admission")
}

// smallNumber reads one to n ASCII digits.
func smallNumber(s string, n int) (int, bool) {
	if s == "" || len(s) > n {
		return 0, false
	}
	v := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		v = v*10 + int(r-'0')
	}
	return v, true
}

// MaxDescription caps a line's description, in characters.
const MaxDescription = 200

// Description is a line's description after normalizing.
type Description struct {
	Text string `json:"text"`
	// Cut is how many characters were cut beyond MaxDescription, or 0.
	Cut int `json:"cut,omitempty"`
}

// NormalizeDescription NFC-normalizes a description, turns tabs and line
// breaks into spaces, strips every other control character and the white
// space at either end, and caps it at MaxDescription characters, recording
// the cut.
func NormalizeDescription(s string) Description {
	s = norm.NFC.String(strings.ToValidUTF8(s, "�"))
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f':
			b.WriteByte(' ')
		case unicode.IsControl(r):
		default:
			b.WriteRune(r)
		}
	}
	text := strings.TrimSpace(b.String())
	n := utf8.RuneCountInString(text)
	if n <= MaxDescription {
		return Description{Text: text}
	}
	return Description{Text: string([]rune(text)[:MaxDescription]), Cut: n - MaxDescription}
}

// FormatPaise prints paise as rupees with two decimals and no grouping or
// mark: the one way code names a figure back to the model, in a totals
// re-extraction.
func FormatPaise(p int64) string {
	// Divide before negating, so even MinInt64 is exact.
	sign, rupees, paise := "", p/100, p%100
	if p < 0 {
		sign, rupees, paise = "-", -rupees, -paise
	}
	return fmt.Sprintf("%s%d.%02d", sign, rupees, paise)
}
