package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
)

// defaultSeed is the scenario seed, relative to the repository's root.
const defaultSeed = "db/seed/scenarios.sql"

// seedScenarios writes the scenario seed once: the policy, policy year, member and hospital of
// each dev-half scenario whose cover the policy tables can hold, and the skipped scenarios with
// their reasons. It doesn't overwrite the file unless -rewrite is given, as the spec generators
// don't: a change to a spec, the split or the generator shows up as a failing test, and the file is
// regenerated on purpose, with -rewrite. The file is never edited by hand.
func seedScenarios(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("seed", flag.ContinueOnError)
	fs.SetOutput(stderr)
	specsDir := fs.String("specs", defaultSpecs, "directory of scenario specs")
	splitFile := fs.String("split", defaultSplit, "the split file")
	out := fs.String("out", defaultSeed, "the seed file to write")
	rewrite := fs.Bool("rewrite", false, "write the seed file again even if it exists, after a spec, the split or the generator changed")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		fmt.Fprint(stderr, usage)
		return errUsage
	}
	if _, err := os.Stat(*out); err == nil && !*rewrite {
		fmt.Fprintf(stdout, "%s exists; not overwritten (-rewrite writes it again)\n", *out)
		return nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	specs, err := datagen.LoadSpecs(os.DirFS(*specsDir))
	if err != nil {
		return err
	}
	src, err := os.ReadFile(*splitFile)
	if err != nil {
		return err
	}
	split, err := extraction.ParseSplit(src)
	if err != nil {
		return err
	}
	plan, err := extraction.DevSeedPlan(specs, split)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o750); err != nil {
		return err
	}
	if err := os.WriteFile(*out, plan.SQL(), 0o600); err != nil { //nolint:gosec // the developer's own -out flag
		return err
	}
	fmt.Fprintf(stdout, "wrote %s: %d scenarios and %d hospitals seeded, %d skipped\n",
		*out, len(plan.Scenarios), len(plan.Hospitals), len(plan.Skipped))
	return nil
}
