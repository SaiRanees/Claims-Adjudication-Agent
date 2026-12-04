package datagen

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// seedSpec is a spec with what PlanSeed reads, and edit to change it. It's built by hand, not
// parsed, because PlanSeed doesn't need a whole packet.
func seedSpec(id string, edit func(*Spec)) Spec {
	s := Spec{
		ID:     id,
		Policy: PolicySpec{WordingUIN: "GODHLIP24179V022324", PeriodStart: "2025-08-01", PeriodEnd: "2026-07-31"},
		Cover:  CoverSpec{Tranches: []TrancheSpec{{SumInsured: 50_000_000, ContinuousSince: "2020-08-01"}}},
		Facts:  FactsSpec{Admission: "2025-12-09", DifferentialBilling: "yes"},
		Insured: Insured{
			Name: "Gauri Hegde", Age: 62, PolicyNumber: "SYN-ASG-" + id, MemberID: "SYN-M-600011",
		},
		Hospital: Hospital{Name: "Sitarkund Care Hospital", Registration: "SYN-HR-" + id},
	}
	if edit != nil {
		edit(&s)
	}
	return s
}

func mustDate(t *testing.T, s string) rules.Date {
	t.Helper()
	d, err := rules.ParseDate(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestSeedIDs(t *testing.T) {
	// Pinned: an ID that moved would seed a second member for the same scenario, and
	// `datagen upload` would claim for one the seed file doesn't have.
	const want = "01930000-0000-7ec1-89d9-3a98759a6850"
	got := MemberID("seeded-surgery-implant-03")
	if got.String() != want {
		t.Errorf("MemberID(seeded-surgery-implant-03) = %s, want %s", got, want)
	}
	if got != SeedID(SeedMember, "seeded-surgery-implant-03") {
		t.Error("MemberID isn't SeedID(SeedMember, ...)")
	}
	if got.Version() != 7 || got.Variant().String() != "RFC4122" {
		t.Errorf("%s is version %d, variant %s, want a UUIDv7", got, got.Version(), got.Variant())
	}
	if SeedID(SeedPolicy, "a") == SeedID(SeedMember, "a") || SeedID(SeedMember, "a") == SeedID(SeedMember, "b") {
		t.Error("two different things share an ID")
	}
	first, again := SeedID(SeedMember, "a"), SeedID(SeedMember, "a")
	if first != again {
		t.Error("the same thing has two IDs")
	}
}

func TestPlanSeed(t *testing.T) {
	tests := []struct {
		name string
		spec Spec
		// skip is part of the reason it's skipped, or "" when it's seeded.
		skip string
		// check inspects a seeded scenario.
		check func(t *testing.T, s SeededScenario)
	}{
		{"one tranche", seedSpec("a", nil), "", func(t *testing.T, s SeededScenario) {
			if s.MemberCode != "SYNM600011" || s.PolicyNumber != "SYN-ASG-a" || s.SumInsured != 50_000_000 {
				t.Errorf("got member %q, policy %q, sum insured %d", s.MemberCode, s.PolicyNumber, s.SumInsured)
			}
			if s.ContinuousSince.String() != "2020-08-01" || s.PeriodStart.String() != "2025-08-01" || s.PeriodEnd.String() != "2026-07-31" {
				t.Errorf("dates: since %s, year %s to %s", s.ContinuousSince, s.PeriodStart, s.PeriodEnd)
			}
			if s.PolicyID == s.PeriodID || s.PolicyID == s.MemberID || s.MemberID != MemberID("a") {
				t.Errorf("IDs: policy %s, period %s, member %s", s.PolicyID, s.PeriodID, s.MemberID)
			}
		}},
		{"a bonus is held", seedSpec("a", func(s *Spec) { s.Cover.CumulativeBonus = 2_500_000 }), "", func(t *testing.T, s SeededScenario) {
			if s.CumulativeBonus != 2_500_000 {
				t.Errorf("bonus %d", s.CumulativeBonus)
			}
		}},
		{"a birth date from the age", seedSpec("a", nil), "", func(t *testing.T, s SeededScenario) {
			// Age 62 on 2025-12-09 is born on 1963-12-09, the day of the birthday.
			if !s.BirthDerived || s.DateOfBirth.String() != "1963-12-09" {
				t.Errorf("birth %s, derived %v", s.DateOfBirth, s.BirthDerived)
			}
			if ageOn(s.DateOfBirth, mustDate(t, "2025-12-09")) != 62 || ageOn(s.DateOfBirth, mustDate(t, "2025-12-08")) != 61 {
				t.Errorf("born %s doesn't give age 62 at the admission", s.DateOfBirth)
			}
		}},
		{"a birth date from a leap day", seedSpec("a", func(s *Spec) { s.Facts.Admission = "2024-02-29"; s.Insured.Age = 40 }), "", func(t *testing.T, s SeededScenario) {
			if ageOn(s.DateOfBirth, mustDate(t, "2024-02-29")) != 40 {
				t.Errorf("born %s doesn't give age 40 on 2024-02-29", s.DateOfBirth)
			}
		}},
		{"the printed birth date", seedSpec("a", func(s *Spec) { s.Insured.DateOfBirth = "1963-06-23" }), "", func(t *testing.T, s SeededScenario) {
			if s.BirthDerived || s.DateOfBirth.String() != "1963-06-23" {
				t.Errorf("birth %s, derived %v", s.DateOfBirth, s.BirthDerived)
			}
		}},
		{"two tranches", seedSpec("a", func(s *Spec) {
			s.Cover.Tranches = append(s.Cover.Tranches, TrancheSpec{SumInsured: 10_000_000, ContinuousSince: "2024-08-01"})
		}), "2 tranches", nil},
		{"no tranche", seedSpec("a", func(s *Spec) { s.Cover.Tranches = nil }), "0 tranches", nil},
		{"no earlier use, no opening entry", seedSpec("a", nil), "", func(t *testing.T, s SeededScenario) {
			if len(s.Opening) != 0 {
				t.Errorf("opening entries %+v", s.Opening)
			}
		}},
		{"earlier use is opening entries", seedSpec("a", func(s *Spec) {
			s.Cover.PaidThisYear, s.Cover.CataractUsed.Right, s.Cover.ModernTreatmentUsed = 100, 1, 7
		}), "", func(t *testing.T, s SeededScenario) {
			var got []string
			for _, e := range s.Opening {
				got = append(got, fmt.Sprintf("%s %d", e.Kind, e.Paise))
				if e.ID != SeedID(SeedOpening, "a/"+e.Kind) {
					t.Errorf("%s's ID %s isn't keyed by the scenario and the kind", e.Kind, e.ID)
				}
			}
			if fmt.Sprint(got) != "[paid 100 cataract_right 1 modern_treatment 7]" {
				t.Errorf("opening entries %v", got)
			}
		}},
		{"cover before birth", seedSpec("a", func(s *Spec) { s.Insured.DateOfBirth = "2021-01-01" }), "before the date of birth", nil},
		{"cover before the derived birth", seedSpec("a", func(s *Spec) { s.Insured.Age = 3; s.Cover.Tranches[0].ContinuousSince = "2020-01-01" }), "before the date of birth", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := PlanSeed([]Spec{tt.spec})
			if err != nil {
				t.Fatal(err)
			}
			if tt.skip != "" {
				if len(plan.Scenarios) != 0 || len(plan.Skipped) != 1 || !strings.Contains(plan.Skipped[0].Reason, tt.skip) {
					t.Fatalf("plan %+v, want one skipped scenario with %q", plan, tt.skip)
				}
				if len(plan.Hospitals) != 0 {
					t.Errorf("a skipped scenario registered %d hospitals", len(plan.Hospitals))
				}
				return
			}
			if len(plan.Scenarios) != 1 || len(plan.Skipped) != 0 || len(plan.Hospitals) != 1 {
				t.Fatalf("plan %+v, want one seeded scenario and its hospital", plan)
			}
			tt.check(t, plan.Scenarios[0])
		})
	}
}

func TestPlanSeedRejectsWhatTheTablesWould(t *testing.T) {
	tests := []struct {
		name  string
		specs []Spec
		want  string
	}{
		{"a member ID with no letters or digits", []Spec{seedSpec("a", func(s *Spec) { s.Insured.MemberID = "---" })}, "doesn't fit members"},
		{"a member code over 16 characters", []Spec{seedSpec("a", func(s *Spec) { s.Insured.MemberID = "SYN-M-1234567890123456" })}, "doesn't fit members"},
		{"a policy number with a space", []Spec{seedSpec("a", func(s *Spec) { s.Insured.PolicyNumber = "SYN ASG" })}, "doesn't fit policies"},
		{"a wording UIN in lower case", []Spec{seedSpec("a", func(s *Spec) { s.Policy.WordingUIN = "godhlip24179v022324" })}, "doesn't fit policies"},
		{"a policy year that ends before it starts", []Spec{seedSpec("a", func(s *Spec) { s.Policy.PeriodEnd = "2025-07-31" })}, "before it starts"},
		{"a policy number used twice", []Spec{
			seedSpec("a", nil),
			seedSpec("b", func(s *Spec) { s.Insured.PolicyNumber = "SYN-ASG-a" }),
		}, "also a's"},
		{"a hospital with two names", []Spec{
			seedSpec("a", func(s *Spec) { s.Hospital.Registration = "SYN-HR-1" }),
			seedSpec("b", func(s *Spec) { s.Hospital.Registration = "SYN-HR-1"; s.Hospital.Name = "Another Hospital" }),
		}, "SYN-HR-1"},
		{"a hospital with two billing answers", []Spec{
			seedSpec("a", func(s *Spec) { s.Hospital.Registration = "SYN-HR-1" }),
			seedSpec("b", func(s *Spec) { s.Hospital.Registration = "SYN-HR-1"; s.Facts.DifferentialBilling = "no" }),
		}, "SYN-HR-1"},
		{"a billing answer that isn't one", []Spec{seedSpec("a", func(s *Spec) { s.Facts.DifferentialBilling = "maybe" })}, "isn't yes, no or unknown"},
		{"a hospital registration with a space", []Spec{seedSpec("a", func(s *Spec) { s.Hospital.Registration = "SYN HR" })}, "doesn't fit the register"},
		{"negative earlier use", []Spec{seedSpec("a", func(s *Spec) { s.Cover.PaidThisYear = -1 })}, "is negative"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := PlanSeed(tt.specs)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error %v, want one containing %q", err, tt.want)
			}
		})
	}
}

// Two scenarios in one hospital share its row, and the register lists both.
func TestPlanSeedSharesAHospital(t *testing.T) {
	plan, err := PlanSeed([]Spec{
		seedSpec("a", func(s *Spec) { s.Hospital.Registration = "SYN-HR-1" }),
		seedSpec("b", func(s *Spec) { s.Hospital.Registration = "SYN-HR-1" }),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Scenarios) != 2 || len(plan.Hospitals) != 1 {
		t.Fatalf("%d scenarios and %d hospitals, want 2 and 1", len(plan.Scenarios), len(plan.Hospitals))
	}
	if h := plan.Hospitals[0]; h.ID != SeedID(SeedHospital, "SYN-HR-1") || strings.Join(h.Scenarios, ",") != "a,b" {
		t.Errorf("hospital %+v", h)
	}
}

func TestSeedSQL(t *testing.T) {
	plan, err := PlanSeed([]Spec{
		seedSpec("a", func(s *Spec) { s.Insured.Name = "Ann O'Neil"; s.Hospital.Name = "St. Mary's Hospital" }),
		seedSpec("b", twoTranches),
		seedSpec("c", func(s *Spec) { s.Cover.PaidThisYear = 500; s.Hospital.Registration = "SYN-HR-3" }),
	})
	if err != nil {
		t.Fatal(err)
	}
	sql := string(plan.SQL())
	for _, want := range []string{
		"-- Seeded: 2 scenarios and 2 hospitals. Skipped: 1.",
		"--   b: the cover has 2 tranches",
		"INSERT INTO ledger_entries", "'opening', 'paid', 500) -- c",
		"'Ann O''Neil'", "'St. Mary''s Hospital'",
		"INSERT INTO policies", "INSERT INTO policy_periods", "INSERT INTO members", "INSERT INTO hospitals",
		"ON CONFLICT (id) DO NOTHING;", "BEGIN;", "COMMIT;",
		"(date of birth derived from the age)",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("the SQL lacks %q", want)
		}
	}
	if strings.Count(sql, "ON CONFLICT (id) DO NOTHING;") != 5 {
		t.Errorf("%d inserts skip an existing row, want all 5", strings.Count(sql, "ON CONFLICT (id) DO NOTHING;"))
	}
	again, _ := PlanSeed([]Spec{
		seedSpec("a", func(s *Spec) { s.Insured.Name = "Ann O'Neil"; s.Hospital.Name = "St. Mary's Hospital" }),
		seedSpec("b", twoTranches),
		seedSpec("c", func(s *Spec) { s.Cover.PaidThisYear = 500; s.Hospital.Registration = "SYN-HR-3" }),
	})
	if !bytes.Equal(again.SQL(), plan.SQL()) {
		t.Error("the same specs gave different SQL")
	}
}

// twoTranches gives a spec a second tranche, which the tables can't hold.
func twoTranches(s *Spec) {
	s.Cover.Tranches = append(s.Cover.Tranches, TrancheSpec{SumInsured: 10_000_000, ContinuousSince: "2024-08-01"})
}

// A plan that seeds nothing is a comment, not an INSERT with no rows.
func TestSeedSQLOfNothing(t *testing.T) {
	plan, err := PlanSeed([]Spec{seedSpec("a", twoTranches)})
	if err != nil {
		t.Fatal(err)
	}
	sql := string(plan.SQL())
	if strings.Contains(sql, "INSERT") || strings.Contains(sql, "BEGIN") {
		t.Errorf("the SQL of an empty plan has statements:\n%s", sql)
	}
}
