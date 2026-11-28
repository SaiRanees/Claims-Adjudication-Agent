package extraction

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

func TestParseAmount(t *testing.T) {
	tests := []struct {
		in   string
		want int64
		bad  bool
	}{
		{in: "₹1,23,456.00", want: 12345600},
		{in: "Rs. 123,456/-", want: 12345600},
		{in: "INR 123456/-", want: 12345600},
		{in: "123456.00", want: 12345600},
		{in: "rs 4500", want: 450000},
		{in: "₹ 45.5", want: 4550},
		{in: "0.50", want: 50},
		{in: "0", want: 0},
		{in: "12,34,56,789.05", want: 123456789_05},
		{in: "1,234,567,890.99", want: 1234567890_99},
		{in: "  999  ", want: 99900},
		{in: "92233720368547758.07", want: math.MaxInt64},
		{in: "92,23,37,20,36,85,47,758.07", want: math.MaxInt64},
		{in: "92233720368547758.08", bad: true}, // one paisa over
		{in: "922337203685477580.00", bad: true},
		{in: "", bad: true},
		{in: "₹", bad: true},
		{in: "-100.00", bad: true},
		{in: "₹-100.00", bad: true},
		{in: "(100.00)", bad: true},
		{in: "100.005", bad: true},
		{in: "100.", bad: true},
		{in: ".50", bad: true},
		{in: "1,2345", bad: true},
		{in: "12,345,67", bad: true},
		{in: "1,23,456,789", bad: true},
		{in: "123,45,678", bad: true},
		{in: "1,,234", bad: true},
		{in: "1 234", bad: true},
		{in: "12a", bad: true},
		{in: "1e5", bad: true},
		{in: "١٢٣", bad: true}, // digits, but not ASCII ones
	}
	for _, tt := range tests {
		got, err := ParseAmount(tt.in)
		switch {
		case tt.bad && err == nil:
			t.Errorf("ParseAmount(%q) = %d, want an error", tt.in, got)
		case tt.bad && !errors.Is(err, ErrUnparseable):
			t.Errorf("ParseAmount(%q): %v doesn't wrap ErrUnparseable", tt.in, err)
		case !tt.bad && err != nil:
			t.Errorf("ParseAmount(%q): %v", tt.in, err)
		case !tt.bad && got != tt.want:
			t.Errorf("ParseAmount(%q) = %d, want %d", tt.in, got, tt.want)
		}
	}
}

// FuzzParseAmount checks that an accepted amount is non-negative and reads
// back from its plain form, and that every amount the generator prints, in
// either grouping and with each mark, reads back as its paise.
func FuzzParseAmount(f *testing.F) {
	for _, s := range []string{"₹1,23,456.00", "Rs. 123,456/-", "0.5", "92233720368547758.07", "92233720368547758.08", "-1", ""} {
		f.Add(s, int64(0))
	}
	f.Add("", int64(math.MaxInt64))
	f.Add("", int64(12345600))
	f.Fuzz(func(t *testing.T, s string, p int64) {
		if v, err := ParseAmount(s); err == nil {
			if v < 0 {
				t.Fatalf("ParseAmount(%q) = %d", s, v)
			}
			if back, err := ParseAmount(FormatPaise(v)); err != nil || back != v {
				t.Fatalf("ParseAmount(%q) = %d, but %q reads %d, %v", s, v, FormatPaise(v), back, err)
			}
		}
		if p < 0 {
			p = -(p + 1)
		}
		for _, g := range []datagen.Grouping{datagen.GroupIndian, datagen.GroupWestern} {
			for _, mark := range []string{"", "₹", "Rs. ", "INR "} {
				printed := mark + datagen.FormatAmount(p, g)
				if v, err := ParseAmount(printed); err != nil || v != p {
					t.Fatalf("ParseAmount(%q) = %d, %v, want %d", printed, v, err, p)
				}
				if v, err := ParseAmount(printed + "/-"); err != nil || v != p {
					t.Fatalf("ParseAmount(%q/-) = %d, %v, want %d", printed, v, err, p)
				}
			}
		}
	})
}

func TestParseQuantity(t *testing.T) {
	tests := []struct {
		in    string
		whole int64
		frac  bool
		bad   bool
	}{
		{in: "2", whole: 2},
		{in: " 12 ", whole: 12},
		{in: "2.00", whole: 2},
		{in: "1,000", whole: 1000},
		{in: "0.5", frac: true},
		{in: "1.250", frac: true},
		{in: "9223372036854775807", whole: math.MaxInt64},
		{in: "9223372036854775808", bad: true},
		{in: "1.2345", bad: true},
		{in: "-1", bad: true},
		{in: "", bad: true},
		{in: "2 Nos", bad: true},
		{in: "½", bad: true},
	}
	for _, tt := range tests {
		q, err := ParseQuantity(tt.in)
		if tt.bad {
			if err == nil {
				t.Errorf("ParseQuantity(%q) = %+v, want an error", tt.in, q)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseQuantity(%q): %v", tt.in, err)
			continue
		}
		w, whole := q.Whole()
		switch {
		case tt.frac && whole:
			t.Errorf("ParseQuantity(%q) is whole, want a fraction", tt.in)
		case !tt.frac && (!whole || w != tt.whole):
			t.Errorf("ParseQuantity(%q) = %d (whole %v), want %d", tt.in, w, whole, tt.whole)
		}
		if q.Printed != tt.in {
			t.Errorf("ParseQuantity(%q) keeps %q as printed", tt.in, q.Printed)
		}
	}
}

func mustDate(t testing.TB, s string) rules.Date {
	t.Helper()
	d, err := rules.ParseDate(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestParseDate(t *testing.T) {
	adm := mustDate(t, "2025-09-20")
	newYear := mustDate(t, "2025-12-30")
	none := rules.Date{}
	tests := []struct {
		in        string
		admission *rules.Date // nil: adm
		want      string
		bad       bool
	}{
		{in: "22/09/2025", want: "2025-09-22"},
		{in: "22-09-2025", want: "2025-09-22"},
		{in: "22.09.2025", want: "2025-09-22"},
		{in: "2/9/2025", want: "2025-09-02"},
		{in: "22-Sep-2025", want: "2025-09-22"},
		{in: "22 sep 2025", want: "2025-09-22"},
		{in: "22 September 2025", want: "2025-09-22"},
		{in: "22-Sept-2025", want: "2025-09-22"},
		{in: "22.09.25", want: "2025-09-22"},
		{in: "22-Sep-25", want: "2025-09-22"},
		{in: "02/01/26", admission: &newYear, want: "2026-01-02"},
		{in: "20/09/24", want: "2024-09-20"},          // exactly a year before
		{in: "19/09/24", bad: true},                   // a day more than a year before
		{in: "20/09/26", want: "2026-09-20"},          // exactly a year after
		{in: "22/09/25", admission: &none, bad: true}, // no admission to anchor it
		{in: "22/09/2025", admission: &none, want: "2025-09-22"},
		{in: "1999-09-22", bad: true}, // year first
		{in: "09/22/2025", bad: true}, // month first
		{in: "31/02/2025", bad: true},
		{in: "22/13/2025", bad: true},
		{in: "22/00/2025", bad: true},
		{in: "22/09/025", bad: true},
		{in: "22/09/20255", bad: true},
		{in: "22-Foo-2025", bad: true},
		{in: "22/09", bad: true},
		{in: "", bad: true},
		{in: "00/09/2025", bad: true},
	}
	for _, tt := range tests {
		a := adm
		if tt.admission != nil {
			a = *tt.admission
		}
		got, err := ParseDate(tt.in, a)
		switch {
		case tt.bad && err == nil:
			t.Errorf("ParseDate(%q) = %s, want an error", tt.in, got)
		case !tt.bad && err != nil:
			t.Errorf("ParseDate(%q): %v", tt.in, err)
		case !tt.bad && got.String() != tt.want:
			t.Errorf("ParseDate(%q) = %s, want %s", tt.in, got, tt.want)
		}
	}
}

// FuzzParseDate checks that a date the generator prints, in either style
// and with its year cut to two digits, reads back as itself, and that any
// accepted date with a two-digit year lies within a year of the admission.
func FuzzParseDate(f *testing.F) {
	f.Add(2025, 9, 22, 0, "22/09/25")
	f.Add(1, 1, 1, 400, "01-Jan-01")
	f.Add(9999, 12, 31, -400, "31.12.99")
	f.Add(2000, 2, 29, 366, "29/02/00")
	f.Fuzz(func(t *testing.T, y, m, d, offset int, s string) {
		adm, err := rules.NewDate(y, time.Month(m), d)
		if err != nil {
			return
		}
		if got, err := ParseDate(s, adm); err == nil {
			yf := s[strings.LastIndexAny(s, "/-. ,")+1:]
			if len(yf) == 2 {
				lo, _ := adm.AddMonths(-12)
				hi, _ := adm.AddMonths(12)
				if got.Before(lo) || got.After(hi) {
					t.Fatalf("ParseDate(%q, %s) = %s, more than a year away", s, adm, got)
				}
			}
		}
		date, err := adm.AddDays(offset % 366)
		if err != nil {
			return
		}
		for _, style := range []datagen.DateStyle{datagen.DateSlashes, datagen.DateMonthName} {
			printed := datagen.FormatDate(date, style)
			if got, err := ParseDate(printed, adm); err != nil || got != date {
				t.Fatalf("ParseDate(%q) = %s, %v, want %s", printed, got, err, date)
			}
			short := printed[:len(printed)-4] + printed[len(printed)-2:]
			lo, err1 := adm.AddMonths(-12)
			hi, err2 := adm.AddMonths(12)
			if err1 != nil || err2 != nil || date.Before(lo) || date.After(hi) {
				continue
			}
			if got, err := ParseDate(short, adm); err != nil || got != date {
				t.Fatalf("ParseDate(%q, %s) = %s, %v, want %s", short, adm, got, err, date)
			}
		}
	})
}

func TestNormalizeDescription(t *testing.T) {
	long := strings.Repeat("é", 250)
	tests := []struct {
		in, want string
		cut      int
	}{
		{in: "Room Rent - General Ward", want: "Room Rent - General Ward"},
		{in: "  Consultation\tFee\n", want: "Consultation Fee"},
		{in: "CT\x00 Scan\x1b", want: "CT Scan"},
		{in: "Café", want: "Café"}, // NFD to NFC
		{in: "bad \xff byte", want: "bad � byte"},
		{in: long, want: strings.Repeat("é", 200), cut: 50},
	}
	for _, tt := range tests {
		got := NormalizeDescription(tt.in)
		if got.Text != tt.want || got.Cut != tt.cut {
			t.Errorf("NormalizeDescription(%q) = %q cut %d, want %q cut %d", tt.in, got.Text, got.Cut, tt.want, tt.cut)
		}
		if !utf8.ValidString(got.Text) {
			t.Errorf("NormalizeDescription(%q) isn't valid UTF-8", tt.in)
		}
	}
}

func TestFormatPaise(t *testing.T) {
	for p, want := range map[int64]string{
		0: "0.00", 5: "0.05", 12345600: "123456.00", math.MaxInt64: "92233720368547758.07",
		-150: "-1.50", math.MinInt64: "-92233720368547758.08",
	} {
		if got := FormatPaise(p); got != want {
			t.Errorf("FormatPaise(%d) = %s, want %s", p, got, want)
		}
	}
	if s := strconv.FormatInt(math.MaxInt64, 10); s != "9223372036854775807" {
		t.Fatal(s)
	}
}
