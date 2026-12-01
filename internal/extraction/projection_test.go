package extraction

import (
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// forbiddenWords are words a field of the classifier's projection may not be
// named for, in its Go name or its JSON name, however deep it sits: money, the
// checks' flags, and where on a document a line was found.
var forbiddenWords = []string{
	"amount", "paise", "price", "payable", "discount", "money", "rupee", "cost",
	"total", "gross", "net", "fee", "rate", "balance", "sum", "bonus",
	"flag", "check", "file", "page", "sha", "hash", "path",
}

var camelBoundary = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// words splits a Go or JSON name (camelCase, snake_case) into lower-case words.
func words(name string) []string {
	name = camelBoundary.ReplaceAllString(name, "${1}_${2}")
	return strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return r == '_' || r == '-' || r == ' ' })
}

// forbiddenFields walks a type and lists every field whose name holds a
// forbidden word, and every floating-point field, which has no place near
// money. It follows pointers, slices, arrays, maps and structs.
func forbiddenFields(t reflect.Type) []string {
	var out []string
	seen := map[reflect.Type]bool{}
	var walk func(t reflect.Type, path string)
	walk = func(t reflect.Type, path string) {
		kind := t.Kind()
		if kind == reflect.Pointer || kind == reflect.Slice || kind == reflect.Array {
			walk(t.Elem(), path)
			return
		}
		if kind == reflect.Map {
			walk(t.Key(), path)
			walk(t.Elem(), path)
			return
		}
		if kind == reflect.Float32 || kind == reflect.Float64 {
			out = append(out, path+": a floating-point field")
			return
		}
		if kind != reflect.Struct {
			return
		}
		if seen[t] {
			return
		}
		seen[t] = true
		for i := range t.NumField() {
			f := t.Field(i)
			names := words(f.Name)
			if tag, _, _ := strings.Cut(f.Tag.Get("json"), ","); tag != "" {
				names = append(names, words(tag)...)
			}
			for _, w := range names {
				// A plural names the same thing: flags, pages, files, amounts.
				if slices.Contains(forbiddenWords, w) || slices.Contains(forbiddenWords, strings.TrimSuffix(w, "s")) {
					out = append(out, path+"."+f.Name+": names "+w)
					break
				}
			}
			walk(f.Type, path+"."+f.Name)
		}
	}
	walk(t, t.Name())
	return out
}

// TestClassifierInputHoldsNoMoneyFlagFileOrPage: the projection's type, to any
// depth, has no field named for money, a flag, a file or a page. The candidate
// types it reuses are walked too.
func TestClassifierInputHoldsNoMoneyFlagFileOrPage(t *testing.T) {
	if got := forbiddenFields(reflect.TypeFor[ClassifierInput]()); len(got) > 0 {
		t.Errorf("the classifier's input has fields it must not: %q", got)
	}
}

// TestForbiddenFieldsNoticesWhatItShould is the negative control: the walk
// sees a bad name at any depth, in either spelling, and a float.
func TestForbiddenFieldsNoticesWhatItShould(t *testing.T) {
	type inner struct {
		AmountPaise int64
	}
	type deep struct {
		Rows []map[string]*inner
	}
	type tagged struct {
		Label string `json:"unit_price_paise"`
	}
	type withFile struct{ FileName string }
	type withFlags struct{ Flags []string }
	type withPage struct{ Page int }
	type withFloat struct{ Share float64 }
	for name, typ := range map[string]reflect.Type{
		"a name, deep":     reflect.TypeFor[deep](),
		"a json tag":       reflect.TypeFor[tagged](),
		"a file":           reflect.TypeFor[withFile](),
		"flags":            reflect.TypeFor[withFlags](),
		"a page":           reflect.TypeFor[withPage](),
		"a float":          reflect.TypeFor[withFloat](),
		"the draft's line": reflect.TypeFor[DraftLine](),
	} {
		if len(forbiddenFields(typ)) == 0 {
			t.Errorf("the walk missed %s", name)
		}
	}
	if got := forbiddenFields(reflect.TypeFor[struct{ Label string }]()); len(got) != 0 {
		t.Errorf("the walk flags a harmless field: %q", got)
	}
}

// TestClassifierInputOfLeavesTheDraftsMoneyFlagsAndPlacesBehind: a draft full
// of sentinel values projects to JSON that holds none of them, and the fields it
// does carry come through.
func TestClassifierInputOfLeavesTheDraftsMoneyFlagsAndPlacesBehind(t *testing.T) {
	str := func(s string) *string { return &s }
	n := func(v int64) *int64 { return &v }
	yes := true
	d := Draft{
		Admission: "2025-09-22", Discharge: "2025-09-24",
		Segments:            []DraftSegment{{From: "2025-09-22", To: "2025-09-24", Kind: rules.SegmentRoom}},
		DifferentialBilling: rules.AnswerYes,
		BillDiscountPaise:   424242424,
		Claim: DraftClaim{
			Diagnosis: &Copied{Text: "Acute appendicitis", Cut: 3},
			Procedure: &Copied{Text: "Laparoscopic appendicectomy"},
			Accident:  &yes,
			Onset:     str("2025-09-20"),
			History:   &Copied{Text: "No prior history"},
		},
		Lines: []DraftLine{{
			Label: "B1-L001", BillType: PageHospitalBill, File: "secret-file-737373.pdf", Page: 77,
			ServiceDate: str("2025-09-23"), Description: Description{Text: "CT Scan Abdomen", Cut: 5},
			Quantity: n(2), UnitPrice: n(515151515), Amount: n(929292929),
			Category: &CategoryCandidate{Category: rules.CategoryDiagnostics, Rule: "annexure"},
			Items:    []ItemCandidate{{ID: "list-ii/27", List: "list-ii", Rule: "exact", Matched: "CT Scan"}},
			Flags:    []string{"check_amount_on_row", "totals_mismatch"},
		}},
		Flags: []string{"no_stay", "part_not_extracted"},
	}
	in := ClassifierInputOf(d)
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	for _, banned := range []string{
		"424242424", "515151515", "929292929", "secret-file-737373", `"page"`,
		"check_amount_on_row", "totals_mismatch", "no_stay", "part_not_extracted",
		"differential", "unit_price", "amount",
	} {
		if strings.Contains(got, banned) {
			t.Errorf("the projection holds %q: %s", banned, got)
		}
	}
	for _, want := range []string{
		"Acute appendicitis", "Laparoscopic appendicectomy", `"accident":true`, "2025-09-20", "No prior history",
		`"kind":"room"`, "B1-L001", "hospital_bill", "CT Scan Abdomen", `"quantity":2`, "list-ii/27",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the projection lacks %q: %s", want, got)
		}
	}
	if in.Lines[0].Items == nil || len(in.Stay) != 1 {
		t.Errorf("projection %+v", in)
	}
	empty, err := json.Marshal(ClassifierInputOf(Draft{}))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"condition":{"diagnosis":null,"procedure":null,"accident":null,"onset":null,"history":null},"stay":[],"lines":[]}`; string(empty) != want {
		t.Errorf("an empty draft projects to %s", empty)
	}
}
