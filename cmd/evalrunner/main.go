// Command evalrunner runs the evaluations. Week 2 has the rules engine's
// golden cases (evals/engine):
//
//	go run ./cmd/evalrunner engine
//	go run ./cmd/evalrunner explain evals/engine/golden/01-worked-example.yaml
//
// engine reports each golden case as pass, fail or unchecked, with every
// figure that differs for a failure, and ends with a count. It exits 1
// unless every case is checked and passing, so `go run ./cmd/dev golden`
// is M1's gate. A pass is evals/engine's Evaluate, the same definition the
// golden tests use.
//
// explain prints one claim's lines and adjustments laid out like the worked
// example in docs/plan/architecture.md. It reads any case file, checked or
// not, and compares nothing.
//
// Week 3 adds the extraction eval (evals/extraction):
//
//	go run ./cmd/evalrunner extraction           replay the dev half, write a report
//	go run ./cmd/evalrunner extraction --check   replay and compare with the latest report
//
// extraction renders the half's packets and runs preparation,
// classification, grouping, line-item extraction and the checks, the
// functions week 4's activities call, then scores them against the truth.
// It replays committed cassettes by default; --mode record or live calls
// Gemini (go run ./cmd/dev eval-extraction passes the key), refusing to
// start when the estimate is over --max-usd and stopping when the spending
// reaches it. The test half is not run from here: `endtoend --release` is the one way to send it, and it
// stores each answer (ADR 0029). Reports go to
// evals/reports/extraction as JSON and Markdown, named by date and commit.
// --check writes nothing, and fails when the replayed setup, metrics or
// misses differ from the latest committed report, or fall below
// evals/thresholds.yaml: CI's gate.
//
//	go run ./cmd/evalrunner thresholds           write evals/thresholds.yaml from the latest report
//	go run ./cmd/evalrunner thresholds --check   fail unless the file is what the latest report makes
//
// thresholds pins every denominator on the dev half, floors every score at
// its numerator and caps silent errors and the like, from a report that ran on
// a clean tree. It refuses to write thresholds that would lower a floor or
// change a pinned denominator (CLAUDE.md, rule 9).
//
// Week 5 adds the end-to-end eval (evals/endtoend):
//
//	go run ./cmd/evalrunner endtoend                        replay the dev half in both agent modes, write a report
//	go run ./cmd/evalrunner endtoend --check                replay and compare with the latest report and its thresholds
//	go run ./cmd/evalrunner thresholds --eval endtoend      write evals/thresholds-endtoend.yaml from the latest report
//
// endtoend takes every dev-half packet through the extraction, then the line
// classifier and, separately, the agent loop, the engine on the truth's cover
// and routing, from the committed cassettes only, and scores both modes on the
// same claims, with the two fixtures' pass-or-fail lines and the loop's verdict.
// Reports go to evals/reports/endtoend.
//
// Week 7 adds a read-only list for a prompt change:
//
//	go run ./cmd/evalrunner orphans
//
// orphans lists every cassette recorded under a prompt version models.yaml no
// longer selects, so a person can approve its deletion in the pull request
// (CLAUDE.md, rule 9). It deletes nothing.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/engine"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

// Exit statuses.
const (
	exitOK    = 0
	exitFail  = 1 // a case fails or is unchecked, or a command failed
	exitUsage = 2
)

const usage = `Usage:
  evalrunner engine                Report every golden case as pass, fail or unchecked
  evalrunner explain <case.yaml>   Lay out one claim's lines and adjustments
  evalrunner extraction [flags]    Run the extraction eval and write its report
      --mode replay|record|live    default replay
      --half dev                   the dev half (the test half is sent only by endtoend --release)
      --check                      replay, compare with the latest report, write nothing
      --max-usd N                  the cost cap for record and live, default 10
  evalrunner endtoend [--check]    Replay the end-to-end eval on the dev half, both agent modes, and write its report,
                                   or with --check compare with the latest report and its thresholds, writing nothing
  evalrunner endtoend --release [--estimate|--check|--amend WHY --approved-in WHERE]
                                   The release run (ADR 0029): the test half and the adversarial test half, live, each answer stored
                                   under evals/release/, resumed after a stop, scored only when nothing is missing, written once.
                                   --estimate prints the calls and the manifest, with no model call; --check replays the stored answers
  evalrunner thresholds [--eval extraction|endtoend] [--check]
                                   Write evals/thresholds.yaml (or thresholds-endtoend.yaml) from the latest dev report (a clean-tree run),
                                   or with --check fail unless the file is what that report makes
  evalrunner orphans               List the line_classifier and agent_loop cassettes of a prompt version models.yaml no longer
                                   selects, whole, for a person to approve; deletes nothing
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	var err error
	switch cmd := args[0]; {
	case cmd == "engine" && len(args) == 1:
		var ok bool
		if ok, err = engineReport(stdout); err == nil && !ok {
			return exitFail
		}
	case cmd == "explain" && len(args) == 2:
		err = explainFile(stdout, args[1])
	case cmd == "extraction":
		var ok bool
		ok, err = extractionCommand(context.Background(), args[1:], stdout, stderr)
		if errors.Is(err, errUsage) {
			fmt.Fprintln(stderr, "evalrunner:", err)
			fmt.Fprint(stderr, usage)
			return exitUsage
		}
		if err == nil && !ok {
			return exitFail
		}
	case cmd == "endtoend":
		var ok bool
		ok, err = endtoendCommand(context.Background(), args[1:], stdout, stderr)
		if errors.Is(err, errUsage) {
			fmt.Fprintln(stderr, "evalrunner:", err)
			fmt.Fprint(stderr, usage)
			return exitUsage
		}
		if err == nil && !ok {
			return exitFail
		}
	case cmd == "thresholds":
		var ok bool
		ok, err = thresholdsCommand(args[1:], stdout, stderr)
		if errors.Is(err, errUsage) {
			fmt.Fprintln(stderr, "evalrunner:", err)
			fmt.Fprint(stderr, usage)
			return exitUsage
		}
		if err == nil && !ok {
			return exitFail
		}
	case cmd == "orphans":
		var ok bool
		ok, err = orphansCommand(args[1:], stdout, stderr)
		if errors.Is(err, errUsage) {
			fmt.Fprintln(stderr, "evalrunner:", err)
			fmt.Fprint(stderr, usage)
			return exitUsage
		}
		if err == nil && !ok {
			return exitFail
		}
	case cmd == "help" || cmd == "-h" || cmd == "--help":
		fmt.Fprint(stdout, usage)
		return exitOK
	default:
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	if err != nil {
		fmt.Fprintln(stderr, "evalrunner:", err)
		return exitFail
	}
	return exitOK
}

// engineReport writes one line per golden case, its verdict and ID, with
// the figures that differ under each failure, then a count. ok is true only
// when every case is checked and passing.
func engineReport(w io.Writer) (ok bool, err error) {
	cases, err := engine.Cases()
	if err != nil {
		return false, err
	}
	reg, err := rulepacks.Registry()
	if err != nil {
		return false, err
	}
	checked, err := engine.Checked()
	if err != nil {
		return false, err
	}

	known := map[string]bool{}
	var nChecked, nPass, nFail, nUnchecked int
	for _, c := range cases {
		known[c.ID] = true
		o := engine.Evaluate(c, reg, checked)
		v := o.Verdict()
		line := fmt.Sprintf("%-9s  %s", v, c.ID)
		if v == engine.VerdictFail && !o.Checked {
			line += " (unchecked)"
		}
		fmt.Fprintln(w, line)
		if o.Checked {
			nChecked++
		}
		switch v {
		case engine.VerdictPass:
			nPass++
		case engine.VerdictUnchecked:
			nUnchecked++
		case engine.VerdictFail:
			nFail++
			if o.Err != nil {
				fmt.Fprintf(w, "           the engine couldn't run it: %v\n", o.Err)
			}
			for _, d := range o.Diffs {
				fmt.Fprintln(w, "           "+d.Describe("case", "engine"))
			}
			for _, d := range o.CheckedDiffs {
				fmt.Fprintln(w, "           "+d.Describe("checked", "case"))
			}
		}
	}

	// Checked rows for a case that doesn't exist mean the CSV and the case
	// files have drifted apart.
	var stray []string
	for id := range checked {
		if !known[id] {
			stray = append(stray, id)
		}
	}
	slices.Sort(stray)
	for _, id := range stray {
		fmt.Fprintf(w, "%-9s  %s: %s has rows for it, but no case file\n", engine.VerdictFail, id, engine.CSVPath)
	}

	summary := fmt.Sprintf("%d cases: %d checked, %d passing", len(cases), nChecked, nPass)
	if nFail > 0 {
		summary += fmt.Sprintf(", %d failing", nFail)
	}
	if nUnchecked > 0 {
		summary += fmt.Sprintf(", %d unchecked", nUnchecked)
	}
	if len(stray) > 0 {
		summary += fmt.Sprintf(", and checked rows for %d unknown cases", len(stray))
	}
	fmt.Fprintln(w, summary)
	return nFail == 0 && nUnchecked == 0 && len(stray) == 0, nil
}

// explainFile reads a case file, adjudicates it under the pack its policy
// period selects, and lays the result out.
func explainFile(w io.Writer, path string) error {
	src, err := os.ReadFile(path) //nolint:gosec // G703: the path is the developer's own argument, a case file to lay out.
	if err != nil {
		return err
	}
	id := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	c, err := engine.ParseCase(id, src)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	reg, err := rulepacks.Registry()
	if err != nil {
		return err
	}
	pack, err := reg.Select(c.Period, c.Facts.Admission)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	res, err := rules.Adjudicate(pack, c.Facts, c.Cover)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return explain(w, c, pack, res)
}
