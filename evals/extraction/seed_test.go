package extraction

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
)

// seedFile is the committed scenario seed, which `datagen seed` wrote once.
var seedFile = filepath.Join("..", "..", "db", "seed", "scenarios.sql")

func devSeedPlan(t *testing.T) datagen.SeedPlan {
	t.Helper()
	specs, err := Specs()
	if err != nil {
		t.Fatal(err)
	}
	split, err := Split()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := DevSeedPlan(specs, split)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// The seed file is the generator's output for the committed specs and split. If a spec, the
// split or the generator changes, this fails until the file is deleted and written again with
// `go run ./cmd/datagen seed`, so the file can't quietly drift from what the packets print.
func TestScenarioSeedMatchesTheSpecs(t *testing.T) {
	got, err := os.ReadFile(seedFile)
	if err != nil {
		t.Fatal(err)
	}
	got = bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n"))
	if want := devSeedPlan(t).SQL(); !bytes.Equal(got, want) {
		t.Fatalf("db/seed/scenarios.sql differs from the plan for the committed specs (%d bytes, want %d); delete it and run `go run ./cmd/datagen seed`", len(got), len(want))
	}
}

// Every dev scenario is seeded or listed as skipped, and no test-half scenario is touched.
func TestScenarioSeedCoversTheDevHalfOnly(t *testing.T) {
	plan := devSeedPlan(t)
	split, err := Split()
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(seedFile)
	if err != nil {
		t.Fatal(err)
	}
	seeded, listed := map[string]bool{}, map[string]bool{}
	for _, s := range plan.Scenarios {
		seeded[s.Scenario] = true
	}
	for _, s := range plan.Skipped {
		listed[s.Scenario] = true
	}
	dev := 0
	for _, e := range split {
		switch e.Half {
		case HalfDev:
			dev++
			if seeded[e.Scenario] == listed[e.Scenario] {
				t.Errorf("dev scenario %s is seeded %v and skipped %v, want exactly one", e.Scenario, seeded[e.Scenario], listed[e.Scenario])
			}
		case HalfTest:
			if seeded[e.Scenario] || listed[e.Scenario] || strings.Contains(string(src), e.Scenario) {
				t.Errorf("test scenario %s is in the seed", e.Scenario)
			}
		}
	}
	if len(plan.Scenarios)+len(plan.Skipped) != dev {
		t.Errorf("%d seeded and %d skipped, want %d dev scenarios in all", len(plan.Scenarios), len(plan.Skipped), dev)
	}
	// The acceptance test uploads this one, and it holds every week 3 document type.
	if !seeded["seeded-surgery-implant-03"] {
		t.Error("seeded-surgery-implant-03 isn't seeded")
	}
}
