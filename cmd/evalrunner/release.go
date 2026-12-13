package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/endtoend"
	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm/gemini"
)

// releaseFlags are the flags of `endtoend --release` (ADR 0029).
type releaseFlags struct {
	estimate bool
	check    bool
	// maxMicros caps the run's spending; the free tier's prices are $0, so it only guards a model
	// that is no longer free.
	maxMicros     int64
	store         string
	manifest      string
	reports       string
	devEndToEnd   string
	devExtraction string
	// amend and approvedIn record a fix made after the run started, with the approval it needs.
	amend      string
	approvedIn string
}

// releaseCommand is the release run: the test half and the adversarial test half, live, each answer
// stored under evals/release/ before it is used, resumed after a stop, scored only when nothing is
// missing, written once. --estimate prints what it would ask and the manifest it would write, with
// no model call and no key. --check replays the stored answers and compares the latest release
// report. ok is false when a check finds a difference or the run isn't complete.
func releaseCommand(ctx context.Context, f releaseFlags, stdout io.Writer) (bool, error) {
	g := endtoend.ExecGit{}
	if f.amend != "" {
		return false, amendRelease(ctx, g, f, stdout)
	}
	if f.estimate {
		return estimateRelease(ctx, g, f, stdout)
	}
	done, err := endtoend.ReportExists(f.reports)
	if err != nil {
		return false, err
	}
	if f.check {
		return checkRelease(ctx, g, f, done, stdout)
	}
	if done {
		return false, endtoend.ErrReleaseDone
	}
	cfg, err := llm.DefaultConfig()
	if err != nil {
		return false, err
	}
	m, err := endtoend.ReadManifest(f.manifest)
	first := errors.Is(err, fs.ErrNotExist)
	if err != nil && !first {
		return false, err
	}
	if err := endtoend.CheckStart(ctx, g, first); err != nil {
		return false, err
	}
	if !first {
		if err := m.CheckResume(ctx, g, ".", cfg); err != nil {
			return false, err
		}
	}
	key := os.Getenv(modelKeyVar)
	if key == "" {
		return false, fmt.Errorf("%s isn't set: the release run is live, so it needs the key (stop the worker first)", modelKeyVar)
	}
	started := time.Now().UTC().Truncate(time.Second)
	in, err := prepareRelease(ctx)
	if err != nil {
		return false, err
	}
	lim, err := llm.NewLimiter(cfg.Limits(), filepath.Join("out", "llm-usage.json"))
	if err != nil {
		return false, err
	}
	dev, err := loadDevBaseline(f, "", "")
	if err != nil {
		return false, err
	}
	est, err := endtoend.EstimateRelease(ctx, cfg, in.packets, in.advPackets, f.store, lim, endtoend.DevLoopTurnsX100(dev.EndToEnd))
	if err != nil {
		return false, err
	}
	printReleaseEstimate(stdout, est, lim.Used(est.Model))
	if first {
		if m, err = endtoend.NewManifest(ctx, g, ".", cfg, started); err != nil {
			return false, err
		}
		if err := m.Write(f.manifest); err != nil {
			return false, err
		}
		fmt.Fprintf(stdout, "wrote %s: release commit %s, tree %s, %d frozen files\n", filepath.ToSlash(f.manifest), m.Commit, m.Tree, len(m.Files))
	}
	budget, err := llm.NewBudget(f.maxMicros)
	if err != nil {
		return false, err
	}
	p, err := gemini.New(ctx, key, gemini.Options{})
	if err != nil {
		return false, err
	}
	run, err := endtoend.RunRelease(ctx, endtoend.ReleaseOptions{
		Mode: llm.ModeRecord, Store: llm.NewCassetteStore(f.store), StoreDir: f.store, Provider: p, Limiter: lim, Budget: budget,
		Half: extraction.HalfTest, Packets: in.packets, AdvSpecs: in.advSpecs, AdvPackets: in.advPackets,
	})
	stored, serr := endtoend.ReadStore(f.store)
	if serr != nil {
		return false, serr
	}
	if err != nil {
		if extraction.StopErr(err) {
			fmt.Fprintf(stdout, "the run stopped: %v\n%d answers are stored under %s and nothing is scored. Commit them, and run it again when the limit has reset: it asks only for what is missing.\n",
				err, len(stored), filepath.ToSlash(f.store))
			return false, nil
		}
		return false, err
	}
	if !run.Complete {
		fmt.Fprintf(stdout, "the run isn't complete, so nothing is scored: %s.\n%d answers are stored under %s. Run it again: it asks only for what is missing.\n",
			strings.Join(run.Missing, "; "), len(stored), filepath.ToSlash(f.store))
		return false, nil
	}
	head, _, err := g.Head(ctx)
	if err != nil {
		return false, err
	}
	rep := releaseReport(run, m, stored, dev, endtoend.RunInfo{
		StartedAt: started.Format(time.RFC3339), Commit: head, Seconds: int64(time.Since(started).Round(time.Second) / time.Second),
	})
	summarizeEndToEnd(stdout, rep)
	return true, writeEndToEndReport(stdout, f.reports, rep)
}

// releaseInputs are the test half's packets and the adversarial test half's, rendered.
type releaseInputs struct {
	packets    []extraction.Packet
	advSpecs   []datagen.Spec
	advPackets []extraction.Packet
}

// prepareRelease renders the test half and the adversarial test half. Nothing else in the tool may.
func prepareRelease(ctx context.Context) (releaseInputs, error) {
	var in releaseInputs
	var err error
	if in.packets, err = extraction.PreparePackets(ctx, extraction.HalfTest, true); err != nil {
		return in, err
	}
	if in.advSpecs, err = extraction.AdversarialTest(); err != nil {
		return in, err
	}
	pdfium, err := documents.NewPDFium(documents.DefaultPDFiumConfig)
	if err != nil {
		return in, err
	}
	defer func() { _ = pdfium.Close() }()
	in.advPackets, err = extraction.PrepareAdversarialSpecs(ctx, pdfium, extraction.AdversarialTest)
	return in, err
}

// releaseReport is the release report: the run's figures, and what it adds.
func releaseReport(run endtoend.ReleaseRun, m endtoend.Manifest, stored []endtoend.StoredAnswer, dev endtoend.DevBaseline, info endtoend.RunInfo) endtoend.Report {
	rel := endtoend.BuildReleaseInfo(m, run, stored, dev)
	rep := endtoend.NewReport(info, run.Result)
	rep.Release = &rel
	return rep
}

// loadDevBaseline reads the dev half's end-to-end and extraction reports: the latest of each, or
// the named ones when a check replays a report that named them.
func loadDevBaseline(f releaseFlags, endName, extName string) (endtoend.DevBaseline, error) {
	var out endtoend.DevBaseline
	if endName == "" {
		r, path, err := endtoend.LatestReport(f.devEndToEnd)
		if err != nil {
			return out, err
		}
		out.EndToEnd, out.EndToEndName = r.Metrics, strings.TrimSuffix(filepath.Base(path), ".json")
	} else {
		b, err := os.ReadFile(filepath.Join(f.devEndToEnd, endName+".json"))
		if err != nil {
			return out, err
		}
		r, err := endtoend.ParseReport(b)
		if err != nil {
			return out, err
		}
		out.EndToEnd, out.EndToEndName = r.Metrics, endName
	}
	if extName == "" {
		r, path, err := extraction.LatestReport(f.devExtraction, extraction.HalfDev)
		if err != nil {
			return out, err
		}
		out.Extraction, out.ExtractionName = r.Metrics, strings.TrimSuffix(filepath.Base(path), ".json")
	} else {
		b, err := os.ReadFile(filepath.Join(f.devExtraction, extName+".json"))
		if err != nil {
			return out, err
		}
		r, err := extraction.ParseReport(b)
		if err != nil {
			return out, err
		}
		out.Extraction, out.ExtractionName = r.Metrics, extName
	}
	return out, nil
}

// estimateRelease prints what the run would ask and the manifest it would write, with no model call
// and no key.
func estimateRelease(ctx context.Context, g endtoend.Git, f releaseFlags, stdout io.Writer) (bool, error) {
	cfg, err := llm.DefaultConfig()
	if err != nil {
		return false, err
	}
	in, err := prepareRelease(ctx)
	if err != nil {
		return false, err
	}
	lim, err := llm.NewLimiter(cfg.Limits(), filepath.Join("out", "llm-usage.json"))
	if err != nil {
		return false, err
	}
	dev, err := loadDevBaseline(f, "", "")
	if err != nil {
		return false, err
	}
	est, err := endtoend.EstimateRelease(ctx, cfg, in.packets, in.advPackets, f.store, lim, endtoend.DevLoopTurnsX100(dev.EndToEnd))
	if err != nil {
		return false, err
	}
	printReleaseEstimate(stdout, est, lim.Used(est.Model))
	done, err := endtoend.ReportExists(f.reports)
	if err != nil {
		return false, err
	}
	if done {
		fmt.Fprintf(stdout, "a release report exists in %s: a run would be refused\n", filepath.ToSlash(f.reports))
	}
	dirty, err := g.Dirty(ctx)
	if err != nil {
		return false, err
	}
	fmt.Fprintf(stdout, "uncommitted files: %d\n", len(dirty))
	now, err := endtoend.NewManifest(ctx, g, ".", cfg, time.Now())
	if err != nil {
		return false, err
	}
	b, err := json.MarshalIndent(now, "", "  ")
	if err != nil {
		return false, err
	}
	fmt.Fprintf(stdout, "the manifest a first run would write to %s now (its release commit is this one; a squash merge gives main a new commit with this tree, and the first run records that):\n%s\n",
		filepath.ToSlash(f.manifest), b)
	return true, nil
}

func printReleaseEstimate(w io.Writer, e endtoend.ReleaseEstimate, usedToday int) {
	fmt.Fprintf(w, "release estimate for %d test claims and %d adversarial test claims, on %s (%d requests a day, %d used today, %d answers already stored):\n",
		e.Claims, e.AdversarialClaims, e.Model, e.DailyCap, usedToday, e.Stored)
	fmt.Fprintf(w, "  exact: %d requests for pages, bill ranges and discharge summaries not yet stored (first attempts only), and %d for the line classifier (one a claim)\n",
		e.ExtractionCalls, e.ClassifierCalls)
	fmt.Fprintf(w, "  projected: the loop at %d.%02d requests a claim (the dev half's average) is %d; at the turn limit of %d it is at most %d\n",
		e.TurnsPerClaimX100/100, e.TurnsPerClaimX100%100, e.LoopTypical, e.MaxTurns, e.LoopWorst)
	fmt.Fprintf(w, "  in all: about %d requests (%d quota days), at most about %d (%d quota days); re-asks and re-extractions come on top\n",
		e.Typical(), e.Days(e.Typical()), e.Worst(), e.Days(e.Worst()))
}

// checkRelease replays the stored answers, with no key, and compares the latest release report.
func checkRelease(ctx context.Context, g endtoend.Git, f releaseFlags, done bool, stdout io.Writer) (bool, error) {
	if !done {
		return false, fmt.Errorf("no release report in %s: there is nothing to check", filepath.ToSlash(f.reports))
	}
	cfg, err := llm.DefaultConfig()
	if err != nil {
		return false, err
	}
	m, err := endtoend.ReadManifest(f.manifest)
	if err != nil {
		return false, err
	}
	if err := m.CheckResume(ctx, g, ".", cfg); err != nil {
		return false, err
	}
	want, path, err := endtoend.LatestReport(f.reports)
	if err != nil {
		return false, err
	}
	if want.Release == nil {
		return false, fmt.Errorf("%s isn't a release report", filepath.ToSlash(path))
	}
	in, err := prepareRelease(ctx)
	if err != nil {
		return false, err
	}
	dev, err := loadDevBaseline(f, want.Release.DevReport, want.Release.DevExtractionReport)
	if err != nil {
		return false, err
	}
	run, err := endtoend.RunRelease(ctx, endtoend.ReleaseOptions{
		Mode: llm.ModeReplay, Store: llm.NewCassetteStore(f.store), StoreDir: f.store,
		Half: extraction.HalfTest, Packets: in.packets, AdvSpecs: in.advSpecs, AdvPackets: in.advPackets,
	})
	if err != nil {
		return false, err
	}
	if !run.Complete {
		fmt.Fprintf(stdout, "the stored answers don't cover the run: %s\n", strings.Join(run.Missing, "; "))
		return false, nil
	}
	stored, err := endtoend.ReadStore(f.store)
	if err != nil {
		return false, err
	}
	got := releaseReport(run, m, stored, dev, want.Run)
	diffs, err := endtoend.Differences(want, got)
	if err != nil {
		return false, err
	}
	if len(diffs) > 0 {
		fmt.Fprintf(stdout, "the replay differs from %s:\n", filepath.ToSlash(path))
		for _, d := range diffs {
			fmt.Fprintln(stdout, "  "+d)
		}
		return false, nil
	}
	fmt.Fprintf(stdout, "the replay of %d stored answers reproduces %s\n", len(stored), filepath.ToSlash(path))
	return true, nil
}

// amendRelease records a fix made after the run started: HEAD becomes an amendment of the manifest,
// with the frozen files as they stand and the written approval it needs (decide-first item 11).
func amendRelease(ctx context.Context, g endtoend.Git, f releaseFlags, stdout io.Writer) error {
	if strings.TrimSpace(f.approvedIn) == "" {
		return fmt.Errorf("%w: --amend needs --approved-in, where Sai approved the fix in writing", errUsage)
	}
	cfg, err := llm.DefaultConfig()
	if err != nil {
		return err
	}
	m, err := endtoend.ReadManifest(f.manifest)
	if err != nil {
		return err
	}
	if err := endtoend.CheckStart(ctx, g, false); err != nil {
		return err
	}
	head, _, err := g.Head(ctx)
	if err != nil {
		return err
	}
	files, err := endtoend.FrozenFiles(".", cfg)
	if err != nil {
		return err
	}
	m.Amendments = append(m.Amendments, endtoend.Amendment{Commit: head, Why: f.amend, ApprovedIn: f.approvedIn, Files: files})
	if err := m.Write(f.manifest); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "recorded %s as an amendment of %s: %s\n", head, filepath.ToSlash(f.manifest), f.amend)
	return nil
}
