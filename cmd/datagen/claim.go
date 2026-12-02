package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
)

// claimScenario prints a scenario's create-claim values (datagen.ClaimValuesOf), for filling the
// web page's form from the packet that datagen render wrote, with the files in the order to
// pick them.
func claimScenario(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("claim", flag.ContinueOnError)
	fs.SetOutput(stderr)
	specsDir := fs.String("specs", defaultSpecs, "directory of scenario specs")
	asJSON := fs.Bool("json", false, "print the values as one JSON object")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		fmt.Fprint(stderr, usage)
		return errUsage
	}
	scenario := fs.Arg(0)
	specs, err := datagen.LoadSpecs(os.DirFS(*specsDir))
	if err != nil {
		return err
	}
	var spec *datagen.Spec
	for i := range specs {
		if specs[i].ID == scenario {
			spec = &specs[i]
		}
	}
	if spec == nil {
		return fmt.Errorf("no scenario %q in %s", scenario, *specsDir)
	}
	packet, err := datagen.Render(*spec)
	if err != nil {
		return fmt.Errorf("%s: %w", scenario, err)
	}
	v, err := datagen.ClaimValuesOf(*spec, packet)
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(stdout).Encode(v)
	}
	fmt.Fprintf(stdout, "Member ID:       %s\n", v.MemberID)
	fmt.Fprintf(stdout, "Admitted on:     %s\n", v.AdmittedOn)
	fmt.Fprintf(stdout, "Discharged on:   %s\n", v.DischargedOn)
	fmt.Fprintf(stdout, "Hospital:        %s\n", v.HospitalName)
	fmt.Fprintf(stdout, "Claimed amount:  %s (₹)\n", v.ClaimedAmount)
	fmt.Fprintf(stdout, "Files, in this order, from %s:\n", filepath.Join(defaultOut, scenario))
	for _, f := range v.Files {
		fmt.Fprintf(stdout, "  %s\n", f)
	}
	return nil
}
