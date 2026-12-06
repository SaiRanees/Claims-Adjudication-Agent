package rulepacks_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

func TestGoDigitClaimDocuments(t *testing.T) {
	d, err := rulepacks.DocumentsFor(goDigitUIN)
	if err != nil {
		t.Fatal(err)
	}
	l, ok := d.List("claim-documents")
	if !ok {
		t.Fatal("no claim-documents list")
	}
	if l.Clause != "28.2(b)" || l.HeadingPage != 18 || len(l.Items) != 14 || len(l.Notes) != 3 {
		t.Errorf("list = clause %s, heading page %d, %d items, %d notes", l.Clause, l.HeadingPage, len(l.Items), len(l.Notes))
	}
	want := map[int][]string{
		1:  {"claim_form"},
		2:  {"photo_id"},
		3:  {"admission_advice", "prescription"},
		4:  {"hospital_bill", "pharmacy_bill"},
		5:  {"payment_receipt"},
		6:  {"discharge_summary"},
		7:  {"investigation_report"},
		8:  {"ot_notes"},
		9:  {"implant_invoice"},
		10: nil,
		11: {"bank_details"},
		12: {"kyc"},
		13: nil,
		14: nil,
	}
	for _, it := range l.Items {
		if it.Page != 18 {
			t.Errorf("%s is on page %d", it.ID(), it.Page)
		}
		if !slices.Equal(it.PageTypes, want[it.Number]) {
			t.Errorf("%s (%s) maps to %v, want %v", it.ID(), it.Numeral, it.PageTypes, want[it.Number])
		}
	}
	if got := l.Items[9].Conditions; !slices.Equal(got, []string{"if carried out", "if registered, wherever applicable"}) {
		t.Errorf("item x conditions = %q", got)
	}
}

func TestParseDocumentsRejects(t *testing.T) {
	src, err := rulepacks.Source("arogya-sanjeevani/godigit-2024-documents.yaml")
	if err != nil {
		t.Fatal(err)
	}
	good := string(src)
	tests := []struct {
		name string
		edit func(string) string
		is   error
	}{
		{"an unknown field", func(s string) string {
			return strings.Replace(s, "        checkable: true\n", "        checkable: true\n        extra: 1\n", 1)
		}, rulepacks.ErrListsUnknownField},
		{"a gap in the numbers", func(s string) string {
			return strings.Replace(s, "      - number: 2\n", "      - number: 3\n", 1)
		}, rulepacks.ErrListsNumbering},
		{"checkable with no page types", func(s string) string {
			return strings.Replace(s, "page_types: [claim_form]", "page_types: []", 1)
		}, rulepacks.ErrListsBadValue},
		{"page types on an uncheckable item", func(s string) string {
			return strings.Replace(s, "        page_types: []\n        checkable: false", "        page_types: [other]\n        checkable: false", 1)
		}, rulepacks.ErrListsBadValue},
		{"a repeated page type", func(s string) string {
			return strings.Replace(s, "[admission_advice, prescription]", "[prescription, prescription]", 1)
		}, rulepacks.ErrListsDuplicate},
		{"a missing mapping", func(s string) string {
			return strings.Replace(s, "        mapping: 'payment_receipt is a receipt acknowledging money paid.'\n", "", 1)
		}, rulepacks.ErrListsMissingField},
		{"a repeated name", func(s string) string {
			return strings.Replace(s, "name: 'Payment receipts'", "name: 'Duly Completed claim form'", 1)
		}, rulepacks.ErrListsDuplicate},
		{"a name that isn't folded", func(s string) string {
			return strings.Replace(s, "name: 'Payment receipts'", "name: 'Payment  receipts'", 1)
		}, rulepacks.ErrListsBadValue},
		{"a page past the wording's last", func(s string) string {
			return strings.Replace(s, "name: 'Payment receipts'\n        page: 18", "name: 'Payment receipts'\n        page: 26", 1)
		}, rulepacks.ErrListsBadValue},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			edited := tt.edit(good)
			if edited == good {
				t.Fatal("the edit changed nothing")
			}
			_, err := rulepacks.ParseDocuments([]byte(edited))
			if !errors.Is(err, tt.is) {
				t.Errorf("err = %v, want %v", err, tt.is)
			}
		})
	}
}
