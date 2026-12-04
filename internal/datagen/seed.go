package datagen

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// The seed (week 4, session 5; ADR 0019): the policy, policy year, member and hospital each
// scenario's claim needs, so a claim for the scenario's packet can be created through the API.
// A scenario is seeded only when the policy tables can hold its cover. They hold one
// continuous-cover date per member and a cumulative bonus, so a scenario with two tranches is
// listed as skipped. Earlier use this year, of the sum insured or a sub-limit, is an opening
// ledger entry (ADR 0024).

// SeedKind says which table a seeded ID is for.
type SeedKind string

// The kinds of seeded row. A policy, its period and its member come from a scenario's ID; a
// hospital comes from its registration number, so two scenarios in one hospital share a row.
const (
	SeedPolicy   SeedKind = "policy"
	SeedPeriod   SeedKind = "period"
	SeedMember   SeedKind = "member"
	SeedHospital SeedKind = "hospital"
	// SeedOpening is an opening ledger entry, keyed by the scenario's ID and the entry's kind.
	SeedOpening SeedKind = "opening"
)

// seedIDPrefix is the first 48 bits of every seeded ID, as db/seed/dev.sql's IDs have them.
var seedIDPrefix = [6]byte{0x01, 0x93}

// SeedID derives the ID of a seeded row from what it is for: the first 16 bytes of the SHA-256
// of "claims-agent/seed/<kind>/<key>", shaped as a UUIDv7 with a fixed timestamp. A second
// seed, and the upload client, derive the same ID.
func SeedID(kind SeedKind, key string) uuid.UUID {
	sum := sha256.Sum256([]byte("claims-agent/seed/" + string(kind) + "/" + key))
	var id uuid.UUID
	copy(id[:], sum[:16])
	copy(id[:6], seedIDPrefix[:])
	id[6] = 0x70 | id[6]&0x0f // version 7
	id[8] = 0x80 | id[8]&0x3f // variant 10
	return id
}

// MemberID is the ID of the member a scenario's claim is for.
func MemberID(scenario string) uuid.UUID { return SeedID(SeedMember, scenario) }

// The shapes the tables' CHECK constraints accept, checked here so a bad spec stops the seed
// before it is written, not halfway through a load.
var (
	seedPolicyNumber = regexp.MustCompile(`^[A-Za-z0-9/_-]{1,64}$`)
	seedMemberCode   = regexp.MustCompile(`^[A-Z0-9]{1,16}$`)
	seedUIN          = regexp.MustCompile(`^[A-Z0-9]{8,32}$`)
	seedRegistration = regexp.MustCompile(`^[A-Za-z0-9/_-]{1,64}$`)
	notAlphanumeric  = regexp.MustCompile(`[^A-Za-z0-9]`)
)

// SeededScenario is what one scenario adds to the policy tables.
type SeededScenario struct {
	Scenario        string
	PolicyID        uuid.UUID
	PeriodID        uuid.UUID
	MemberID        uuid.UUID
	PolicyNumber    string
	WordingUIN      string
	PeriodStart     rules.Date
	PeriodEnd       rules.Date
	SumInsured      int64
	CumulativeBonus int64
	// ContinuousSince is the tranche's date: the policy's first inception and the member's
	// covered_since.
	ContinuousSince rules.Date
	MemberCode      string
	FullName        string
	DateOfBirth     rules.Date
	// BirthDerived is set when the spec prints no date of birth, so it is the date that many
	// years before the admission as the printed age says.
	BirthDerived bool
	// Opening is the cover's earlier use this year, as opening ledger entries, in the ledger's
	// kind order. Most scenarios have none.
	Opening []OpeningEntry
}

// OpeningEntry is earlier use from before the system: a ledger entry of one kind that names the
// policy year and the member, and no claim (ADR 0024).
type OpeningEntry struct {
	ID    uuid.UUID
	Kind  string
	Paise int64
}

// SeededHospital is a register entry, shared by the scenarios in the hospital.
type SeededHospital struct {
	ID                  uuid.UUID
	Registration        string
	Name                string
	DifferentialBilling string
	Scenarios           []string
}

// SkippedScenario is a scenario the tables can't hold, and why.
type SkippedScenario struct {
	Scenario string
	Reason   string
}

// SeedPlan is what to seed, from the scenarios given.
type SeedPlan struct {
	Scenarios []SeededScenario
	Hospitals []SeededHospital
	Skipped   []SkippedScenario
}

// PlanSeed decides, for each spec, whether the policy tables can hold its cover, and derives
// the rows when they can. Specs are taken in the order given and the plan keeps it, so a caller
// that sorts them gets the same plan every time. A spec the tables could hold but whose data
// they'd reject, or that collides with another, is an error.
func PlanSeed(specs []Spec) (SeedPlan, error) {
	var plan SeedPlan
	policyNumbers := map[string]string{}
	hospitals := map[string]int{} // registration to its index in plan.Hospitals
	for _, s := range specs {
		if reason := unholdable(s.Cover); reason != "" {
			plan.Skipped = append(plan.Skipped, SkippedScenario{Scenario: s.ID, Reason: reason})
			continue
		}
		sc, reason, err := planScenario(s)
		if err != nil {
			return SeedPlan{}, fmt.Errorf("seed %s: %w", s.ID, err)
		}
		if reason != "" {
			plan.Skipped = append(plan.Skipped, SkippedScenario{Scenario: s.ID, Reason: reason})
			continue
		}
		if other, dup := policyNumbers[sc.PolicyNumber]; dup {
			return SeedPlan{}, fmt.Errorf("seed %s: policy number %s is also %s's", s.ID, sc.PolicyNumber, other)
		}
		policyNumbers[sc.PolicyNumber] = s.ID
		plan.Scenarios = append(plan.Scenarios, sc)

		h := s.Hospital
		if !seedRegistration.MatchString(h.Registration) || len(h.Name) == 0 || len(h.Name) > 200 {
			return SeedPlan{}, fmt.Errorf("seed %s: hospital %q (%q) doesn't fit the register", s.ID, h.Name, h.Registration)
		}
		if i, ok := hospitals[h.Registration]; ok {
			prev := &plan.Hospitals[i]
			if prev.Name != h.Name || prev.DifferentialBilling != s.Facts.DifferentialBilling {
				return SeedPlan{}, fmt.Errorf("seed %s: hospital %s is %q billing %q here, but %q billing %q in %s",
					s.ID, h.Registration, h.Name, s.Facts.DifferentialBilling, prev.Name, prev.DifferentialBilling, prev.Scenarios[0])
			}
			prev.Scenarios = append(prev.Scenarios, s.ID)
			continue
		}
		switch s.Facts.DifferentialBilling {
		case "yes", "no", "unknown":
		default:
			return SeedPlan{}, fmt.Errorf("seed %s: differential billing %q isn't yes, no or unknown", s.ID, s.Facts.DifferentialBilling)
		}
		hospitals[h.Registration] = len(plan.Hospitals)
		plan.Hospitals = append(plan.Hospitals, SeededHospital{
			ID: SeedID(SeedHospital, h.Registration), Registration: h.Registration, Name: h.Name,
			DifferentialBilling: s.Facts.DifferentialBilling, Scenarios: []string{s.ID},
		})
	}
	return plan, nil
}

// unholdable says why the policy tables can't hold a cover, or "" when they can: exactly one
// tranche. Earlier use is held as opening ledger entries (openingEntries).
func unholdable(c CoverSpec) string {
	if len(c.Tranches) != 1 {
		return fmt.Sprintf("the cover has %d tranches, and the tables hold one continuous-cover date", len(c.Tranches))
	}
	return ""
}

// openingEntries are the cover's earlier use this year as opening ledger entries, one for each
// kind with any use, in the ledger's kind order. A negative use is an error: the ledger holds
// amounts above zero.
func openingEntries(scenario string, c CoverSpec) ([]OpeningEntry, error) {
	var entries []OpeningEntry
	for _, e := range []struct {
		kind  string
		paise int64
	}{
		{"paid", c.PaidThisYear}, {"cataract_left", c.CataractUsed.Left}, {"cataract_right", c.CataractUsed.Right},
		{"modern_treatment", c.ModernTreatmentUsed},
	} {
		switch {
		case e.paise < 0:
			return nil, fmt.Errorf("earlier use %s of %d paise is negative", e.kind, e.paise)
		case e.paise > 0:
			entries = append(entries, OpeningEntry{ID: SeedID(SeedOpening, scenario+"/"+e.kind), Kind: e.kind, Paise: e.paise})
		}
	}
	return entries, nil
}

// planScenario derives a scenario's rows. A reason with no error means the data can't be held
// even though the cover can.
func planScenario(s Spec) (sc SeededScenario, skipReason string, err error) {
	t := s.Cover.Tranches[0]
	since, err := rules.ParseDate(t.ContinuousSince)
	if err != nil {
		return SeededScenario{}, "", fmt.Errorf("continuous_since: %w", err)
	}
	start, err := rules.ParseDate(s.Policy.PeriodStart)
	if err != nil {
		return SeededScenario{}, "", fmt.Errorf("policy.period_start: %w", err)
	}
	end, err := rules.ParseDate(s.Policy.PeriodEnd)
	if err != nil {
		return SeededScenario{}, "", fmt.Errorf("policy.period_end: %w", err)
	}
	if end.Before(start) {
		return SeededScenario{}, "", fmt.Errorf("the policy year ends %s, before it starts on %s", end, start)
	}
	admission, err := rules.ParseDate(s.Facts.Admission)
	if err != nil {
		return SeededScenario{}, "", fmt.Errorf("facts.admission: %w", err)
	}

	sc = SeededScenario{
		Scenario: s.ID, PolicyID: SeedID(SeedPolicy, s.ID), PeriodID: SeedID(SeedPeriod, s.ID), MemberID: MemberID(s.ID),
		PolicyNumber: s.Insured.PolicyNumber, WordingUIN: s.Policy.WordingUIN,
		PeriodStart: start, PeriodEnd: end, SumInsured: t.SumInsured, CumulativeBonus: s.Cover.CumulativeBonus,
		ContinuousSince: since, FullName: s.Insured.Name,
		// The column takes capitals and digits only, so the printed member ID loses its hyphens.
		MemberCode: strings.ToUpper(notAlphanumeric.ReplaceAllString(s.Insured.MemberID, "")),
	}
	switch {
	case !seedPolicyNumber.MatchString(sc.PolicyNumber):
		return SeededScenario{}, "", fmt.Errorf("policy number %q doesn't fit policies", sc.PolicyNumber)
	case !seedUIN.MatchString(sc.WordingUIN):
		return SeededScenario{}, "", fmt.Errorf("wording UIN %q doesn't fit policies", sc.WordingUIN)
	case !seedMemberCode.MatchString(sc.MemberCode):
		return SeededScenario{}, "", fmt.Errorf("member ID %q gives the code %q, which doesn't fit members", s.Insured.MemberID, sc.MemberCode)
	case sc.SumInsured <= 0 || sc.CumulativeBonus < 0:
		return SeededScenario{}, "", fmt.Errorf("sum insured %d and bonus %d don't fit the policy year", sc.SumInsured, sc.CumulativeBonus)
	case sc.FullName == "" || len(sc.FullName) > 200:
		return SeededScenario{}, "", fmt.Errorf("insured name %q doesn't fit members", sc.FullName)
	}

	if s.Insured.DateOfBirth != "" {
		if sc.DateOfBirth, err = rules.ParseDate(s.Insured.DateOfBirth); err != nil {
			return SeededScenario{}, "", fmt.Errorf("insured.date_of_birth: %w", err)
		}
	} else {
		if sc.DateOfBirth, err = admission.AddMonths(-12 * s.Insured.Age); err != nil {
			return SeededScenario{}, "", fmt.Errorf("deriving the date of birth from age %d: %w", s.Insured.Age, err)
		}
		sc.BirthDerived = true
	}
	if sc.Opening, err = openingEntries(s.ID, s.Cover); err != nil {
		return SeededScenario{}, "", err
	}
	if since.Before(sc.DateOfBirth) {
		return SeededScenario{}, fmt.Sprintf("continuous cover starts on %s, before the date of birth, %s", since, sc.DateOfBirth), nil
	}
	return sc, "", nil
}

// SQL writes the plan as a seed file for the owner role. Loading it again changes nothing:
// every insert skips a row whose ID is there.
func (p SeedPlan) SQL() []byte {
	var b bytes.Buffer
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	line("-- Synthetic scenario data. Nothing here is a real person, policy or hospital.")
	line("--")
	line("-- Written once by `go run ./cmd/datagen seed` from the scenario specs in the dev half of")
	line("-- evals/extraction/split.csv, and checked against them by a test, so edit the specs or the")
	line("-- generator, never this file. `go run ./cmd/dev seed` loads it after dev.sql.")
	line("--")
	line("-- Each scenario below has a policy, one policy year, one member and a hospital, so a claim for")
	line("-- its packet can be created through the API. How a spec becomes a row:")
	line("--   * IDs are the first 16 bytes of the SHA-256 of \"claims-agent/seed/<kind>/<key>\", shaped as")
	line("--     UUIDv7s with the timestamp dev.sql's IDs have. A policy, its year and its member are keyed")
	line("--     by the scenario's ID, and a hospital by its registration number. A second seed, and")
	line("--     `datagen upload`, derive the same IDs.")
	line("--   * The policy year, sum insured and cumulative bonus are the spec's. The policy's first")
	line("--     inception and the member's covered_since are the tranche's continuous_since.")
	line("--   * member_code is the printed member ID without its hyphens: the column takes capitals and")
	line("--     digits only.")
	line("--   * date_of_birth is the one the packet prints. A spec that prints none gets the date as many")
	line("--     years before the admission as its age, so the age at admission is the printed age. Those")
	line("--     members are marked below.")
	line("--   * A hospital's differential billing is the spec's answer. A hospital that isn't registered is")
	line("--     unknown to the engine (ADR 0019).")
	line("--")
	line("-- The policy tables hold one continuous-cover date per member and a cumulative bonus, so a scenario")
	line("-- with two tranches is skipped. Earlier use this year, of the sum insured or a sub-limit, is an")
	line("-- opening ledger entry (ADR 0024): it names the policy year and the member, and no claim. Its ID is")
	line("-- keyed by the scenario's ID and the entry's kind.")
	line("--")
	line("-- Seeded: %d scenarios and %d hospitals. Skipped: %d.", len(p.Scenarios), len(p.Hospitals), len(p.Skipped))
	for _, s := range p.Skipped {
		line("--   %s: %s", s.Scenario, s.Reason)
	}
	line("")
	if len(p.Scenarios) == 0 { // an INSERT with no rows isn't SQL
		return b.Bytes()
	}
	line("BEGIN;")

	line("")
	line("INSERT INTO policies (id, insurer_code, policy_number, product_code, wording_uin,")
	line("                      cover_type, first_inception_date)")
	line("VALUES")
	for i, s := range p.Scenarios {
		line("  ('%s', 'GODIGIT', %s, 'arogya-sanjeevani', %s, 'individual', DATE '%s')%s -- %s",
			s.PolicyID, sqlString(s.PolicyNumber), sqlString(s.WordingUIN), s.ContinuousSince, separator(i, len(p.Scenarios)), s.Scenario)
	}
	line("ON CONFLICT (id) DO NOTHING;")

	line("")
	line("INSERT INTO policy_periods (id, policy_id, starts_on, ends_on, sum_insured_paise, cumulative_bonus_paise)")
	line("VALUES")
	for i, s := range p.Scenarios {
		line("  ('%s', '%s', DATE '%s', DATE '%s', %d, %d)%s -- %s",
			s.PeriodID, s.PolicyID, s.PeriodStart, s.PeriodEnd, s.SumInsured, s.CumulativeBonus, separator(i, len(p.Scenarios)), s.Scenario)
	}
	line("ON CONFLICT (id) DO NOTHING;")

	line("")
	line("INSERT INTO members (id, policy_id, member_code, full_name, date_of_birth, relationship, covered_since)")
	line("VALUES")
	for i, s := range p.Scenarios {
		note := s.Scenario
		if s.BirthDerived {
			note += " (date of birth derived from the age)"
		}
		line("  ('%s', '%s', %s, %s, DATE '%s', 'self', DATE '%s')%s -- %s",
			s.MemberID, s.PolicyID, sqlString(s.MemberCode), sqlString(s.FullName), s.DateOfBirth, s.ContinuousSince, separator(i, len(p.Scenarios)), note)
	}
	line("ON CONFLICT (id) DO NOTHING;")

	var opening []SeededScenario
	for _, s := range p.Scenarios {
		if len(s.Opening) > 0 {
			opening = append(opening, s)
		}
	}
	if len(opening) > 0 {
		var n, i int
		for _, s := range opening {
			n += len(s.Opening)
		}
		line("")
		line("INSERT INTO ledger_entries (id, policy_id, policy_period_id, member_id, source, kind, amount_paise)")
		line("VALUES")
		for _, s := range opening {
			for _, e := range s.Opening {
				line("  ('%s', '%s', '%s', '%s', 'opening', %s, %d)%s -- %s",
					e.ID, s.PolicyID, s.PeriodID, s.MemberID, sqlString(e.Kind), e.Paise, separator(i, n), s.Scenario)
				i++
			}
		}
		line("ON CONFLICT (id) DO NOTHING;")
	}

	line("")
	line("INSERT INTO hospitals (id, registration, name, differential_billing)")
	line("VALUES")
	for i, h := range p.Hospitals {
		line("  ('%s', %s, %s, %s)%s -- %s",
			h.ID, sqlString(h.Registration), sqlString(h.Name), sqlString(h.DifferentialBilling), separator(i, len(p.Hospitals)), strings.Join(h.Scenarios, ", "))
	}
	line("ON CONFLICT (id) DO NOTHING;")

	line("")
	line("COMMIT;")
	return b.Bytes()
}

// separator ends row i of n in a VALUES list: a comma, except after the last.
func separator(i, n int) string {
	if i == n-1 {
		return ""
	}
	return ","
}

// sqlString quotes s as an SQL string literal.
func sqlString(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
