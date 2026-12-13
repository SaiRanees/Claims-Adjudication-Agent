// Command datagen renders the synthetic claim packets and their truth from
// the scenario specs (week 3, sessions 3 and 4):
//
//	go run ./cmd/datagen render [-specs dir] [-out dir] [-only id] [-check]
//	go run ./cmd/datagen golden-specs [-out dir]
//	go run ./cmd/datagen scenarios [-out dir] [-rewrite]
//	go run ./cmd/datagen fixtures [-out dir]
//	go run ./cmd/datagen split [-specs dir] [-file split.csv]
//	go run ./cmd/datagen seed [-specs dir] [-split split.csv] [-out db/seed/scenarios.sql] [-rewrite]
//	go run ./cmd/datagen upload [-specs dir] [-api url] [-token t] [-check-timeout d] [-withhold types] [-add types -claim id] <scenario>
//
// render writes each packet's PDFs and truth.json into <out>/<scenario>/.
// With -check it reads every page back with PDFium and runs the
// self-check. Rendered packets aren't committed; the specs are.
//
// golden-specs writes a spec for each golden case in evals/engine that has
// none, with the case's policy, cover and facts unchanged. It never
// overwrites a spec: specs are reviewed and committed like golden cases.
//
// scenarios writes the 60 seeded specs, ten for each of six claim types (the
// ninth and tenth with the six supporting documents of generator version 3),
// the same way: once, each checked to parse, render and adjudicate
// without a flag that would mean the generator erred. -rewrite writes all 60
// again after a deliberate change to the writer, so the change shows as a
// diff of the committed specs; it is never a way to edit one by hand.
//
// fixtures writes the specs in evals/extraction/fixtures once, the same way:
// packets for one behaviour each, in no half of split.csv, with cassettes of
// their own (week 5). Render one with -specs evals/extraction/fixtures.
//
// adversarial writes the 30 specs of the adversarial set (week 7, item 10),
// each with one planted problem and what should catch it, and the set's own
// split.csv, once: into evals/extraction/adversarial, apart from the
// scenarios and the dev half.
//
// degraded writes the degraded set's own split.csv once (week 8, session 3): 25 dev and 25 test
// scenarios, each to be drawn again as a bad scan or a phone photo.
//
// split appends to evals/extraction/split.csv each scenario it doesn't
// list yet, in the dev or the test half for good.
//
// seed writes db/seed/scenarios.sql once: the policy, policy year, member
// and hospital of each dev-half scenario whose cover the policy tables can
// hold, the opening ledger entries of its earlier use, and the scenarios it
// skipped, with the reason for each. It overwrites the file only with -rewrite.
//
// upload renders a scenario's packet and sends it through the public API as
// a submitter would: it creates the claim (with an idempotency key from the
// scenario and what its claim form prints), registers, PUTs and completes
// each file, waits for the worker's checks, submits, and prints the claim's
// ID. It needs `dev app`'s relay and worker, `dev seed`, and a token from
// `dev token submitter <subject>` in -token or $CLAIMS_API_TOKEN.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
)

// Exit statuses.
const (
	exitOK    = 0
	exitFail  = 1
	exitUsage = 2
)

const usage = `Usage:
  datagen render [-specs dir] [-out dir] [-only id] [-check]
      Render each scenario's PDFs and truth.json into <out>/<scenario>/
  datagen golden-specs [-out dir]
      Write a spec for each golden case that has none; never overwrites
  datagen scenarios [-out dir] [-rewrite]
      Write each seeded scenario spec that doesn't exist; -rewrite writes all 60 again
  datagen fixtures [-out dir]
      Write each fixture spec that doesn't exist (outside the scenarios and the split); never overwrites
  datagen degraded [-out dir]
      Write the degraded set's split.csv (25 dev and 25 test packets, picked by the rule in evals/extraction/degraded.go), once
  datagen adversarial [-out dir]
      Write each adversarial spec that doesn't exist and list it in the set's own split.csv
  datagen split [-specs dir] [-file split.csv]
      Append the scenarios the split file doesn't list; never changes a line
  datagen seed [-specs dir] [-split split.csv] [-out db/seed/scenarios.sql] [-rewrite]
      Write the dev half's policies, members, hospitals and opening ledger entries; -rewrite overwrites
  datagen upload [-specs dir] [-api url] [-token t] [-check-timeout d] [-withhold types] [-add types -claim id] <scenario>
      Put a seeded scenario's packet through the API as a submitter and print the claim's ID
  datagen claim [-specs dir] [-json] <scenario>
      Print the values the web page's form takes for a scenario's claim, and its files in order
`

// The default places, relative to the repository's root.
const (
	defaultSpecs = "evals/extraction/scenarios"
	defaultOut   = "out/packets"
)

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	var err error
	switch args[0] {
	case "render":
		err = render(ctx, args[1:], stdout, stderr)
	case "golden-specs":
		err = goldenSpecs(args[1:], stdout, stderr)
	case "scenarios":
		err = seededSpecs(args[1:], stdout, stderr)
	case "fixtures":
		err = fixtures(args[1:], stdout, stderr)
	case "adversarial":
		err = adversarialSpecs(args[1:], stdout, stderr)
	case "degraded":
		err = degradedList(args[1:], stdout, stderr)
	case "split":
		err = splitScenarios(args[1:], stdout, stderr)
	case "seed":
		err = seedScenarios(args[1:], stdout, stderr)
	case "upload":
		err = uploadScenario(ctx, args[1:], stdout, stderr)
	case "claim":
		err = claimScenario(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return exitOK
	default:
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	if errors.Is(err, flag.ErrHelp) || errors.Is(err, errUsage) {
		return exitUsage
	}
	if err != nil {
		fmt.Fprintln(stderr, "datagen:", err)
		return exitFail
	}
	return exitOK
}

var errUsage = errors.New("usage")

func render(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("render", flag.ContinueOnError)
	fs.SetOutput(stderr)
	specsDir := fs.String("specs", defaultSpecs, "directory of scenario specs")
	out := fs.String("out", defaultOut, "directory to write packets into")
	only := fs.String("only", "", "render only this scenario")
	check := fs.Bool("check", false, "read every page back with PDFium and run the self-check")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		fmt.Fprint(stderr, usage)
		return errUsage
	}
	specs, err := datagen.LoadSpecs(os.DirFS(*specsDir))
	if err != nil {
		return err
	}
	var pdfium *documents.PDFium
	if *check {
		if pdfium, err = documents.NewPDFium(documents.DefaultPDFiumConfig); err != nil {
			return err
		}
		defer func() { _ = pdfium.Close() }()
	}
	rendered := 0
	for _, s := range specs {
		if *only != "" && s.ID != *only {
			continue
		}
		p, err := datagen.Render(s)
		if err != nil {
			return fmt.Errorf("%s: %w", s.ID, err)
		}
		if pdfium != nil {
			if err := datagen.SelfCheck(ctx, pdfium, p); err != nil {
				return fmt.Errorf("%s: self-check: %w", s.ID, err)
			}
		}
		if err := datagen.WritePacket(*out, p); err != nil {
			return fmt.Errorf("%s: %w", s.ID, err)
		}
		rendered++
	}
	if *only != "" && rendered == 0 {
		return fmt.Errorf("no scenario %q in %s", *only, *specsDir)
	}
	checked := ""
	if *check {
		checked = ", each self-checked"
	}
	fmt.Fprintf(stdout, "rendered %d packets into %s%s\n", rendered, *out, checked)
	return nil
}
