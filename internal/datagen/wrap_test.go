package datagen

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

// wrapSpec is the example spec with its pharmacy line and its surgeon line
// printed over two rows: "Inj. Ceftriaxone 1 g" breaks just before the number
// that is part of its description.
func wrapSpec(t *testing.T) Spec {
	t.Helper()
	src := exampleSource(t)
	for _, r := range [][2]string{
		{"description: Inj. Ceftriaxone 1 g}", "description: Inj. Ceftriaxone 1 g, wrap_after: 2}"},
		{"description: Surgeon and Anaesthetist Fees}", "description: Surgeon and Anaesthetist Fees, wrap_after: 3}"},
	} {
		if !strings.Contains(src, r[0]) {
			t.Fatalf("the example spec no longer has %q", r[0])
		}
		src = strings.Replace(src, r[0], r[1], 1)
	}
	s, err := ParseSpec("example", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestWrappedLinesRenderOverTwoRows(t *testing.T) {
	p, err := Render(wrapSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]TruthLine{}
	for _, b := range p.Truth.Bills {
		for _, l := range b.Lines {
			byID[l.Line] = l
		}
	}
	if got, want := byID["L06"].DescriptionRows, []string{"Inj. Ceftriaxone", "1 g"}; !slices.Equal(got, want) {
		t.Errorf("L06 rows %q, want %q", got, want)
	}
	if got, want := byID["L03"].DescriptionRows, []string{"Surgeon and Anaesthetist", "Fees"}; !slices.Equal(got, want) {
		t.Errorf("L03 rows %q, want %q", got, want)
	}
	if l := byID["L06"]; l.Description != "Inj. Ceftriaxone 1 g" {
		t.Errorf("the truth's description is %q; the rows are how it is printed, not what it is", l.Description)
	}
	if len(byID["L01"].DescriptionRows) != 0 {
		t.Errorf("an unwrapped line has rows %q", byID["L01"].DescriptionRows)
	}
	if err := SelfCheck(t.Context(), newTestPDFium(t), p); err != nil {
		t.Fatal(err)
	}
}

// TestWrappedRestHasARowOfItsOwn: the second row holds only the description's
// rest, directly under its line, and the next line's cells are not on it.
// Otherwise a row-grounding check that lets an amount sit on either of a
// wrapped description's two rows would let it sit on another line's row.
func TestWrappedRestHasARowOfItsOwn(t *testing.T) {
	// L02 wraps and L03 follows it on the same page.
	src := strings.Replace(exampleSource(t), "description: Nursing Charges}", "description: Nursing Charges, wrap_after: 1}", 1)
	s, err := ParseSpec("example", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	pages, err := newTestPDFium(t).PageTexts(t.Context(), p.Files[0].Data)
	if err != nil {
		t.Fatal(err)
	}
	lines := splitLines(pages[0])
	at := slices.IndexFunc(lines, func(s string) bool { return strings.TrimSpace(s) == "Charges" })
	if at < 1 || at+1 >= len(lines) {
		t.Fatalf("no line of its own for the rest of L02's description in %q", lines)
	}
	if !strings.Contains(lines[at-1], "Nursing") || !strings.Contains(lines[at-1], "2,400.00") {
		t.Errorf("the line above the rest is %q, want L02's row with its numbers", lines[at-1])
	}
	if !strings.Contains(lines[at+1], "Surgeon and Anaesthetist Fees") || !strings.Contains(lines[at+1], "1,23,456.00") {
		t.Errorf("the line below the rest is %q, want L03's row", lines[at+1])
	}
}

func TestWrapAfterIsChecked(t *testing.T) {
	tests := []struct {
		name string
		from string
		to   string
		want string
	}{
		{"a wrap after every word", "description: Nursing Charges}", "description: Nursing Charges, wrap_after: 2}", "wrap_after 2"},
		{"a negative wrap", "description: Nursing Charges}", "description: Nursing Charges, wrap_after: -1}", "wrap_after -1"},
		{"a description with two spaces", "description: Nursing Charges}", `description: "Nursing  Charges", wrap_after: 1}`, "single-spaced"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseSpec("example", []byte(strings.Replace(exampleSource(t), tt.from, tt.to, 1)))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, want an error containing %q", err, tt.want)
			}
		})
	}
	t.Run("a spec that wraps nothing is as it was", func(t *testing.T) {
		if _, err := ParseSpec("example", []byte(exampleSource(t))); err != nil {
			t.Fatal(err)
		}
	})
}

func TestSplitDescription(t *testing.T) {
	tests := []struct {
		in          string
		n           int
		first, rest string
		ok          bool
	}{
		{"Inj. Ceftriaxone 1 g", 2, "Inj. Ceftriaxone", "1 g", true},
		{"a b c", 1, "a", "b c", true},
		{"a b", 0, "", "", false},
		{"a b", 2, "", "", false},
		{"single", 1, "", "", false},
		{"a  b c", 1, "", "", false},
		{" a b", 1, "", "", false},
	}
	for _, tt := range tests {
		first, rest, ok := SplitDescription(tt.in, tt.n)
		if first != tt.first || rest != tt.rest || ok != tt.ok {
			t.Errorf("SplitDescription(%q, %d) = %q, %q, %v; want %q, %q, %v", tt.in, tt.n, first, rest, ok, tt.first, tt.rest, tt.ok)
		}
	}
}

// TestAWrappedPartThatDoesNotFitStillFails: a part that doesn't fit its column
// is the same error as before, so wrapping isn't a way to print anything.
func TestAWrappedPartThatDoesNotFitStillFails(t *testing.T) {
	src := strings.Replace(exampleSource(t), "description: Nursing Charges}",
		"description: Nursing Charges for the general ward including the night shift and the weekend, wrap_after: 1}", 1)
	s, err := ParseSpec("example", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Render(s); !errors.Is(err, errTooWide) {
		t.Errorf("got %v, want errTooWide for the second row", err)
	}
}

func TestWrappedSelfCheckNotices(t *testing.T) {
	p, err := Render(wrapSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	pdfium := newTestPDFium(t)
	hospital := p.Files[0].Data
	tests := []struct {
		name string
		edit func(pages []string)
		want string
	}{
		{"the rest missing", func(pg []string) { pg[0] = strings.Replace(pg[0], "Fees", "", 1) }, "line L03"},
		{"the rest sharing its line with other text", func(pg []string) {
			pg[0] = strings.Replace(pg[0], "Fees", "Fees 99.00", 1)
		}, "line L03"},
		{"the rest elsewhere on the page, not under its row", func(pg []string) {
			pg[0] = "Fees\n" + strings.Replace(pg[0], "Fees", "", 1)
		}, "line L03"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rd := editedReader{PageReader: pdfium, file: hospital, edit: tt.edit}
			err := SelfCheck(t.Context(), rd, p)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

func TestCheckTruthNoticesBadDescriptionRows(t *testing.T) {
	for name, rows := range map[string][]string{
		"rows that don't join to the description": {"Surgeon", "Fees"},
		"one row":      {"Surgeon and Anaesthetist Fees"},
		"an empty row": {"Surgeon and Anaesthetist Fees", ""},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := Render(exampleSpec(t))
			if err != nil {
				t.Fatal(err)
			}
			p.Truth.Bills[0].Lines[2].DescriptionRows = rows
			err = CheckTruth(p)
			if err == nil || !strings.Contains(err.Error(), "description rows") {
				t.Errorf("got %v, want a description-rows error", err)
			}
		})
	}
}

// TestAPacketThatWrapsNothingHasNoDescriptionRows: the field vanishes from the
// truth when unused, which is why no existing truth.json moved.
func TestAPacketThatWrapsNothingHasNoDescriptionRows(t *testing.T) {
	p, err := Render(exampleSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	b, err := TruthJSON(p.Truth)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "description_rows") {
		t.Error("the truth of an unwrapped packet mentions description_rows")
	}
	if !json.Valid(b) {
		t.Error("the truth isn't JSON")
	}
}
