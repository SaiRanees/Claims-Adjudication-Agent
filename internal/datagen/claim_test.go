package datagen

import (
	"os"
	"slices"
	"testing"
)

func TestRupees(t *testing.T) {
	for _, tc := range []struct {
		paise int64
		want  string
	}{
		{0, "0.00"}, {5, "0.05"}, {100, "1.00"}, {13708800, "137088.00"}, {12345678901, "123456789.01"},
	} {
		if got := Rupees(tc.paise); got != tc.want {
			t.Errorf("Rupees(%d) = %q, want %q", tc.paise, got, tc.want)
		}
	}
}

// TestClaimValuesOf: the web page's form gets what the upload client sends, and the files in
// the packet's own order.
func TestClaimValuesOf(t *testing.T) {
	specs, err := LoadSpecs(os.DirFS("../../evals/extraction/scenarios"))
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(specs, func(s Spec) bool { return s.ID == "seeded-surgery-implant-03" })
	if i < 0 {
		t.Fatal("no spec for seeded-surgery-implant-03")
	}
	s := specs[i]
	p, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	v, err := ClaimValuesOf(s, p)
	if err != nil {
		t.Fatal(err)
	}
	f, err := ClaimFieldsOf(s, p.Truth)
	if err != nil {
		t.Fatal(err)
	}
	if v.MemberID != MemberID(s.ID).String() || v.AdmittedOn != f.Admitted || v.DischargedOn != f.Discharged ||
		v.HospitalName != s.Hospital.Name || v.ClaimedAmountPaise != f.ClaimedPaise || v.ClaimedAmount != Rupees(f.ClaimedPaise) {
		t.Errorf("values %+v don't match the upload client's fields %+v", v, f)
	}
	if !f.FromForm {
		t.Error("the values aren't from the claim form")
	}
	if len(v.Files) != len(p.Files) {
		t.Fatalf("%d files, want %d", len(v.Files), len(p.Files))
	}
	for i, file := range p.Files {
		if v.Files[i] != file.Name {
			t.Errorf("file %d is %s, want %s", i, v.Files[i], file.Name)
		}
	}
}
