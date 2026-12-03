package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/endtoend"
	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
)

// The evals thresholds writes for.
const (
	evalExtraction = "extraction"
	evalEndToEnd   = "endtoend"
)

// errLowered is thresholds the writer refuses to write because they would hold
// a run to less than the file does now. Nothing is written; a person decides.
var errLowered = errors.New("the new thresholds would hold a run to less than the committed ones: stop and report (CLAUDE.md, rule 9)")

// thresholdsCommand writes evals/thresholds.yaml from the latest committed
// report for the dev half, which it requires to have run on a clean tree; with
// --check it writes nothing and fails unless the file is what that report
// makes. It refuses to write anything that lowers a floor, raises a ceiling or
// changes a pinned denominator, and has no flag to override that. ok is false
// when --check finds a difference.
func thresholdsCommand(args []string, stdout, stderr io.Writer) (bool, error) {
	flags := flag.NewFlagSet("thresholds", flag.ContinueOnError)
	flags.SetOutput(stderr)
	check := flags.Bool("check", false, "fail unless the thresholds file is what the latest report makes; write nothing")
	eval := flags.String("eval", evalExtraction, "which eval's thresholds: extraction or endtoend")
	reports := flags.String("reports", "", "where the latest report is read (default: the eval's report directory)")
	file := flags.String("file", "", "the thresholds file (default: the eval's)")
	if err := flags.Parse(args); err != nil {
		return false, errUsage
	}
	if flags.NArg() > 0 {
		return false, fmt.Errorf("%w: unexpected %q", errUsage, flags.Arg(0))
	}

	if *reports == "" {
		*reports = map[string]string{evalExtraction: extraction.ReportDir, evalEndToEnd: endtoend.ReportDir}[*eval]
	}
	if *file == "" {
		*file = map[string]string{evalExtraction: extraction.ThresholdsPath, evalEndToEnd: endtoend.ThresholdsPath}[*eval]
	}
	var next extraction.Thresholds
	var path string
	var render func(extraction.Thresholds) ([]byte, error)
	switch *eval {
	case evalExtraction:
		latest, p, err := extraction.LatestReport(*reports, extraction.HalfDev)
		if err != nil {
			return false, err
		}
		path, render = p, func(t extraction.Thresholds) ([]byte, error) { return t.YAML() }
		if next, err = extraction.GenerateThresholds(latest); err != nil {
			return false, fmt.Errorf("%s: %w", filepath.ToSlash(path), err)
		}
	case evalEndToEnd:
		latest, p, err := endtoend.LatestReport(*reports)
		if err != nil {
			return false, err
		}
		path, render = p, endtoend.ThresholdsYAML
		if next, err = endtoend.GenerateThresholds(latest); err != nil {
			return false, fmt.Errorf("%s: %w", filepath.ToSlash(path), err)
		}
	default:
		return false, fmt.Errorf("%w: --eval %q, want %s or %s", errUsage, *eval, evalExtraction, evalEndToEnd)
	}
	prev, err := extraction.LoadThresholds(*file)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return false, err
	}

	if *check {
		if missing {
			return false, fmt.Errorf("%s doesn't exist: run go run ./cmd/evalrunner thresholds", filepath.ToSlash(*file))
		}
		diffs := extraction.SameThresholds(next, prev)
		if len(diffs) > 0 {
			fmt.Fprintf(stdout, "%s isn't what %s makes:\n", filepath.ToSlash(*file), filepath.Base(path))
			for _, d := range diffs {
				fmt.Fprintln(stdout, "  "+d)
			}
			return false, nil
		}
		fmt.Fprintf(stdout, "%s is what %s makes\n", filepath.ToSlash(*file), filepath.Base(path))
		return true, nil
	}

	if !missing {
		if reasons := extraction.NotLowered(prev, next); len(reasons) > 0 {
			fmt.Fprintf(stdout, "refusing to write %s from %s:\n", filepath.ToSlash(*file), filepath.Base(path))
			for _, r := range reasons {
				fmt.Fprintln(stdout, "  "+r)
			}
			return false, errLowered
		}
		if len(extraction.SameThresholds(next, prev)) == 0 {
			fmt.Fprintf(stdout, "%s is already what %s makes\n", filepath.ToSlash(*file), filepath.Base(path))
			return true, nil
		}
	}
	b, err := render(next)
	if err != nil {
		return false, err
	}
	if err := os.WriteFile(*file, b, 0o644); err != nil { //nolint:gosec // G306: a committed file, read by everyone
		return false, err
	}
	fmt.Fprintf(stdout, "wrote %s from %s: %d pinned, %d floors, %d ceilings, %d worker-job misses allowed\n",
		filepath.ToSlash(*file), filepath.Base(path), len(next.Pinned), len(next.Floors), len(next.Ceilings), next.MaxWorkerJobMisses)
	return true, nil
}

// holdsThresholds checks a replay against the thresholds file and prints each
// shortfall. A missing file is a failure, so deleting it can't open the gate.
func holdsThresholds(stdout io.Writer, file string, rep extraction.Report) (bool, error) {
	th, err := extraction.LoadThresholds(file)
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(stdout, "%s doesn't exist, so nothing holds the replay to a floor\n", filepath.ToSlash(file))
		return false, nil
	}
	if err != nil {
		return false, err
	}
	short, err := th.Check(rep)
	if err != nil {
		return false, err
	}
	if len(short) == 0 {
		fmt.Fprintf(stdout, "the replay holds %s: %d pinned, %d floors, %d ceilings\n",
			filepath.ToSlash(file), len(th.Pinned), len(th.Floors), len(th.Ceilings))
		return true, nil
	}
	fmt.Fprintf(stdout, "the replay falls short of %s:\n", filepath.ToSlash(file))
	for _, s := range short {
		fmt.Fprintln(stdout, "  "+s)
	}
	fmt.Fprintln(stdout, "never lower a threshold or a pinned denominator to make this pass: stop and report (CLAUDE.md, rule 9)")
	return false, nil
}
