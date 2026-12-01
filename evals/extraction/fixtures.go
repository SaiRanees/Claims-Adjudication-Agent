package extraction

import (
	"embed"
	"io/fs"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
)

// GroupFixture is the group of a fixture packet. A fixture is in neither the
// golden nor the seeded scenarios, in no half of split.csv, in no report and
// under no threshold; it has its own test and its own cassettes in
// fixtures/cassettes (week 5, session 1).
const GroupFixture = "fixture"

//go:embed fixtures/*.yaml
var fixtureFiles embed.FS

// Fixtures loads every fixture spec, sorted by ID. Specs does not return
// them.
func Fixtures() ([]datagen.Spec, error) {
	sub, err := fs.Sub(fixtureFiles, "fixtures")
	if err != nil {
		return nil, err
	}
	return datagen.LoadSpecs(sub)
}
