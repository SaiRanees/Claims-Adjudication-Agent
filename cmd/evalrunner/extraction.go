package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm/gemini"
)

// modelKeyVar is the model provider's key, which `go run ./cmd/dev
// eval-extraction` passes from .env for a record or live run only.
const modelKeyVar = "GEMINI_API_KEY"

// errUsage is a command line the extraction command refuses before doing
// anything.
var errUsage = errors.New("usage")

// extractionOptions are the extraction command's flags.
type extractionOptions struct {
	mode      llm.Mode
	half      string
	release   bool
	check     bool
	maxMicros int64
	cassettes string
	out       string
	// thresholds is the file --check holds the replay to.
	thresholds string
}

func parseExtraction(args []string, stderr io.Writer) (extractionOptions, error) {
	fs := flag.NewFlagSet("extraction", flag.ContinueOnError)
	fs.SetOutput(stderr)
	mode := fs.String("mode", string(llm.ModeReplay), "replay, record or live")
	half := fs.String("half", extraction.HalfDev, "dev or test")
	release := fs.Bool("release", false, "allow the test half, in live mode only")
	check := fs.Bool("check", false, "replay and compare with the latest committed report; write nothing")
	maxUSD := fs.String("max-usd", "10", "refuse, or stop, a record or live run at this many US dollars")
	cassettes := fs.String("cassettes", filepath.Join("evals", "extraction", "cassettes"), "the cassette directory")
	out := fs.String("out", extraction.ReportDir, "where reports are written and the latest is read")
	thresholds := fs.String("thresholds", extraction.ThresholdsPath, "the thresholds --check holds the replay to")
	if err := fs.Parse(args); err != nil {
		return extractionOptions{}, errUsage
	}
	o := extractionOptions{half: *half, release: *release, check: *check, cassettes: *cassettes, out: *out, thresholds: *thresholds}
	var err error
	if fs.NArg() > 0 {
		return o, fmt.Errorf("%w: unexpected %q", errUsage, fs.Arg(0))
	}
	if o.mode, err = llm.ParseMode(*mode); err != nil {
		return o, fmt.Errorf("%w: %w", errUsage, err)
	}
	if o.maxMicros, err = parseUSD(*maxUSD); err != nil {
		return o, fmt.Errorf("%w: --max-usd: %w", errUsage, err)
	}
	switch {
	case o.half == extraction.HalfTest && !o.release:
		return o, fmt.Errorf("%w: %w", errUsage, extraction.ErrTestHalf)
	case o.half != extraction.HalfDev && o.half != extraction.HalfTest:
		return o, fmt.Errorf("%w: --half %q, want dev or test", errUsage, o.half)
	case o.half == extraction.HalfTest && o.mode != llm.ModeLive:
		// No cassette is ever written or read for the test half.
		return o, fmt.Errorf("%w: the test half runs only in live mode", errUsage)
	case o.check && o.mode != llm.ModeReplay:
		return o, fmt.Errorf("%w: --check replays", errUsage)
	}
	return o, nil
}

// parseUSD reads a positive amount of US dollars, such as 10 or 2.50, into
// micros, with no floating point.
func parseUSD(s string) (int64, error) {
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" || len(frac) > 6 || strings.HasPrefix(whole, "-") || strings.HasPrefix(whole, "+") {
		return 0, fmt.Errorf("%q isn't an amount of dollars", s)
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || w > 1_000_000 {
		return 0, fmt.Errorf("%q isn't an amount of dollars up to a million", s)
	}
	f := int64(0)
	if frac != "" {
		if f, err = strconv.ParseInt(frac+strings.Repeat("0", 6-len(frac)), 10, 64); err != nil || f < 0 {
			return 0, fmt.Errorf("%q isn't an amount of dollars", s)
		}
	}
	if m := w*1_000_000 + f; m > 0 {
		return m, nil
	}
	return 0, fmt.Errorf("%q: the cap must be more than nothing", s)
}

// extractionCommand runs the extraction eval. ok is false when --check
// finds a difference.
func extractionCommand(ctx context.Context, args []string, stdout, stderr io.Writer) (bool, error) {
	o, err := parseExtraction(args, stderr)
	if err != nil {
		return false, err
	}
	started := time.Now().UTC().Truncate(time.Second)
	var commit string
	var dirty bool
	if !o.check {
		// Read before anything is written, so the report's own files never
		// mark the tree dirty.
		if commit, dirty, err = gitState(ctx); err != nil {
			return false, err
		}
	}
	cfg, err := llm.DefaultConfig()
	if err != nil {
		return false, err
	}
	setup, err := extraction.NewSetup(cfg, o.half)
	if err != nil {
		return false, err
	}
	packets, err := extraction.PreparePackets(ctx, o.half, o.release)
	if err != nil {
		return false, err
	}

	log := &extraction.CallLog{}
	opts := llm.Options{Mode: o.mode, Config: cfg, Observe: log.Observe}
	var budget *llm.Budget
	var estimate *extraction.Estimate
	if o.mode != llm.ModeLive {
		opts.Cassettes = llm.NewCassetteStore(o.cassettes)
	}
	if o.mode != llm.ModeReplay {
		key := os.Getenv(modelKeyVar)
		if key == "" {
			return false, fmt.Errorf("%s isn't set; run go run ./cmd/dev eval-extraction --mode %s", modelKeyVar, o.mode)
		}
		lim, err := llm.NewLimiter(cfg.Limits(), filepath.Join("out", "llm-usage.json"))
		if err != nil {
			return false, err
		}
		e, err := extraction.EstimateRun(ctx, cfg, packets, opts.Cassettes, lim)
		if err != nil {
			return false, err
		}
		estimate = &e
		fmt.Fprintf(stdout, "estimate, first attempts only: %s at most, against a cap of %s\n", dollars(e.CostMicros), dollars(o.maxMicros))
		for _, c := range e.Calls {
			fmt.Fprintf(stdout, "  %s: %d calls, %d of %d left today\n", c.Model, c.Calls, c.DailyLeft, c.DailyCap)
		}
		if e.CostMicros > o.maxMicros {
			return false, fmt.Errorf("the estimate, %s, is over --max-usd %s", dollars(e.CostMicros), dollars(o.maxMicros))
		}
		if over := e.OverDaily(); len(over) > 0 {
			if o.mode == llm.ModeLive {
				return false, fmt.Errorf("a live run needs %d calls to %s, and %d are left today", over[0].Calls, over[0].Model, over[0].DailyLeft)
			}
			fmt.Fprintf(stdout, "%s has fewer calls left today than the run needs; it stops at the limit, and the next run continues\n", over[0].Model)
		}
		if budget, err = llm.NewBudget(o.maxMicros); err != nil {
			return false, err
		}
		p, err := gemini.New(ctx, key, gemini.Options{})
		if err != nil {
			return false, err
		}
		opts.Provider, opts.Limiter, opts.Budget = p, lim, budget
	}
	client, err := llm.NewClient(opts)
	if err != nil {
		return false, err
	}

	res, err := extraction.Evaluate(ctx, client, cfg, log, packets)
	if err != nil {
		if extraction.StopErr(err) {
			return false, fmt.Errorf("the run stopped, and writes no report: %w; every cassette written stays, and the next run continues", err)
		}
		return false, err
	}
	rep := extraction.Report{
		Format: extraction.ReportFormat,
		Run: extraction.RunInfo{
			StartedAt: started.Format(time.RFC3339), Commit: commit, Dirty: dirty, Mode: string(o.mode),
			Seconds: int64(time.Since(started).Round(time.Second) / time.Second), Estimate: estimate,
			Latency: res.Latency,
		},
		Setup: setup, Metrics: res.Metrics,
	}
	if rep.Run.Latency == nil {
		rep.Run.Latency = []extraction.Latency{}
	}
	if budget != nil {
		rep.Run.MaxUSDMicros, rep.Run.SpentMicros = o.maxMicros, budget.Spent()
	}
	summarize(stdout, rep)

	if o.check {
		want, path, err := extraction.LatestReport(o.out, o.half)
		if err != nil {
			return false, err
		}
		diffs, err := extraction.Differences(want, rep)
		if err != nil {
			return false, err
		}
		if len(diffs) > 0 {
			fmt.Fprintf(stdout, "the replay differs from %s:\n", filepath.ToSlash(path))
			for _, d := range diffs {
				fmt.Fprintln(stdout, "  "+d)
			}
			fmt.Fprintln(stdout, "a change that moves a number needs a fresh report from go run ./cmd/evalrunner extraction, committed with it")
			return false, nil
		}
		fmt.Fprintf(stdout, "the replay reproduces %s\n", filepath.ToSlash(path))
		// A replay that reproduces a poor report still has to hold the thresholds, which
		// a fresh report can't lower, and the thresholds have to be what the latest
		// report makes, so neither can drift from the other.
		held, err := holdsThresholds(stdout, o.thresholds, rep)
		if err != nil {
			return false, err
		}
		next, err := extraction.GenerateThresholds(want)
		if err != nil {
			return false, fmt.Errorf("%s: %w", filepath.ToSlash(path), err)
		}
		th, err := extraction.LoadThresholds(o.thresholds)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil // holdsThresholds said so
		}
		if err != nil {
			return false, err
		}
		if diffs := extraction.SameThresholds(next, th); len(diffs) > 0 {
			fmt.Fprintf(stdout, "%s isn't what %s makes:\n", filepath.ToSlash(o.thresholds), filepath.Base(path))
			for _, d := range diffs {
				fmt.Fprintln(stdout, "  "+d)
			}
			fmt.Fprintln(stdout, "run go run ./cmd/evalrunner thresholds, and report anything it refuses to write")
			return false, nil
		}
		return held, nil
	}
	return true, writeReport(stdout, o.out, rep)
}

func writeReport(stdout io.Writer, dir string, rep extraction.Report) error {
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

// summarize prints the run's headline numbers.
func summarize(w io.Writer, r extraction.Report) {
	m := r.Metrics
	c := m.Classification[extraction.GroupAll]
	l := m.Lines[extraction.GroupAll]
	fmt.Fprintf(w, "%d packets, %d pages: types %d/%d, parts %d/%d, checklist %d/%d\n",
		m.Packets[extraction.GroupAll], c.Pages, c.Types.N, c.Types.Of, c.Parts.N, c.Parts.Of, c.Checklist.N, c.Checklist.Of)
	fmt.Fprintf(w, "%d bills: lines recall %d/%d, precision %d/%d, adding up %d/%d, %d silent errors\n",
		l.Bills, l.Recall.N, l.Recall.Of, l.Precision.N, l.Precision.Of, l.AddUp.N, l.AddUp.Of, l.SilentErrors)
	f := m.Facts[extraction.GroupAll]
	exact, printed, invented := 0, 0, 0
	for _, r := range f.Fields {
		exact += r.N
		printed += r.Of
	}
	for _, n := range f.Invented {
		invented += n
	}
	fmt.Fprintf(w, "%d discharge summaries: fields exact %d/%d, %d invented, %d silent errors\n",
		f.Summaries, exact, printed, invented, f.SilentErrors)
	if cmp := m.Comparison; cmp != nil {
		state := "complete"
		if cmp.Partial {
			state = "partial"
		}
		fmt.Fprintf(w, "comparison on %d of %d bills (%s)\n", cmp.Answered, cmp.Bills, state)
	}
	fmt.Fprintf(w, "%d cassette misses\n", len(m.Misses))
}

func dollars(micros int64) string { return fmt.Sprintf("$%d.%06d", micros/1_000_000, micros%1_000_000) }

// gitState is HEAD's commit and whether the tree has changes, from git:
// `go run` doesn't stamp VCS information into the build.
func gitState(ctx context.Context) (string, bool, error) {
	head, err := exec.CommandContext(ctx, "git", "rev-parse", "HEAD").Output()
	if err != nil {
		return "", false, fmt.Errorf("git rev-parse HEAD: %w", err)
	}
	status, err := exec.CommandContext(ctx, "git", "status", "--porcelain").Output()
	if err != nil {
		return "", false, fmt.Errorf("git status: %w", err)
	}
	return strings.TrimSpace(string(head)), len(strings.TrimSpace(string(status))) > 0, nil
}
