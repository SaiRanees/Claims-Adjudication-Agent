package extraction

import (
	"maps"
	"slices"
	"testing"
)

// dupLine is a draft line for the matcher. An empty date, or a negative
// quantity or amount, is a value that wasn't read.
func dupLine(label, date, description string, quantity, amount int64) DraftLine {
	l := DraftLine{Label: label, Description: Description{Text: description}, Flags: []string{}}
	if date != "" {
		l.ServiceDate = &date
	}
	if quantity >= 0 {
		l.Quantity = &quantity
	}
	if amount >= 0 {
		l.Amount = &amount
	}
	return l
}

func TestFindDuplicates(t *testing.T) {
	const day, next = "2025-03-01", "2025-03-02"
	tests := []struct {
		name  string
		lines []DraftLine
		exact map[string]string
		near  []string
	}{
		{"an exact pair: the later bill's line repeats the earlier",
			[]DraftLine{dupLine("B1-L001", day, "Inj Ceftriaxone 1g", 2, 900), dupLine("B2-L001", day, "Inj Ceftriaxone 1g", 2, 900)},
			map[string]string{"B2-L001": "B1-L001"}, nil},
		{"case and spacing don't tell descriptions apart",
			[]DraftLine{dupLine("B1-L001", day, "Inj  Ceftriaxone 1g", 2, 900), dupLine("B2-L001", day, "INJ CEFTRIAXONE 1G", 2, 900)},
			map[string]string{"B2-L001": "B1-L001"}, nil},
		{"near: the date and amount, another description",
			[]DraftLine{dupLine("B1-L001", day, "Dressing", 1, 500), dupLine("B2-L001", day, "Gauze", 1, 500)},
			nil, []string{"B1-L001", "B2-L001"}},
		{"near: the date and description, another amount",
			[]DraftLine{dupLine("B1-L001", day, "Dressing", 1, 500), dupLine("B2-L001", day, "Dressing", 1, 600)},
			nil, []string{"B1-L001", "B2-L001"}},
		{"near: only the quantity differs",
			[]DraftLine{dupLine("B1-L001", day, "Dressing", 1, 500), dupLine("B2-L001", day, "Dressing", 2, 500)},
			nil, []string{"B1-L001", "B2-L001"}},
		{"near: a quantity that wasn't read is no exact match",
			[]DraftLine{dupLine("B1-L001", day, "Dressing", -1, 500), dupLine("B2-L001", day, "Dressing", -1, 500)},
			nil, []string{"B1-L001", "B2-L001"}},
		{"one bill's own repeat isn't across bills",
			[]DraftLine{dupLine("B1-L001", day, "Dressing", 1, 500), dupLine("B1-L002", day, "Dressing", 1, 500)},
			nil, nil},
		{"another day",
			[]DraftLine{dupLine("B1-L001", day, "Dressing", 1, 500), dupLine("B2-L001", next, "Dressing", 1, 500)},
			nil, nil},
		{"an undated line matches nothing",
			[]DraftLine{dupLine("B1-L001", "", "Dressing", 1, 500), dupLine("B2-L001", "", "Dressing", 1, 500)},
			nil, nil},
		{"amounts that weren't read don't match each other",
			[]DraftLine{dupLine("B1-L001", day, "Dressing", 1, -1), dupLine("B2-L001", day, "Gauze", 1, -1)},
			nil, nil},
		{"printed twice on the later bill: one repeat, and the other only near",
			[]DraftLine{dupLine("B1-L001", day, "Dressing", 1, 500),
				dupLine("B2-L001", day, "Dressing", 1, 500), dupLine("B2-L002", day, "Dressing", 1, 500)},
			map[string]string{"B2-L001": "B1-L001"}, []string{"B1-L001", "B2-L002"}},
		{"on three bills, each later one repeats the first",
			[]DraftLine{dupLine("B1-L001", day, "Dressing", 1, 500),
				dupLine("B2-L001", day, "Dressing", 1, 500), dupLine("B3-L001", day, "Dressing", 1, 500)},
			map[string]string{"B2-L001": "B1-L001", "B3-L001": "B1-L001"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := FindDuplicates(tt.lines)
			if !maps.Equal(got.Exact, tt.exact) || !slices.Equal(got.Near, tt.near) {
				t.Errorf("exact %v, near %v; want %v and %v", got.Exact, got.Near, tt.exact, tt.near)
			}
		})
	}
}

// TestMarkDuplicates: the draft's lines carry what was found, with their flags
// still sorted, and a line that repeats nothing is as it was.
func TestMarkDuplicates(t *testing.T) {
	lines := []DraftLine{
		dupLine("B1-L001", "2025-03-01", "Dressing", 1, 500),
		dupLine("B1-L002", "2025-03-01", "Gloves", 1, 100),
		dupLine("B2-L001", "2025-03-01", "Dressing", 1, 500),
		dupLine("B2-L002", "2025-03-01", "Cotton", 1, 100),
	}
	lines[3].Flags = []string{"ungrounded"}
	markDuplicates(lines)
	want := []struct {
		of    string
		flags []string
	}{
		{"", []string{}},
		{"", []string{FlagPossibleDuplicate}},
		{"B1-L001", []string{FlagDuplicateLine}},
		{"", []string{FlagPossibleDuplicate, "ungrounded"}},
	}
	for i, w := range want {
		if lines[i].DuplicateOf != w.of || !slices.Equal(lines[i].Flags, w.flags) {
			t.Errorf("%s: duplicate of %q with %v, want %q with %v", lines[i].Label, lines[i].DuplicateOf, lines[i].Flags, w.of, w.flags)
		}
	}
}

func TestSamePatient(t *testing.T) {
	tests := []struct {
		printed, member string
		same            bool
	}{
		{"Asha Menon", "Asha Menon", true},
		{"  ASHA   MENON ", "Asha Menon", true},
		{"Mrs. Asha Menon", "Asha Menon", true},
		{"Smt.Asha Menon", "Asha Menon", true},
		{"Asha Menon", "Ms Asha Menon", true},
		{"R.K. Nair", "R K Nair", true},
		{"Asha Menon", "Asha Nair", false},
		{"Asha", "Asha Menon", false},
		{"Menon Asha", "Asha Menon", false},
		{"Mr Ravi Menon", "Asha Menon", false},
		// A name that is only a title is still a name.
		{"Baby", "Kumari", false},
	}
	for _, tt := range tests {
		if got := SamePatient(tt.printed, tt.member); got != tt.same {
			t.Errorf("SamePatient(%q, %q) = %v", tt.printed, tt.member, got)
		}
	}
}

// TestNormalizePatientMismatch: only a name the summary printed, that isn't
// the member's, flags the draft.
func TestNormalizePatientMismatch(t *testing.T) {
	named := func(s string) *Copied { return &Copied{Text: s} }
	tests := []struct {
		name    string
		member  string
		summary bool
		patient *Copied
		want    bool
	}{
		{"the member", "Asha Menon", true, named("Mrs. Asha Menon"), false},
		{"someone else", "Asha Menon", true, named("Ravi Kumar"), true},
		{"the summary names nobody", "Asha Menon", true, nil, false},
		{"no summary", "Asha Menon", false, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := NormalizeInput{Claim: ClaimInput{MemberName: tt.member}}
			if tt.summary {
				in.Facts = []ExtractedFacts{{Patient: tt.patient}}
			}
			if got := slices.Contains(Normalize(in).Flags, FlagPatientMismatch); got != tt.want {
				t.Errorf("patient_mismatch %v, want %v", got, tt.want)
			}
		})
	}
}
