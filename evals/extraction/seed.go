package extraction

import (
	"fmt"
	"slices"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
)

// DevSeedPlan plans the policy-table seed (db/seed/scenarios.sql) for the dev half of the
// split: the specs of its scenarios, in the order given, each seeded or listed as skipped. A
// scenario the split lists but no spec describes is an error, so the seed can't quietly leave
// one out. The test half is never seeded: no claim for it runs through the workflow before a
// release.
func DevSeedPlan(specs []datagen.Spec, split []SplitEntry) (datagen.SeedPlan, error) {
	dev := map[string]bool{}
	for _, e := range split {
		if e.Half == HalfDev {
			dev[e.Scenario] = true
		}
	}
	var in []datagen.Spec
	for _, s := range specs {
		if dev[s.ID] {
			in = append(in, s)
			delete(dev, s.ID)
		}
	}
	if len(dev) > 0 {
		missing := make([]string, 0, len(dev))
		for id := range dev {
			missing = append(missing, id)
		}
		slices.Sort(missing)
		return datagen.SeedPlan{}, fmt.Errorf("seed: the split lists %d dev scenarios with no spec, the first %s", len(missing), missing[0])
	}
	return datagen.PlanSeed(in)
}
