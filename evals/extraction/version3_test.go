package extraction

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
)

// The tests of week 4, session 2's "Done when" that are about the packet set:
// the twelve version 3 scenarios hold the six new page types, they sit in the
// split as one dev and one test for each claim type, the dev half shows every
// page type, and every new cover can be seeded.

var supportingTypes = []datagen.DocumentType{
	datagen.DocAdmissionAdvice, datagen.DocInvestigationReport, datagen.DocPrescription,
	datagen.DocBankDetails, datagen.DocKYC, datagen.DocOther,
}

func version3Specs(t *testing.T) []datagen.Spec {
	t.Helper()
	specs, err := Specs()
	if err != nil {
		t.Fatal(err)
	}
	var out []datagen.Spec
	for _, s := range specs {
		if strings.HasSuffix(s.ID, "-09") || strings.HasSuffix(s.ID, "-10") {
			out = append(out, s)
		}
	}
	if len(out) != 12 {
		t.Fatalf("%d scenarios numbered 09 or 10, want 12", len(out))
	}
	return out
}

func TestVersion3PacketsHoldTheSixPages(t *testing.T) {
	for _, s := range version3Specs(t) {
		p, err := datagen.Render(s)
		if err != nil {
			t.Fatalf("%s: %v", s.ID, err)
		}
		for _, want := range supportingTypes {
			if !slices.Contains(p.Truth.Documents, want) {
				t.Errorf("%s has no %s", s.ID, want)
			}
		}
	}
}

// TestVersion3Split checks the twelve entries appended after the first 100:
// one dev and one test for each claim type, as the split's rule gives.
func TestVersion3Split(t *testing.T) {
	entries, err := Split()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 112 {
		t.Fatalf("%d entries, want 112", len(entries))
	}
	halves := map[string][]string{}
	for _, e := range entries[100:] {
		if !strings.HasSuffix(e.Scenario, "-09") && !strings.HasSuffix(e.Scenario, "-10") {
			t.Errorf("%s isn't a version 3 scenario", e.Scenario)
		}
		halves[e.ClaimType] = append(halves[e.ClaimType], e.Half)
	}
	for _, ct := range ClaimTypes {
		h := slices.Clone(halves[ct])
		slices.Sort(h)
		if !slices.Equal(h, []string{HalfDev, HalfTest}) {
			t.Errorf("%s: appended halves %v, want one dev and one test", ct, halves[ct])
		}
	}
}

// TestDevHalfShowsEveryPageType requires every page type, other included, on a
// page of at least one dev-half packet, and prints how many packets show each.
func TestDevHalfShowsEveryPageType(t *testing.T) {
	packets := map[jobs.PageType]int{}
	pages := map[jobs.PageType]int{}
	for _, pk := range preparedDevHalf(t) {
		seen := map[jobs.PageType]bool{}
		for _, f := range pk.Truth.Files {
			for _, pg := range f.Pages {
				ty := PageTypeOf(pg.Type)
				pages[ty]++
				seen[ty] = true
			}
		}
		for ty := range seen {
			packets[ty]++
		}
	}
	var lines []string
	for _, ty := range jobs.PageTypes() {
		lines = append(lines, fmt.Sprintf("%s: %d packets, %d pages", ty, packets[ty], pages[ty]))
		if packets[ty] == 0 {
			t.Errorf("no dev-half packet shows %s", ty)
		}
	}
	t.Logf("the dev half, by page type:\n  %s", strings.Join(lines, "\n  "))
}

// TestSeededCoversAreSeedable checks that every seeded scenario's cover fits
// the policy tables the demo seeds from: one tranche and no earlier use. The
// first 48 qualify as well (seeded-surgery-implant-03 among them), and the
// version 3 scenarios are new dev and test packets that must stay seedable.
func TestSeededCoversAreSeedable(t *testing.T) {
	specs, err := Specs()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, s := range specs {
		if s.GoldenCase != "" {
			continue
		}
		n++
		c := s.Cover
		switch {
		case len(c.Tranches) != 1:
			t.Errorf("%s: %d tranches", s.ID, len(c.Tranches))
		case c.PaidThisYear != 0 || c.CataractUsed != (datagen.EyeSpec{}) || c.ModernTreatmentUsed != 0:
			t.Errorf("%s: the cover has earlier use: %+v", s.ID, c)
		}
	}
	if n != 60 {
		t.Errorf("%d seeded scenarios, want 60", n)
	}
}
