package datagen

import (
	"os"
	"strings"
	"testing"
)

func supportingSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/supporting.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func supportingSpec(t *testing.T) Spec {
	t.Helper()
	s, err := ParseSpec("supporting", []byte(supportingSource(t)))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRenderSupporting(t *testing.T) {
	p, err := Render(supportingSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	types := map[string]DocumentType{}
	got := map[string]TruthField{}
	for _, d := range p.Truth.Other {
		types[d.Document] = d.Type
		if d.Document == "OV" && d.Patient != "" {
			t.Errorf("the visitor sheet names patient %q", d.Patient)
		}
		for _, f := range d.Fields {
			// The first row of a table is the one the checks below name.
			if _, seen := got[d.Document+"/"+f.Name]; !seen {
				got[d.Document+"/"+f.Name] = f
			}
		}
	}
	for id, want := range map[string]DocumentType{
		"KY": DocKYC, "BK": DocBankDetails, "AA": DocAdmissionAdvice,
		"IR": DocInvestigationReport, "RX": DocPrescription, "OV": DocOther,
	} {
		if types[id] != want {
			t.Errorf("%s is %q, want %q", id, types[id], want)
		}
	}
	checks := map[string][2]string{
		"BK/account_number":  {"SYN-AC-31400072", "SYN-AC-31400072"},
		"BK/account_holder":  {"Harish Nambiar", "Harish Nambiar"},
		"KY/photo_id_number": {"SYN-ID-K7Q2-0461", "SYN-ID-K7Q2-0461"},
		"KY/date_of_birth":   {"14-Mar-1973", "1973-03-14"},
		"AA/admission":       {"06/10/2025", "2025-10-06"},
		"AA/expected_stay":   {"2 nights", "2"},
		"IR/test_result":     {"13.1 g/dL", "13.1 g/dL"},
		"RX/days":            {"5 days", "5"},
		"OV/info_label":      {"Visiting hours", "Visiting hours"},
	}
	for k, w := range checks {
		if f := got[k]; f.Printed != w[0] || f.Value != w[1] {
			t.Errorf("%s: printed %q value %q, want %q %q", k, f.Printed, f.Value, w[0], w[1])
		}
	}
	if f := got["IR/test_range"]; f.Row != "test-1" {
		t.Errorf("IR/test_range: %+v, want row test-1", f)
	}
	var docs []string
	for _, d := range p.Truth.Documents {
		docs = append(docs, string(d))
	}
	want := "admission-advice,bank-details,claim-form,discharge-summary,hospital-bill,implant-invoice,investigation-report,kyc,ot-notes,other,payment-receipt,photo-id,prescription"
	if strings.Join(docs, ",") != want {
		t.Errorf("documents: %s", strings.Join(docs, ","))
	}
}

func TestSelfCheckSupporting(t *testing.T) {
	p, err := Render(supportingSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := SelfCheck(t.Context(), newTestPDFium(t), p); err != nil {
		t.Fatal(err)
	}
}

func TestRenderSupportingIsDeterministic(t *testing.T) {
	a, err := Render(supportingSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Render(supportingSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	for i := range a.Files {
		if sha256Hex(a.Files[i].Data) != sha256Hex(b.Files[i].Data) {
			t.Errorf("%s differs between two renders", a.Files[i].Name)
		}
	}
}

// TestParseSupportingRejects changes one thing in the fixture at a time; each
// must fail with an error naming it.
func TestParseSupportingRejects(t *testing.T) {
	tests := []struct {
		name     string
		old, new string
		want     string
	}{
		{"a real-looking bank", "bank: Synthetic Test Bank", "bank: First Union Bank", "isn't invented"},
		{"a branch code unlike SYN-BR", "branch_code: SYN-BR-0042", "branch_code: ABCD0123456", "isn't SYN-BR-9999"},
		{"an account number unlike SYN-AC", "account_number: SYN-AC-31400072", "account_number: 31400072", "isn't SYN-AC-99999999"},
		{"an unknown account type", "account_type: Savings", "account_type: Joint", "Savings or Current"},
		{"a KYC number unlike SYN-KYC", "number: SYN-KYC-000002", "number: 123412341234", "isn't SYN-KYC-999999"},
		{"advice after the admission", "id: AA, type: admission-advice, number: SYN-AD-000002, date: 2025-10-03", "id: AA, type: admission-advice, number: SYN-AD-000002, date: 2025-10-09", "after the admission"},
		{"a result too wide for its column", "value: 13.1 g/dL", "value: 13.1 grams per decilitre of blood", "at most 18"},
		{"no days on a medicine", "frequency: When needed, days: 5", "frequency: When needed, days: 0", "isn't 1 to 30"},
		{"results on a prescription", "    medicines:\n", "    results: [{test: A, value: B, range: C}]\n    medicines:\n", "only investigation-report has results"},
		{"two bank forms", "  - {id: AA,", "  - {id: B2, type: bank-details, number: SYN-BK-000009, date: 2025-10-09, bank: {bank: Synthetic Test Bank, branch: X, branch_code: SYN-BR-0001, account_number: SYN-AC-00000001, account_type: Current}}\n  - {id: AA,", "at most one bank-details"},
	}
	src := supportingSource(t)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(src, tc.old) {
				t.Fatalf("the fixture has no %q", tc.old)
			}
			_, err := ParseSpec("supporting", []byte(strings.Replace(src, tc.old, tc.new, 1)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want one containing %q", err, tc.want)
			}
		})
	}
}

// TestParseSupportingNeedsItsOwnFields removes what each type needs.
func TestParseSupportingNeedsItsOwnFields(t *testing.T) {
	src := supportingSource(t)
	// A KYC form without the photo ID in the packet.
	noID := strings.Replace(src, "  - {id: ID, type: photo-id, number: SYN-ID-K7Q2-0461, date: 2019-06-01}\n", "", 1)
	noID = strings.Replace(noID, "documents: [CF, ID, KY, BK]", "documents: [CF, KY, BK]", 1)
	if _, err := ParseSpec("supporting", []byte(noID)); err == nil || !strings.Contains(err.Error(), "needs the packet's photo ID") {
		t.Errorf("a KYC form without the photo ID: %v", err)
	}
	// A visitor sheet without rows.
	noInfo := strings.Replace(src,
		"    info:\n      - {label: Visiting hours, value: 4:00 pm to 6:00 pm daily}\n      - {label: Helpdesk, value: Ground floor reception}\n", "", 1)
	if _, err := ParseSpec("supporting", []byte(noInfo)); err == nil || !strings.Contains(err.Error(), "needs info rows") {
		t.Errorf("a visitor sheet without rows: %v", err)
	}
}
