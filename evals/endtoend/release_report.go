package endtoend

import (
	"fmt"
	"slices"
	"strings"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
)

// The release report (ADR 0029): the end-to-end report of the test half, with what the plan asks it
// to say about itself. It is written once, by the run, to evals/reports/release/, and never read by
// any threshold or by the dev half's check.

// The success targets of docs/plan/architecture.md, in percent.
const (
	TargetPayablePercent  = 95
	TargetCategoryPercent = 92
)

// ReleaseInfo is what a release report adds to an end-to-end report.
type ReleaseInfo struct {
	// Manifest is what the run froze, and the amendments it was allowed after it started.
	Manifest ReleaseManifest `json:"manifest"`
	// Answers are the stored answers the report was made from, the days they were recorded and the
	// model versions that gave them.
	Answers       int          `json:"answers"`
	Days          []ReleaseDay `json:"days"`
	ModelVersions []string     `json:"model_versions"`
	// Extraction and LoopClassifier are the test half's extraction figures and the loop's categories;
	// Dev is the dev half's end-to-end metrics and DevExtraction its extraction metrics, from the
	// reports named beside them, so every test figure has the dev figure beside it.
	Extraction          extraction.Metrics               `json:"extraction"`
	LoopClassifier      map[string]extraction.Classifier `json:"loop_classifier"`
	DevReport           string                           `json:"dev_report"`
	Dev                 Metrics                          `json:"dev"`
	DevExtraction       extraction.Metrics               `json:"dev_extraction"`
	DevExtractionReport string                           `json:"dev_extraction_report"`
	// NotMeasured and Caveats are said in the report's own words.
	NotMeasured []string `json:"not_measured"`
	Caveats     []string `json:"caveats"`
}

// ReleaseManifest is the manifest's summary in a report.
type ReleaseManifest struct {
	Commit           string      `json:"commit"`
	Tree             string      `json:"tree"`
	StartedAt        string      `json:"started_at"`
	GeneratorVersion string      `json:"generator_version"`
	FrozenFiles      int         `json:"frozen_files"`
	Amendments       []Amendment `json:"amendments"`
}

// ReleaseDay is the answers recorded on one UTC date.
type ReleaseDay struct {
	Date    string `json:"date"`
	Answers int    `json:"answers"`
}

// DevBaseline is the dev half's latest reports, which the release report sets beside the test half's.
type DevBaseline struct {
	EndToEndName   string
	EndToEnd       Metrics
	ExtractionName string
	Extraction     extraction.Metrics
}

// ruleOfThree is the rate under which n claims with none wrong probably leave the truth, in whole
// percent, rounded: 3 over n.
func ruleOfThree(n int) int {
	if n <= 0 {
		return 100
	}
	return (300 + n/2) / n
}

// BuildReleaseInfo assembles what the report says besides the figures.
func BuildReleaseInfo(m Manifest, run ReleaseRun, stored []StoredAnswer, dev DevBaseline) ReleaseInfo {
	days := map[string]int{}
	versions := map[string]bool{}
	for _, a := range stored {
		if len(a.RecordedAt) >= 10 {
			days[a.RecordedAt[:10]]++
		}
		if a.ModelVersion != "" {
			versions[a.ModelVersion] = true
		}
	}
	info := ReleaseInfo{
		Manifest: ReleaseManifest{Commit: m.Commit, Tree: m.Tree, StartedAt: m.StartedAt, GeneratorVersion: m.GeneratorVersion,
			FrozenFiles: len(m.Files), Amendments: append([]Amendment{}, m.Amendments...)},
		Answers: len(stored), Days: []ReleaseDay{}, ModelVersions: []string{},
		Extraction: run.Extraction, LoopClassifier: run.LoopClassifier,
		DevReport: dev.EndToEndName, Dev: dev.EndToEnd, DevExtraction: dev.Extraction, DevExtractionReport: dev.ExtractionName,
	}
	for _, d := range slices.Sorted(func(yield func(string) bool) {
		for k := range days {
			if !yield(k) {
				return
			}
		}
	}) {
		info.Days = append(info.Days, ReleaseDay{Date: d, Answers: days[d]})
	}
	for v := range versions {
		info.ModelVersions = append(info.ModelVersions, v)
	}
	slices.Sort(info.ModelVersions)
	n := run.Result.Metrics.Claims
	info.NotMeasured = []string{
		"Latency (p50 and p95 for a 30-page packet): not measured. The free tier's rate limits set the time a run takes, so any figure would measure the limiter, not the system. Requests and tokens per claim are reported instead.",
		"Cost per claim: not measured. Every price on the free tier is $0, so the dollar figures are zero by construction. Tokens per claim are the honest measure.",
	}
	info.Caveats = []string{
		fmt.Sprintf("%d claims with no silent error would show a true rate probably under about %d%% (the rule of three), not zero.", n, ruleOfThree(n)),
		"The 30 golden packets of the test half are not held out from the engine, which was built against all 52 golden cases; only the model's reading of them is new.",
		"The seeded claims come from the same generator and templates as the dev half's, so they test the model on new draws, not on new kinds of document.",
		"The four ICU specs of the test half had their truth corrected on 6 December 2026 (ADR 0010, Definition 24's reading), before any model saw them.",
		"Every claim still goes to a person; nothing is auto-finalized. A silent error here is a wrong payable with no reason to look at it.",
		"Nothing was tuned on this half, and the run isn't repeated to improve a number (ADR 0029).",
	}
	return info
}

// groupExact is the claims exact in each group, from a mode's claim lines.
func groupExact(lines []ClaimLine) (golden, seeded Ratio) {
	for _, c := range lines {
		r := &seeded
		if strings.HasPrefix(c.Packet, "golden-") {
			r = &golden
		}
		r.Of++
		if c.Exact {
			r.N++
		}
	}
	return golden, seeded
}

// atLeast says whether n of of reaches a percentage target, by integer arithmetic.
func atLeast(r Ratio, percent int) bool { return r.Of > 0 && r.N*100 >= percent*r.Of }

func metTarget(ok bool) string {
	if ok {
		return "met"
	}
	return "**not met**"
}

// writeReleaseHeader is the release report's opening: what it is, when it ran and what it froze.
func writeReleaseHeader(p func(string, ...any), r Report) {
	info := r.Release
	p("# End-to-end eval, test half: the release run\n\n")
	p("> **Run once, on the half nothing was tuned on, and reported as it came out.** The model's answers are stored under `evals/release/` and replay with no key; the run is never repeated to improve a number (ADR 0029). The dev half's figure sits beside every test figure: the dev half was tuned on, so the test half is the honest one.\n\n")
	p("The run started on %s at commit `%s` (tree `%s`), froze %d files (the manifest, `evals/release/manifest.json`), and was answered by %s on %s: %d stored answers in all. %d claims, %d of them golden packets; both modes ran on the same claims and the same drafts.\n\n",
		info.Manifest.StartedAt, info.Manifest.Commit, info.Manifest.Tree, info.Manifest.FrozenFiles, codes(info.ModelVersions), releaseDays(info.Days), info.Answers,
		r.Metrics.Claims, r.Metrics.GoldenClaims)
	if len(info.Manifest.Amendments) == 0 {
		p("No fix was made after the run started.\n\n")
	} else {
		p("**Fixes made after the run started (each with Sai's written approval):**\n\n")
		for _, a := range info.Manifest.Amendments {
			p("- `%s`: %s (approved in %s).\n", short(a.Commit), a.Why, a.ApprovedIn)
		}
		p("\n")
	}
}

func releaseDays(days []ReleaseDay) string {
	var parts []string
	for _, d := range days {
		parts = append(parts, fmt.Sprintf("%s (%d)", d.Date, d.Answers))
	}
	return strings.Join(parts, ", ")
}

// writeReleaseTargets answers each of architecture.md's success targets, test beside dev, in both modes.
func writeReleaseTargets(p func(string, ...any), r Report) {
	info := r.Release
	m, d := r.Metrics, info.Dev
	p("## The success targets\n\nFrom docs/plan/architecture.md. The test figure is this run's; the dev figure is the dev half's latest report (`%s`).\n\n", info.DevReport)
	p("| Target | single call, test | single call, dev | agent loop, test | agent loop, dev |\n| --- | --- | --- | --- | --- |\n")
	row := func(name string, f func(Metrics, string) string) {
		p("| %s | %s | %s | %s | %s |\n", name, f(m, ModeSingle), f(d, ModeSingle), f(m, ModeLoop), f(d, ModeLoop))
	}
	row(fmt.Sprintf("Payable exact on all claims (target %d%%)", TargetPayablePercent), func(x Metrics, mode string) string {
		r := x.Modes[mode].Payable
		return pct(r) + " " + metTarget(atLeast(r, TargetPayablePercent))
	})
	row("Payable exact, golden packets", func(x Metrics, mode string) string { g, _ := groupExact(x.Modes[mode].PerClaim); return pct(g) })
	row("Payable exact, seeded claims", func(x Metrics, mode string) string { _, s := groupExact(x.Modes[mode].PerClaim); return pct(s) })
	row("Silent errors, strict (target 0)", func(x Metrics, mode string) string { return fmt.Sprint(x.Modes[mode].SilentErrorsStrict) })
	row("Silent errors, every claim with no reason (target 0)", func(x Metrics, mode string) string { return fmt.Sprint(x.Modes[mode].SilentErrors) })
	row("Silent errors ignoring incomplete_packet (target 0)", func(x Metrics, mode string) string {
		return fmt.Sprint(x.Modes[mode].SilentErrorsIgnoringIncompletePacket)
	})
	row("Deductions citing a clause the pack has (target 100%)", func(x Metrics, mode string) string {
		r := x.Modes[mode].ClauseRefs
		return pct(r) + " " + metTarget(r.Of > 0 && r.N == r.Of)
	})
	cat := func(c map[string]extraction.Classifier) string {
		r := c[extraction.GroupAll].Category
		return pct(r) + " " + metTarget(atLeast(r, TargetCategoryPercent))
	}
	p("| Line category accuracy (target %d%%) | %s | %s | %s | %s |\n", TargetCategoryPercent,
		cat(info.Extraction.LineClassifier), cat(info.DevExtraction.LineClassifier), cat(info.LoopClassifier), "not scored in the dev extraction report")
	row("Requests per claim, whole path", func(x Metrics, mode string) string {
		return per(int64(x.Modes[mode].Path.Requests), x.Modes[mode].Claims)
	})
	row("Input tokens per claim, whole path", func(x Metrics, mode string) string { return per(x.Modes[mode].Path.InputTokens, x.Modes[mode].Claims) })
	row("Output tokens per claim, whole path", func(x Metrics, mode string) string { return per(x.Modes[mode].Path.OutputTokens, x.Modes[mode].Claims) })
	p("\n")
	for _, s := range info.NotMeasured {
		p("- %s\n", s)
	}
	p("\n")
}

// writeReleaseExtraction is the extraction's own figures, test beside dev.
func writeReleaseExtraction(p func(string, ...any), r Report) {
	info := r.Release
	t, d := info.Extraction, info.DevExtraction
	p("## Extraction, test beside dev\n\nThe shared extraction both modes read (the extraction report `%s` is the dev half's).\n\n", info.DevExtractionReport)
	p("| Figure | test | dev |\n| --- | --- | --- |\n")
	g := extraction.GroupAll
	p("| Page types | %s | %s |\n", pct(t.Classification[g].Types), pct(d.Classification[g].Types))
	p("| Parts | %s | %s |\n", pct(t.Classification[g].Parts), pct(d.Classification[g].Parts))
	p("| Packet checklist | %s | %s |\n", pct(t.Classification[g].Checklist), pct(d.Classification[g].Checklist))
	p("| Line recall | %s | %s |\n", pct(t.Lines[g].Recall), pct(d.Lines[g].Recall))
	p("| Line precision | %s | %s |\n", pct(t.Lines[g].Precision), pct(d.Lines[g].Precision))
	p("| Bill extraction silent errors | %d | %d |\n", t.Lines[g].SilentErrors, d.Lines[g].SilentErrors)
	field := func(m extraction.Metrics) Ratio {
		var out Ratio
		for _, f := range m.Facts[g].Fields {
			out.N += f.N
			out.Of += f.Of
		}
		return out
	}
	p("| Discharge summary fields exact | %s | %s |\n", pct(field(t)), pct(field(d)))
	p("| Discharge summary silent errors | %d | %d |\n\n", t.Facts[g].SilentErrors, d.Facts[g].SilentErrors)
}

// writeReleaseCaveats is what the report says about itself.
func writeReleaseCaveats(p func(string, ...any), r Report) {
	p("## What this report says about itself\n\n")
	for _, c := range r.Release.Caveats {
		p("- %s\n", c)
	}
	p("\n")
}
