package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/endtoend"
	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
)

// endtoendCommand runs the end-to-end eval on the dev half from the committed
// cassettes and writes its report; with --check it writes nothing and fails
// when the replay differs from the latest committed report, falls short of
// evals/thresholds-endtoend.yaml, or the thresholds aren't what that report
// makes: CI's End-to-end eval job. It never calls a model. ok is false when
// --check finds a difference.
func endtoendCommand(ctx context.Context, args []string, stdout, stderr io.Writer) (bool, error) {
	flags := flag.NewFlagSet("endtoend", flag.ContinueOnError)
	flags.SetOutput(stderr)
	check := flags.Bool("check", false, "replay and compare with the latest committed report; write nothing")
	cassettes := flags.String("cassettes", filepath.Join("evals", "extraction", "cassettes"), "the cassette directory")
	fixtures := flags.String("fixture-cassettes", filepath.Join("evals", "extraction", "fixtures", "cassettes"), "the fixtures' cassette directory")
	adversarial := flags.String("adversarial-cassettes", filepath.Join("evals", "extraction", "adversarial", "cassettes"), "the adversarial set's cassette directory")
	degraded := flags.String("degraded-cassettes", filepath.Join("evals", "extraction", "degraded", "cassettes"), "the degraded set's cassette directory")
	out := flags.String("out", endtoend.ReportDir, "where reports are written and the latest is read")
	thresholds := flags.String("thresholds", endtoend.ThresholdsPath, "the thresholds --check holds the replay to")
	release := flags.Bool("release", false, "the release run: the test half and the adversarial test half, live, once (ADR 0029)")
	estimate := flags.Bool("estimate", false, "with --release: print the calls it would make and the manifest it would write; no model call")
	maxUSD := flags.String("max-usd", "10", "with --release: stop the run at this many US dollars (the free tier's prices are $0)")
	store := flags.String("store", endtoend.ReleaseCassetteDir, "with --release: the answers' store")
	manifest := flags.String("manifest", endtoend.ReleaseManifestPath, "with --release: the manifest")
	releaseReports := flags.String("release-reports", endtoend.ReleaseReportDir, "with --release: where the one release report goes")
	devExtraction := flags.String("dev-extraction-reports", extraction.ReportDir, "with --release: the dev half's extraction reports, beside which the test figures sit")
	amend := flags.String("amend", "", "with --release: record HEAD as a fix made after the run started, saying why (needs --approved-in)")
	approvedIn := flags.String("approved-in", "", "with --amend: where Sai approved the fix in writing")
	if err := flags.Parse(args); err != nil {
		return false, errUsage
	}
	if flags.NArg() > 0 {
		return false, fmt.Errorf("%w: unexpected %q", errUsage, flags.Arg(0))
	}
	if !*release && (*estimate || *amend != "") {
		return false, fmt.Errorf("%w: --estimate and --amend belong to --release", errUsage)
	}
	if *release {
		micros, err := parseUSD(*maxUSD)
		if err != nil {
			return false, fmt.Errorf("%w: --max-usd: %w", errUsage, err)
		}
		return releaseCommand(ctx, releaseFlags{
			estimate: *estimate, check: *check, maxMicros: micros, store: *store, manifest: *manifest, reports: *releaseReports,
			devEndToEnd: *out, devExtraction: *devExtraction, amend: *amend, approvedIn: *approvedIn,
		}, stdout)
	}

	started := time.Now().UTC().Truncate(time.Second)
	var commit string
	var dirty bool
	var err error
	if !*check {
		// Read before anything is written, so the report's own files never mark
		// the tree dirty.
		if commit, dirty, err = gitState(ctx); err != nil {
			return false, err
		}
	}
	packets, err := extraction.PreparePackets(ctx, extraction.HalfDev, false)
	if err != nil {
		return false, err
	}
	pdfium, err := documents.NewPDFium(documents.DefaultPDFiumConfig)
	if err != nil {
		return false, err
	}
	defer func() { _ = pdfium.Close() }()
	res, err := endtoend.Run(ctx, *cassettes, *fixtures, *adversarial, *degraded, packets, pdfium)
	if err != nil {
		return false, err
	}
	rep := endtoend.NewReport(endtoend.RunInfo{
		StartedAt: started.Format(time.RFC3339), Commit: commit, Dirty: dirty,
		Seconds: int64(time.Since(started).Round(time.Second) / time.Second),
	}, res)
	summarizeEndToEnd(stdout, rep)

	if !*check {
		return true, writeEndToEndReport(stdout, *out, rep)
	}
	want, path, err := endtoend.LatestReport(*out)
	if err != nil {
		return false, err
	}
	diffs, err := endtoend.Differences(want, rep)
	if err != nil {
		return false, err
	}
	if len(diffs) > 0 {
		fmt.Fprintf(stdout, "the replay differs from %s:\n", filepath.ToSlash(path))
		for _, d := range diffs {
			fmt.Fprintln(stdout, "  "+d)
		}
		fmt.Fprintln(stdout, "a change that moves a number needs a fresh report from go run ./cmd/evalrunner endtoend, committed with it")
		return false, nil
	}
	fmt.Fprintf(stdout, "the replay reproduces %s\n", filepath.ToSlash(path))

	th, err := extraction.LoadThresholds(*thresholds)
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(stdout, "%s doesn't exist, so nothing holds the replay to a floor\n", filepath.ToSlash(*thresholds))
		return false, nil
	}
	if err != nil {
		return false, err
	}
	short, err := endtoend.CheckThresholds(th, rep)
	if err != nil {
		return false, err
	}
	if len(short) > 0 {
		fmt.Fprintf(stdout, "the replay falls short of %s:\n", filepath.ToSlash(*thresholds))
		for _, s := range short {
			fmt.Fprintln(stdout, "  "+s)
		}
		fmt.Fprintln(stdout, "never lower a threshold or a pinned denominator to make this pass: stop and report (CLAUDE.md, rule 9)")
		return false, nil
	}
	fmt.Fprintf(stdout, "the replay holds %s: %d pinned, %d floors, %d ceilings\n",
		filepath.ToSlash(*thresholds), len(th.Pinned), len(th.Floors), len(th.Ceilings))
	next, err := endtoend.GenerateThresholds(want)
	if err != nil {
		return false, fmt.Errorf("%s: %w", filepath.ToSlash(path), err)
	}
	if diffs := extraction.SameThresholds(next, th); len(diffs) > 0 {
		fmt.Fprintf(stdout, "%s isn't what %s makes:\n", filepath.ToSlash(*thresholds), filepath.Base(path))
		for _, d := range diffs {
			fmt.Fprintln(stdout, "  "+d)
		}
		fmt.Fprintln(stdout, "run go run ./cmd/evalrunner thresholds --eval endtoend, and report anything it refuses to write")
		return false, nil
	}
	return true, nil
}

func writeEndToEndReport(stdout io.Writer, dir string, rep endtoend.Report) error {
	name, err := rep.Name()
	if err != nil {
		return err
	}
	js, err := rep.JSON()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	for _, f := range []struct {
		ext string
		b   []byte
	}{{".json", js}, {".md", rep.Markdown()}} {
		path := filepath.Join(dir, name+f.ext)
		if err := os.WriteFile(path, f.b, 0o644); err != nil { //nolint:gosec // G306: a committed report, read by everyone
			return err
		}
		fmt.Fprintf(stdout, "wrote %s\n", filepath.ToSlash(path))
	}
	return nil
}

// summarizeEndToEnd prints each mode's headline numbers and the verdict.
func summarizeEndToEnd(w io.Writer, r endtoend.Report) {
	m := r.Metrics
	for _, mode := range endtoend.Modes {
		x := m.Modes[mode]
		fmt.Fprintf(w, "%-6s payable exact %d/%d (golden %d/%d), lines %d/%d, silent errors %d (%d ignoring incomplete_packet, %d strict), computed %d/%d, routed %d/%d, %d requests (%d its own)\n",
			mode, x.Payable.N, x.Payable.Of, x.GoldenPayable.N, x.GoldenPayable.Of, x.Lines.N, x.Lines.Of,
			x.SilentErrors, x.SilentErrorsIgnoringIncompletePacket, x.SilentErrorsStrict, x.Computed.N, x.Computed.Of, x.Routed.N, x.Routed.Of,
			x.Path.Requests, x.Own.Requests)
	}
	fmt.Fprintf(w, "fixtures %d/%d pass; %d cassette misses for the worker's jobs\n", m.FixturesPassed.N, m.FixturesPassed.Of, len(m.Misses))
	if a := m.Adversarial; a != nil {
		for _, mode := range endtoend.Modes {
			x := a.Modes[mode]
			fmt.Fprintf(w, "adversarial %-6s caught %d/%d, payable exact %d/%d, silent errors %d (%d strict)\n",
				mode, x.Caught.N, x.Caught.Of, x.Payable.N, x.Payable.Of, x.SilentErrors, x.SilentErrorsStrict)
		}
		fmt.Fprintf(w, "adversarial cassette misses: %d\n", a.MissCount)
	}
	if d := m.Degraded; d != nil {
		fmt.Fprintf(w, "degraded: page types %d/%d, parts %d/%d, line recall %d/%d, amounts exact %d/%d, wrong amounts %d (%d agreed by both passes, %d flagged, %d not reread)\n",
			d.Pages.N, d.Pages.Of, d.Parts.N, d.Parts.Of, d.LineRecall.N, d.LineRecall.Of, d.AmountExact.N, d.AmountExact.Of,
			d.WrongAmounts, d.WrongAmountsAgreed, d.WrongAmountsDisagreed, d.WrongAmountsNotReread)
		fmt.Fprintf(w, "degraded second passes: %d ranges, %d agreed, %d differed, %d unconfirmed; %d answer pairs, %d byte-identical\n",
			d.SecondPass.Ranges, d.SecondPass.Agreed, d.SecondPass.Differed, d.SecondPass.Unconfirmed, d.SecondPass.Pairs, d.SecondPass.ByteIdentical)
		for _, mode := range endtoend.Modes {
			x := d.Modes[mode]
			fmt.Fprintf(w, "degraded %-6s payable exact %d/%d (clean %d/%d), computed %d/%d (clean %d/%d), silent errors strict %d (clean %d)\n",
				mode, x.Degraded.Payable.N, x.Degraded.Payable.Of, x.Clean.Payable.N, x.Clean.Payable.Of, x.Degraded.Computed.N, x.Degraded.Computed.Of,
				x.Clean.Computed.N, x.Clean.Computed.Of, x.Degraded.SilentErrorsStrict, x.Clean.SilentErrorsStrict)
		}
		fmt.Fprintf(w, "degraded cassette misses: %d\n", d.MissCount)
	}
	fmt.Fprintf(w, "verdict: AGENT_MODE=%s (%s)\n", r.Verdict.Default, r.Verdict.Why)
}
