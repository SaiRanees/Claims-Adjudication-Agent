package extraction

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ReportDir is where extraction reports are committed, from the repo root.
// Reports change only through a run of the eval (CLAUDE.md, rule 9).
var ReportDir = filepath.Join("evals", "reports", "extraction")

// ReportFormat is the version of the report's JSON layout.
const ReportFormat = 1

// Report is one run of the extraction eval. Run describes the run itself
// and differs every time; Setup and Metrics are what CI compares.
type Report struct {
	Format  int     `json:"format"`
	Run     RunInfo `json:"run"`
	Setup   Setup   `json:"setup"`
	Metrics Metrics `json:"metrics"`
}

// RunInfo is when and how a run ran.
type RunInfo struct {
	// StartedAt is RFC 3339 in UTC, whole seconds; the latest report is the
	// one that started last.
	StartedAt string `json:"started_at"`
	Commit    string `json:"commit"`
	Dirty     bool   `json:"dirty"`
	Mode      string `json:"mode"`
	Seconds   int64  `json:"seconds"`
	// MaxUSDMicros is the cap a record or live run ran under, and
	// SpentMicros what its provider calls cost.
	MaxUSDMicros int64     `json:"max_usd_micros"`
	SpentMicros  int64     `json:"spent_usd_micros"`
	Estimate     *Estimate `json:"estimate,omitempty"`
	Latency      []Latency `json:"latency"`
}

// Estimate is a record or live run's estimate before it starts: first
// attempts only, since re-asks, re-extractions and splits can't be known.
type Estimate struct {
	Calls      []ModelCalls `json:"calls"`
	CostMicros int64        `json:"cost_usd_micros"`
}

// ModelCalls are the calls a run expects to send to one model, against
// what is left of its free daily limit (0 is no limit).
type ModelCalls struct {
	Model     string `json:"model"`
	Calls     int    `json:"calls"`
	DailyLeft int    `json:"daily_left"`
	DailyCap  int    `json:"daily_limit"`
}

// Name is the report's file name without an extension: the run's date,
// the commit and -dirty if the tree had changes.
func (r Report) Name() (string, error) {
	t, err := time.Parse(time.RFC3339, r.Run.StartedAt)
	if err != nil {
		return "", fmt.Errorf("report: started_at %q: %w", r.Run.StartedAt, err)
	}
	commit := r.Run.Commit
	if len(commit) > 12 {
		commit = commit[:12]
	}
	name := t.UTC().Format(time.DateOnly) + "-" + commit
	if r.Run.Dirty {
		name += "-dirty"
	}
	return name, nil
}

// JSON is the report as committed: indented, with a final newline.
func (r Report) JSON() ([]byte, error) {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// ParseReport reads a report strictly.
func ParseReport(b []byte) (Report, error) {
	var r Report
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, err
	}
	if r.Format != ReportFormat {
		return r, fmt.Errorf("report format %d, want %d", r.Format, ReportFormat)
	}
	if _, err := time.Parse(time.RFC3339, r.Run.StartedAt); err != nil {
		return r, fmt.Errorf("started_at %q: %w", r.Run.StartedAt, err)
	}
	return r, nil
}

// ErrNoReport is a report directory with no report for the half.
var ErrNoReport = errors.New("no committed extraction report")

// LatestReport returns the report in dir for half that started last, and
// its path. Two reports that started in the same second are told apart by
// name, so the choice never depends on the directory's order.
func LatestReport(dir, half string) (Report, string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Report{}, "", err
	}
	var best Report
	var bestPath string
	var bestAt time.Time
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		path := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(path)
		if err != nil {
			return Report{}, "", err
		}
		r, err := ParseReport(b)
		if err != nil {
			return Report{}, "", fmt.Errorf("%s: %w", path, err)
		}
		if r.Setup.Half != half {
			continue
		}
		at, _ := time.Parse(time.RFC3339, r.Run.StartedAt)
		if bestPath == "" || at.After(bestAt) || (at.Equal(bestAt) && path > bestPath) {
			best, bestPath, bestAt = r, path, at
		}
	}
	if bestPath == "" {
		return Report{}, "", fmt.Errorf("%w for the %s half in %s", ErrNoReport, half, dir)
	}
	return best, bestPath, nil
}

// Differences lists where two reports' setup and metrics differ, as JSON
// paths with both values; none means a run reproduced the report.
func Differences(want, got Report) ([]string, error) {
	type compared struct {
		Setup   Setup   `json:"setup"`
		Metrics Metrics `json:"metrics"`
	}
	flat := func(r Report) (map[string]string, error) {
		b, err := json.Marshal(compared{r.Setup, r.Metrics})
		if err != nil {
			return nil, err
		}
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			return nil, err
		}
		out := map[string]string{}
		flatten("", v, out)
		return out, nil
	}
	w, err := flat(want)
	if err != nil {
		return nil, err
	}
	g, err := flat(got)
	if err != nil {
		return nil, err
	}
	var diffs []string
	keys := map[string]bool{}
	for k := range w {
		keys[k] = true
	}
	for k := range g {
		keys[k] = true
	}
	for _, k := range slices.Sorted(func(yield func(string) bool) {
		for k := range keys {
			if !yield(k) {
				return
			}
		}
	}) {
		wv, wok := w[k]
		gv, gok := g[k]
		switch {
		case !wok:
			diffs = append(diffs, fmt.Sprintf("%s: not in the report, %s in this run", k, gv))
		case !gok:
			diffs = append(diffs, fmt.Sprintf("%s: %s in the report, not in this run", k, wv))
		case wv != gv:
			diffs = append(diffs, fmt.Sprintf("%s: %s in the report, %s in this run", k, wv, gv))
		}
	}
	return diffs, nil
}

// flatten writes each leaf of a decoded JSON value under its path. An
// empty object or array is a leaf, so its appearing or going is a change.
func flatten(path string, v any, out map[string]string) {
	switch x := v.(type) {
	case map[string]any:
		if len(x) == 0 {
			out[path] = "{}"
		}
		for k, e := range x {
			flatten(path+"/"+k, e, out)
		}
	case []any:
		if len(x) == 0 {
			out[path] = "[]"
		}
		for i, e := range x {
			flatten(fmt.Sprintf("%s/%d", path, i), e, out)
		}
	default:
		b, _ := json.Marshal(x)
		out[path] = string(b)
	}
}

// pct is a ratio as "n/of (p%)", the percentage to one decimal by integer
// arithmetic, half up.
func pct(r Ratio) string {
	if r.Of == 0 {
		return "0/0 (n/a)"
	}
	tenths := (r.N*2000 + r.Of) / (2 * r.Of)
	return fmt.Sprintf("%d/%d (%d.%d%%)", r.N, r.Of, tenths/10, tenths%10)
}

// per is total divided by n to one decimal, half up, by integer arithmetic.
func per(total int64, n int) string {
	if n == 0 {
		return "n/a"
	}
	tenths := (total*20 + int64(n)) / (2 * int64(n))
	return fmt.Sprintf("%d.%d", tenths/10, tenths%10)
}

// usd is US dollar micros as dollars to six places.
func usd(micros int64) string { return fmt.Sprintf("$%d.%06d", micros/1_000_000, micros%1_000_000) }

// Markdown renders the report for people. The JSON beside it is what CI
// compares.
func (r Report) Markdown() []byte {
	var b strings.Builder
	p := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	m := r.Metrics
	p("# Extraction eval, %s half\n\n", r.Setup.Half)
	dirty := ""
	if r.Run.Dirty {
		dirty = " (with uncommitted changes)"
	}
	p("Run %s on commit `%s`%s, in `%s` mode, in %d s. Generated by `go run ./cmd/evalrunner extraction`; never edit it by hand (CLAUDE.md, rule 9).\n\n",
		r.Run.StartedAt, r.Run.Commit, dirty, r.Run.Mode, r.Run.Seconds)
	p("Packets: %d golden, %d seeded, %d in all, generator version %s.\n\n",
		m.Packets[GroupGolden], m.Packets[GroupSeeded], m.Packets[GroupAll], r.Setup.GeneratorVersion)

	p("## Setup\n\n| Job | Model | Thinking | Max output | Prompt | Prompt SHA-256 | Schema |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	for _, j := range r.Setup.Jobs {
		p("| %s | %s | %s | %d | %s | `%s` | %s |\n", j.Job, j.Model, j.Thinking, j.MaxOutputTokens, j.PromptVersion, j.PromptSHA256[:16], j.SchemaVersion)
	}
	for _, j := range r.Setup.Compare {
		p("| %s (compare) | %s | %s | %d | %s | `%s` | %s |\n", j.Job, j.Model, j.Thinking, j.MaxOutputTokens, j.PromptVersion, j.PromptSHA256[:16], j.SchemaVersion)
	}

	groups := []string{GroupGolden, GroupSeeded, GroupAll}
	p("\n## Pages, parts and the checklist\n\n| Metric | Golden | Seeded | All |\n| --- | --- | --- | --- |\n")
	crow := func(name string, f func(Classification) string) {
		p("| %s |", name)
		for _, g := range groups {
			p(" %s |", f(m.Classification[g]))
		}
		p("\n")
	}
	crow("Packets scored", func(c Classification) string { return fmt.Sprint(c.Packets) })
	crow("Page types right", func(c Classification) string { return pct(c.Types) })
	crow("Parts grouped exactly", func(c Classification) string { return pct(c.Parts) })
	crow("Checklist items right", func(c Classification) string { return pct(c.Checklist) })
	crow("Checklist v2 (the wording's claim documents) items right", func(c Classification) string { return pct(c.ChecklistV2) })
	crow("Failed answers", func(c Classification) string { return fmt.Sprint(c.FailedAnswers) })
	crow("Repeated pages", func(c Classification) string { return fmt.Sprint(c.RepeatedPages) })
	crow("Pages without a text layer", func(c Classification) string { return fmt.Sprint(c.NoTextLayer) })
	crow("Instruction-like text, model / scan", func(c Classification) string {
		return fmt.Sprintf("%d / %d", c.ModelInstructionLike, c.CodeInstructionLike)
	})
	if len(m.NeverSeen) > 0 {
		p("\nPage types this half never shows: %s.\n", strings.Join(m.NeverSeen, ", "))
	}

	all := m.Classification[GroupAll]
	if len(all.Confusion) > 0 {
		var types []string
		for t, row := range all.Confusion {
			types = append(types, t)
			for g := range row {
				types = append(types, g)
			}
		}
		slices.Sort(types)
		types = slices.Compact(types)
		p("\n### Confusion matrix, all packets\n\nRows are the true type, columns the type classified.\n\n| True \\ classified |")
		for _, t := range types {
			p(" %s |", t)
		}
		p("\n| --- |%s\n", strings.Repeat(" --- |", len(types)))
		for _, t := range types {
			row, ok := all.Confusion[t]
			if !ok {
				continue
			}
			p("| %s |", t)
			for _, g := range types {
				if n := row[g]; n > 0 {
					p(" %d |", n)
				} else {
					p(" |")
				}
			}
			p("\n")
		}
	}

	lineRows := func(cols []string, get func(string) Lines) {
		label := map[string]string{GroupGolden: "Golden", GroupSeeded: "Seeded", GroupAll: "All"}
		p("| Metric |")
		for _, c := range cols {
			p(" %s |", cmp.Or(label[c], c))
		}
		p("\n| --- |%s\n", strings.Repeat(" --- |", len(cols)))
		row := func(name string, f func(Lines) string) {
			p("| %s |", name)
			for _, c := range cols {
				p(" %s |", f(get(c)))
			}
			p("\n")
		}
		row("Bills answered (failed)", func(l Lines) string { return fmt.Sprintf("%d (%d)", l.Bills, l.Failed) })
		row("Bills without truth / not found", func(l Lines) string { return fmt.Sprintf("%d / %d", l.WithoutTruth, l.NotFound) })
		row("Line recall", func(l Lines) string { return pct(l.Recall) })
		row("Line precision", func(l Lines) string { return pct(l.Precision) })
		row("Amount exact", func(l Lines) string { return pct(l.Amount) })
		row("Service date exact", func(l Lines) string { return pct(l.ServiceDate) })
		row("Quantity exact", func(l Lines) string { return pct(l.Quantity) })
		row("Unit price exact", func(l Lines) string { return pct(l.UnitPrice) })
		row("Bills adding up to the gross", func(l Lines) string { return pct(l.AddUp) })
		row("Amounts grounded", func(l Lines) string { return pct(l.Grounded) })
		row("Amounts on their description's row", func(l Lines) string { return pct(l.AmountsOnRow) })
		row("Unit prices on their description's row", func(l Lines) string { return pct(l.UnitPricesOnRow) })
		row("Grounded on the page, not on the row", func(l Lines) string { return fmt.Sprint(l.RowOnlyFailures) })
		row("Silent errors", func(l Lines) string { return fmt.Sprint(l.SilentErrors) })
		row("Schema failures / re-asks", func(l Lines) string { return fmt.Sprintf("%d / %d", l.SchemaFailures, l.SchemaReasks) })
		row("Totals re-extractions", func(l Lines) string { return fmt.Sprint(l.Reextractions) })
		row("Range splits", func(l Lines) string { return fmt.Sprint(l.RangeSplits) })
	}
	p("\n## Line items\n\nGrounded is a number on the line's page; on the row is a number on the same text row as the line's description, rows being PDFium's text spans grouped by position. Silent errors are matched lines with a wrong amount that passed both groundings and the gross check.\n\n")
	lineRows(groups, func(g string) Lines { return m.Lines[g] })
	if len(m.Layouts) > 0 {
		var lays []string
		for l := range m.Layouts {
			lays = append(lays, l)
		}
		slices.Sort(lays)
		p("\n### By bill layout, all packets\n\n")
		lineRows(lays, func(l string) Lines { return m.Layouts[l] })
	}

	p("\n## What each packet prints\n\nThe claim-facts job copies what a discharge summary prints, so a field is scored only on a packet whose discharge summary prints it, and a fact no page prints is never scored. Packets without a discharge summary print none of these.\n\n")
	p("| | Golden | Seeded | All |\n| --- | --- | --- | --- |\n")
	printedRow := func(name string, f func(FactsPrinted) string) {
		p("| %s |", name)
		for _, g := range groups {
			p(" %s |", f(m.FactsPrinted[g]))
		}
		p("\n")
	}
	printedRow("Packets", func(fp FactsPrinted) string { return fmt.Sprint(fp.Packets) })
	printedRow("With a discharge summary", func(fp FactsPrinted) string { return fmt.Sprint(fp.Summaries) })
	printedRow("Without one", func(fp FactsPrinted) string { return fmt.Sprint(fp.NoSummary) })
	for _, f := range FactFields() {
		printedRow("Prints "+string(f), func(fp FactsPrinted) string { return fmt.Sprint(fp.Fields[string(f)]) })
	}
	p("\nWhere each truth fact is printed, as discharge summary / elsewhere / nowhere / absent (the claim has none):\n\n| Fact | Golden | Seeded | All |\n| --- | --- | --- | --- |\n")
	for _, t := range TruthFacts() {
		printedRow(string(t), func(fp FactsPrinted) string {
			w := fp.TruthFacts[string(t)]
			return fmt.Sprintf("%d / %d / %d / %d", w[string(OnSummary)], w[string(Elsewhere)], w[string(Nowhere)], w[string(Absent)])
		})
	}

	p("\n## Claim facts\n\nEach field is n copied exactly of N printed. Invented are summaries that don't print a field where the model returned a value.\n\n")
	p("| Metric | Golden | Seeded | All |\n| --- | --- | --- | --- |\n")
	factsRow := func(name string, f func(Facts) string) {
		p("| %s |", name)
		for _, g := range groups {
			p(" %s |", f(m.Facts[g]))
		}
		p("\n")
	}
	factsRow("Discharge summaries answered (failed)", func(f Facts) string { return fmt.Sprintf("%d (%d)", f.Summaries, f.Failed) })
	factsRow("Without truth / not found", func(f Facts) string { return fmt.Sprintf("%d / %d", f.WithoutTruth, f.NotFound) })
	for _, name := range FactFields() {
		factsRow(string(name), func(f Facts) string { return pct(f.Fields[string(name)]) })
	}
	factsRow("Invented values", func(f Facts) string {
		n := 0
		for _, v := range f.Invented {
			n += v
		}
		return fmt.Sprint(n)
	})
	factsRow("Strings grounded", func(f Facts) string { return pct(f.Grounded) })
	factsRow("With a failed check / flagged", func(f Facts) string { return fmt.Sprintf("%d / %d", f.ChecksFailed, f.Flagged) })
	factsRow("Silent errors", func(f Facts) string { return fmt.Sprint(f.SilentErrors) })
	factsRow("Schema failures / re-asks", func(f Facts) string { return fmt.Sprintf("%d / %d", f.SchemaFailures, f.SchemaReasks) })

	p("\n## Normalisation\n\nThe draft of the engine's facts that `Normalize` makes from the extracted bills, the claim facts, the claim's own dates and the hospital register, scored against the truth's engine facts as n of N. A field is scored only on the packets that print it. The code-side rules propose and the line classifier decides (week 5), so a rule is scored where it decides: a Definition 24 or tie decision must match the truth, and every truth line the rule should reach must be reached. The checklist above is scored over every type either the truth or the packet's derived context requires, so a requirement the packet doesn't derive is a miss.\n\n")
	p("| Metric | Golden | Seeded | All |\n| --- | --- | --- | --- |\n")
	normRow := func(name string, f func(Normalization) string) {
		p("| %s |", name)
		for _, g := range groups {
			p(" %s |", f(m.Normalization[g]))
		}
		p("\n")
	}
	normRow("Packets (skipped)", func(n Normalization) string { return fmt.Sprintf("%d (%d)", n.Packets, n.Skipped) })
	normRow("Dates from the summary right (claim's own dates used)", func(n Normalization) string { return fmt.Sprintf("%s (%d)", pct(n.Dates), n.ClaimDates) })
	normRow("Printed stay right", func(n Normalization) string { return pct(n.Stay) })
	normRow("Inferred stay right (no stay left)", func(n Normalization) string { return fmt.Sprintf("%s (%d)", pct(n.Inferred), n.NoStay) })
	normRow("Line count right", func(n Normalization) string { return pct(n.LineCount) })
	normRow("Lines exact", func(n Normalization) string { return pct(n.Lines) })
	normRow("Bill discount right", func(n Normalization) string { return pct(n.Discount) })
	normRow("Differential billing right", func(n Normalization) string { return pct(n.Differential) })
	normRow("Accident right", func(n Normalization) string { return pct(n.Accident) })
	normRow("Onset right", func(n Normalization) string { return pct(n.Onset) })
	normRow("Definition 24 decided right", func(n Normalization) string { return pct(n.Rules.Definition24Decided) })
	normRow("Definition 24 reached (intensivist lines)", func(n Normalization) string { return pct(n.Rules.Definition24Expected) })
	normRow("Ties decided right", func(n Normalization) string { return pct(n.Rules.TiesDecided) })
	normRow("Ties reached (ambulance lines tied to a treatment)", func(n Normalization) string { return pct(n.Rules.TiesExpected) })
	normRow("Annexure A item among the candidates (listed lines)", func(n Normalization) string { return pct(n.Rules.AnnexureListed) })
	normRow("Unlisted lines with an Annexure A candidate", func(n Normalization) string { return fmt.Sprint(n.Rules.AnnexureUnlisted) })
	normRow("Implant candidate on implant lines", func(n Normalization) string { return pct(n.Rules.ImplantLines) })
	normRow("Implant candidate on other lines", func(n Normalization) string { return fmt.Sprint(n.Rules.ImplantExtra) })
	normRow("Packets whose derived surgery / implant differs from the truth's", func(n Normalization) string {
		return fmt.Sprintf("%d / %d", n.SurgeryDiffers, n.ImplantDiffers)
	})
	p("\nPackets carrying each flag, all packets:")
	for i, f := range m.Normalization[GroupAll].Flags {
		sep := ","
		if i == 0 {
			sep = ""
		}
		p("%s `%s` %d", sep, f.Flag, f.Packets)
	}
	p(".\n")

	r.classifierSection(p, groups)

	if c := m.Comparison; c != nil {
		p("\n## Model comparison, line items\n\n")
		if c.Partial {
			p("**Partial:** %d of the first %d bills are answered by every model; the rest wait for `go run ./cmd/dev record-lines`. Each model is scored on the same %d bills.\n\n",
				c.Answered, c.Bills, c.Answered)
		} else {
			p("Each model is scored on the first %d bills, every one answered by every model.\n\n", c.Bills)
		}
		var cols []string
		by := map[string]Lines{}
		for _, ms := range c.Models {
			cols = append(cols, ms.Model)
			by[ms.Model] = ms.Lines
		}
		lineRows(cols, func(model string) Lines { return by[model] })
	}

	p("\n## Tokens and cost\n\nPer page is over the pages each job read; per packet over the packets it read.\n\n")
	p("| Job | Model | Calls | Input | Output | Thinking | Input per page | Output per page | Tokens per packet | Cost | Cost per page | Cost per packet |\n")
	p("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, u := range m.Usage {
		tot := u.InputTokens + u.OutputTokens + u.ThinkingTokens
		perPage, perPacket := int64(0), int64(0)
		if u.Pages > 0 {
			perPage = u.CostMicros / int64(u.Pages)
		}
		if u.Packets > 0 {
			perPacket = u.CostMicros / int64(u.Packets)
		}
		p("| %s | %s | %d | %d | %d | %d | %s | %s | %s | %s | %s | %s |\n", u.Job, u.Model, u.Calls,
			u.InputTokens, u.OutputTokens, u.ThinkingTokens, per(u.InputTokens, u.Pages),
			per(u.OutputTokens+u.ThinkingTokens, u.Pages), per(tot, u.Packets),
			usd(u.CostMicros), usd(perPage), usd(perPacket))
	}
	p("\n")
	if len(r.Run.Latency) == 0 {
		p("Latency: none in a replay; cassettes hold no latency.\n")
	} else {
		p("| Job | Model | Provider calls | p50 | p95 |\n| --- | --- | --- | --- | --- |\n")
		for _, l := range r.Run.Latency {
			p("| %s | %s | %d | %d ms | %d ms |\n", l.Job, l.Model, l.Calls, l.P50ms, l.P95ms)
		}
	}
	if e := r.Run.Estimate; e != nil {
		p("\nEstimated before the run, first attempts only: %s against a cap of %s.\n\n", usd(e.CostMicros), usd(r.Run.MaxUSDMicros))
		for _, c := range e.Calls {
			p("- %s: %d calls, %d of %d left today\n", c.Model, c.Calls, c.DailyLeft, c.DailyCap)
		}
	}

	p("\n## Cassette misses\n\n")
	if len(m.Misses) == 0 {
		p("None.\n")
	} else {
		p("| Job | Model | Packet | Request | Hash |\n| --- | --- | --- | --- | --- |\n")
		for _, x := range m.Misses {
			h := x.Hash
			if len(h) > 16 {
				h = h[:16]
			}
			p("| %s | %s | %s | %s | `%s` |\n", x.Job, x.Model, x.Packet, x.What, h)
		}
	}
	return []byte(b.String())
}
