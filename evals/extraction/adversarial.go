package extraction

import (
	"embed"
	"io/fs"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
)

//go:embed adversarial/*.yaml
var adversarialFiles embed.FS

// Adversarial loads the adversarial set's specs (week 7, item 10), sorted by
// ID. Specs does not return them: the set has its own split.csv and is in
// neither half of the scenarios'.
func Adversarial() ([]datagen.Spec, error) {
	sub, err := fs.Sub(adversarialFiles, "adversarial")
	if err != nil {
		return nil, err
	}
	return datagen.LoadSpecs(sub)
}
