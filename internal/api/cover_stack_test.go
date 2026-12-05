package api_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
)

// freshCover is a policy, policy year and member that belong to one test run. A claim the run
// finalizes writes ledger entries, which are never deleted and spend its policy year's cover
// (ADR 0024), so the tests that decide a claim make a year of their own each time instead of
// spending a seeded one. The rows are datagen's seed plan for the scenario: its policy year, sum
// insured, cumulative bonus, continuous cover, insured and earlier use, so the engine pays what
// the eval pays. Only the IDs and the policy number are new.
//
// The app role can only read the policy tables, so the rows are written as claims_owner, through
// TEST_OWNER_DATABASE_URL, which `go run ./cmd/dev test` fills from .env and CI sets.
type freshCover struct {
	Policy, Period, Member uuid.UUID
	// Cover is the year's sum insured and cumulative bonus, in paise.
	Cover int64
	owner *pgxpool.Pool
}

// newFreshCover writes a new policy, year and member for spec's scenario, with its opening
// ledger entries, and returns them.
func newFreshCover(t *testing.T, spec datagen.Spec) freshCover {
	t.Helper()
	url := os.Getenv("TEST_OWNER_DATABASE_URL")
	if url == "" {
		const msg = "TEST_OWNER_DATABASE_URL is not set; this test writes a policy year of its own as claims_owner"
		if os.Getenv("TEST_S3_REQUIRED") != "" {
			t.Fatal(msg)
		}
		t.Skip(msg)
	}
	plan, err := datagen.PlanSeed([]datagen.Spec{spec})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Scenarios) != 1 {
		t.Fatalf("%s can't be seeded: %v", spec.ID, plan.Skipped)
	}
	sc := plan.Scenarios[0]
	ctx := context.Background()
	owner, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal("connecting as claims_owner failed") // pgx's error would carry the URL
	}
	t.Cleanup(owner.Close)
	c := freshCover{Policy: newID(t), Period: newID(t), Member: newID(t), Cover: sc.SumInsured + sc.CumulativeBonus, owner: owner}

	number := "SYN-TEST-" + strings.ToUpper(strings.ReplaceAll(c.Policy.String(), "-", ""))
	c.inTx(t, func(tx pgx.Tx) {
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO policies (id, insurer_code, policy_number, product_code, wording_uin, cover_type, first_inception_date)
				VALUES ($1, 'GODIGIT', $2, 'arogya-sanjeevani', $3, 'individual', $4::date)`,
				[]any{c.Policy, number, sc.WordingUIN, sc.ContinuousSince.String()}},
			{`INSERT INTO policy_periods (id, policy_id, starts_on, ends_on, sum_insured_paise, cumulative_bonus_paise)
				VALUES ($1, $2, $3::date, $4::date, $5, $6)`,
				[]any{c.Period, c.Policy, sc.PeriodStart.String(), sc.PeriodEnd.String(), sc.SumInsured, sc.CumulativeBonus}},
			{`INSERT INTO members (id, policy_id, member_code, full_name, date_of_birth, relationship, covered_since)
				VALUES ($1, $2, $3, $4, $5::date, 'self', $6::date)`,
				[]any{c.Member, c.Policy, sc.MemberCode, sc.FullName, sc.DateOfBirth.String(), sc.ContinuousSince.String()}},
		} {
			if _, err := tx.Exec(ctx, q.sql, q.args...); err != nil {
				t.Fatalf("writing the test's policy year: %v", err)
			}
		}
		for _, e := range sc.Opening {
			c.openIn(t, tx, e.Kind, e.Paise)
		}
	})
	t.Logf("%s's policy year for this run: %s, cover %d paise", spec.ID, number, c.Cover)
	return c
}

// open adds an opening ledger entry to the year: earlier use from before the system, naming the
// year and the member and no claim.
func (c freshCover) open(t *testing.T, kind string, paise int64) {
	t.Helper()
	c.inTx(t, func(tx pgx.Tx) { c.openIn(t, tx, kind, paise) })
}

func (c freshCover) openIn(t *testing.T, tx pgx.Tx, kind string, paise int64) {
	t.Helper()
	if _, err := tx.Exec(context.Background(), `
		INSERT INTO ledger_entries (id, policy_id, policy_period_id, member_id, source, kind, amount_paise)
		VALUES ($1, $2, $3, $4, 'opening', $5, $6)`, newID(t), c.Policy, c.Period, c.Member, kind, paise); err != nil {
		t.Fatalf("writing an opening %s entry: %v", kind, err)
	}
}

// inTx runs write in one transaction as claims_owner, and commits it.
func (c freshCover) inTx(t *testing.T, write func(pgx.Tx)) {
	t.Helper()
	ctx := context.Background()
	tx, err := c.owner.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	write(tx)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func newID(t *testing.T) uuid.UUID {
	t.Helper()
	id, err := uuid.NewV7()
	if err != nil {
		t.Fatal(err)
	}
	return id
}
