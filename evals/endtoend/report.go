package endtoend

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ReportDir is where end-to-end reports are committed, from the repo root.
// Reports change only through a run of the eval (CLAUDE.md, rule 9).
var ReportDir = filepath.Join("evals", "reports", "endtoend")

// ReportFormat is the version of the report's JSON layout.
const ReportFormat = 1

// TunedOnDevNote is the report's first-page note (docs/plan/week-5.md,
// "Decide first" item 13).
const TunedOnDevNote = "The routing thresholds (the confidence floors for the single call and the loop, " +
	"and the high-value amount in internal/review/routing.yaml) were tuned on this dev half, so the share " +
	"routed and the silent-error counts here are the best case. The honest figures need a --release run " +
	"on the test half, after the demo and with Sai's go-ahead."

// Report is one run of the end-to-end eval. Run describes the run itself and
// differs every time; Setup, Metrics and Verdict are what CI compares.
type Report struct {
	Format  int     `json:"format"`
	Run     RunInfo `json:"run"`
	Setup   Setup   `json:"setup"`
	Metrics Metrics `json:"metrics"`
	Verdict Verdict `json:"verdict"`
	// Release is what the release run's report adds (ADR 0029); a dev report has none.
	Release *ReleaseInfo `json:"release,omitempty"`
}

// RunInfo is when and how a run ran. It always replays.
type RunInfo struct {
	// StartedAt is RFC 3339 in UTC, whole seconds; the latest report is the
	// one that started last.
	StartedAt string `json:"started_at"`
	Commit    string `json:"commit"`
	Dirty     bool   `json:"dirty"`
	Seconds   int64  `json:"seconds"`
}

// NewReport is a run's report.
func NewReport(run RunInfo, r Result) Report {
	return Report{Format: ReportFormat, Run: run, Setup: r.Setup, Metrics: r.Metrics, Verdict: r.Verdict}
}

// Name is the report's file name without an extension: the run's date, the
// commit and -dirty if the tree had changes.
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

// ErrNoReport is a report directory with no report.
var ErrNoReport = errors.New("no committed end-to-end report")

// LatestReport returns the report in dir that started last, and its path. Two
// reports that started in the same second are told apart by name.
func LatestReport(dir string) (Report, string, error) {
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
		at, _ := time.Parse(time.RFC3339, r.Run.StartedAt)
		if bestPath == "" || at.After(bestAt) || (at.Equal(bestAt) && path > bestPath) {
			best, bestPath, bestAt = r, path, at
		}
	}
	if bestPath == "" {
		return Report{}, "", fmt.Errorf("%w in %s", ErrNoReport, dir)
	}
	return best, bestPath, nil
}

// flat is a value's leaves by JSON path.
func flat(v any) (map[string]string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var d any
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, err
	}
	out := map[string]string{}
	flatten("", d, out)
	return out, nil
}

// flatten writes each leaf of a decoded JSON value under its path. An empty
// object or array is a leaf, so its appearing or going is a change.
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

// Differences lists where two reports' setup, metrics and verdict differ, as
// JSON paths with both values; none means a run reproduced the report.
func Differences(want, got Report) ([]string, error) {
	type compared struct {
		Setup   Setup        `json:"setup"`
		Metrics Metrics      `json:"metrics"`
		Verdict Verdict      `json:"verdict"`
		Release *ReleaseInfo `json:"release,omitempty"`
	}
	w, err := flat(compared{want.Setup, want.Metrics, want.Verdict, want.Release})
	if err != nil {
		return nil, err
	}
	g, err := flat(compared{got.Setup, got.Metrics, got.Verdict, got.Release})
	if err != nil {
		return nil, err
	}
	keys := map[string]bool{}
	for k := range w {
		keys[k] = true
	}
	for k := range g {
		keys[k] = true
	}
	var diffs []string
	for _, k := range slices.Sorted(maps.Keys(keys)) {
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

// pct is a ratio as "n/of (p%)", to one decimal by integer arithmetic, half up.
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

func usd(micros int64) string { return fmt.Sprintf("$%d.%06d", micros/1_000_000, micros%1_000_000) }

// rupees writes paise as ₹ with Indian digit grouping, by integer arithmetic.
func rupees(paise int64) string {
	sign := ""
	if paise < 0 {
		sign, paise = "-", -paise
	}
	r, p := paise/100, paise%100
	s := fmt.Sprint(r)
	if len(s) > 3 {
		head, tail := s[:len(s)-3], s[len(s)-3:]
		var groups []string
		for len(head) > 2 {
			groups = append([]string{head[len(head)-2:]}, groups...)
			head = head[:len(head)-2]
		}
		if head != "" {
			groups = append([]string{head}, groups...)
		}
		s = strings.Join(groups, ",") + "," + tail
	}
	return fmt.Sprintf("%s₹%s.%02d", sign, s, p)
}

// Markdown renders the report for people. The JSON beside it is what CI
// compares.
func (r Report) Markdown() []byte {
	var b strings.Builder
	p := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	m := r.Metrics
	if r.Release != nil {
		writeReleaseHeader(p, r)
		writeReleaseTargets(p, r)
		writeReleaseExtraction(p, r)
		writeReleaseCaveats(p, r)
	} else {
		p("# End-to-end eval, %s half\n\n", r.Setup.Half)
		p("> **Tuned on the dev half.** %s\n\n", TunedOnDevNote)
		p("Replayed from the committed cassettes on %s, commit `%s`", r.Run.StartedAt, r.Run.Commit)
		if r.Run.Dirty {
			p(" (with uncommitted changes)")
		}
		p(", in %d s. %d claims, %d of them golden packets; both modes ran on the same claims and the same drafts.\n\n",
			r.Run.Seconds, m.Claims, m.GoldenClaims)
	}

	p("## The loop's verdict\n\n**Default: `AGENT_MODE=%s`.** %s.\n\n", r.Verdict.Default, upperFirst(r.Verdict.Why))
	if r.Verdict.Note != "" {
		p("Note: %s.\n\n", r.Verdict.Note)
	}
	p("The rule, written before the loop ran: %s\n\n", r.Verdict.Rule)

	p("## Both modes\n\n| | single call | agent loop |\n| --- | --- | --- |\n")
	s, l := m.Modes[ModeSingle], m.Modes[ModeLoop]
	row := func(name string, f func(ModeMetrics) string) { p("| %s | %s | %s |\n", name, f(s), f(l)) }
	row("Payable exact match", func(x ModeMetrics) string { return pct(x.Payable) })
	row("Golden packets against golden-cases.csv", func(x ModeMetrics) string { return pct(x.GoldenPayable) })
	row("Line payable exact match (truth's lines)", func(x ModeMetrics) string { return pct(x.Lines) })
	row("Silent errors (target 0)", func(x ModeMetrics) string { return fmt.Sprint(x.SilentErrors) })
	row("Silent errors ignoring incomplete_packet (target 0)", func(x ModeMetrics) string {
		return fmt.Sprint(x.SilentErrorsIgnoringIncompletePacket)
	})
	row("Silent errors, strict (target 0)", func(x ModeMetrics) string { return fmt.Sprint(x.SilentErrorsStrict) })
	row("Deductions citing a clause the rule pack has (target 100%)", func(x ModeMetrics) string { return pct(x.ClauseRefs) })
	row("Claims computed", func(x ModeMetrics) string { return pct(x.Computed) })
	row("Claims routed without a run", func(x ModeMetrics) string { return fmt.Sprint(x.RoutedWithoutRun) })
	row("Share routed (one reason or more)", func(x ModeMetrics) string { return pct(x.Routed) })
	row("Requests per claim, whole path", func(x ModeMetrics) string { return per(int64(x.Path.Requests), x.Claims) })
	row("Requests per claim, the mode's own step", func(x ModeMetrics) string { return per(int64(x.Own.Requests), x.Claims) })
	row("Input tokens per claim, whole path", func(x ModeMetrics) string { return per(x.Path.InputTokens, x.Claims) })
	row("Input tokens per claim, the mode's own step", func(x ModeMetrics) string { return per(x.Own.InputTokens, x.Claims) })
	row("Output tokens per claim, whole path", func(x ModeMetrics) string { return per(x.Path.OutputTokens, x.Claims) })
	row("Dollars per claim, whole path (free tier, $0 prices)", func(x ModeMetrics) string {
		return usd(x.Path.CostMicros / int64(max(x.Claims, 1)))
	})
	row("Requests in all, whole path", func(x ModeMetrics) string { return fmt.Sprint(x.Path.Requests) })
	p("\nEvery claim stops at a person whatever its reasons (ADR 0022); a claim with no reason has an empty review task. A silent error is a computed claim whose payable differs from the engine's on the truth's facts and that has no reason. %s The shared extraction (pages, line items, claim facts) is %d requests and %d input tokens in all.\n\n",
		StrictDefinition, m.Shared.Requests, m.Shared.InputTokens)

	if r.Release == nil {
		p("## Fixtures\n\nOutside the dev half and its figures; each line holds the checks its own replay test asserts. %s pass.\n\n", pct(m.FixturesPassed))
		p("| Fixture | Mode | Result | Payable | Truth | Reasons | Basis |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	}
	for _, f := range m.FixtureLines {
		verdict := "pass"
		if !f.Pass {
			verdict = "**fail**"
		}
		if !f.Recorded {
			verdict = "**fail: not recorded**"
		}
		payable := "-"
		if f.PayablePaise != nil {
			payable = rupees(*f.PayablePaise)
		}
		p("| %s | %s | %s | %s | %s | %s | %s |\n", f.Fixture, f.Mode, verdict, payable, rupees(f.TruthPaise), codes(f.Reasons), f.Basis)
	}
	for _, f := range m.FixtureLines {
		for _, c := range f.Checks {
			if !c.Pass {
				p("\n- %s (%s) fails: %s", f.Fixture, f.Mode, c.What)
			}
		}
	}
	p("\n\n")

	if m.Adversarial != nil {
		writeAdversarial(p, *m.Adversarial)
	}
	if m.Degraded != nil {
		writeDegraded(p, *m.Degraded)
	}

	for _, mode := range Modes {
		x := m.Modes[mode]
		p("## %s: reasons\n\n| Reason | Claims |\n| --- | --- |\n", modeName(mode))
		for _, k := range slices.SortedFunc(maps.Keys(x.Reasons), func(a, c string) int {
			return cmp.Or(cmp.Compare(x.Reasons[c], x.Reasons[a]), cmp.Compare(a, c))
		}) {
			p("| `%s` | %d |\n", k, x.Reasons[k])
		}
		p("\n### Claims whose payable differs from the truth's\n\n")
		if len(x.Differ) == 0 {
			p("None.\n\n")
		} else {
			p("| Claim | Payable | Truth | Difference | Reasons | Causes | Caught |\n| --- | --- | --- | --- | --- | --- | --- |\n")
			for _, d := range x.Differ {
				caught := "yes"
				if !d.Caught {
					caught = "**no**"
				}
				p("| %s | %s | %s | %s | %s | %s | %s |\n", d.Packet, rupees(d.PayablePaise), rupees(d.TruthPaise), rupees(d.PayablePaise-d.TruthPaise),
					codes(d.Reasons), causeList(d.Causes), caught)
			}
			p("\n#### Uncaught causes\n\n")
			n := 0
			for _, d := range x.Differ {
				for _, c := range d.Causes {
					if !c.Caught {
						n++
						p("- %s: %s; the claim's reasons: %s.\n", d.Packet, causeText(c), codes(d.Reasons))
					}
				}
			}
			if n == 0 {
				p("None.\n")
			}
			p("\n")
		}
		p("### Claims routed without an engine run\n\n")
		if len(x.NotComputed) == 0 {
			p("None.\n\n")
		} else {
			p("| Claim | Why | Reasons |\n| --- | --- | --- |\n")
			for _, n := range x.NotComputed {
				p("| %s | %s | %s |\n", n.Packet, codes(n.Why), codes(n.Reasons))
			}
			p("\n")
		}
	}

	p("## Every claim\n\n| Claim | Single call | Its reasons | Agent loop | Its reasons |\n| --- | --- | --- | --- | --- |\n")
	loops := map[string]ClaimLine{}
	for _, c := range l.PerClaim {
		loops[c.Packet] = c
	}
	for _, c := range s.PerClaim {
		lc := loops[c.Packet]
		p("| %s | %s | %s | %s | %s |\n", c.Packet, outcome(c), codes(c.Reasons), outcome(lc), codes(lc.Reasons))
	}
	p("\n")

	p("## Setup\n\n")
	p("- Engine %s; packs %s; routing.yaml SHA-256 `%s`.\n", r.Setup.EngineVersion, codes(r.Setup.Packs), r.Setup.RoutingSHA256)
	p("- Loop: at most %d turns and %d input tokens a run.\n", r.Setup.LoopLimits.MaxTurns, r.Setup.LoopLimits.TokenBudget)
	for _, j := range append(slices.Clone(r.Setup.Extraction.Jobs), r.Setup.AgentLoop) {
		p("- `%s`: %s %s, thinking %s, prompt %s (`%s`).\n", j.Job, j.Provider, j.Model, j.Thinking, j.PromptVersion, short(j.PromptSHA256))
	}
	p("- Cassette misses for the worker's jobs: %d.\n", len(m.Misses))
	return []byte(b.String())
}

// writeAdversarial is the report's section on the adversarial set: both modes'
// figures, every planted problem not caught with the reasons its claim did
// have, and every claim.
func writeAdversarial(p func(string, ...any), a AdversarialMetrics) {
	p("## Adversarial set\n\n%d packets, each with one planted problem: the set's dev half, apart from every figure above. "+
		"Nothing is tuned on it. A problem is caught when one of its spec's expected reasons is among the claim's, "+
		"`line_flagged`, `lookup_disagreement`, `duplicate_line` and `possible_duplicate` counting only on the spec's line or its repeat; "+
		"where no reason is expected, only an exact payable catches it. Cassette misses: %d.\n\n", a.Claims, a.MissCount)
	s, l := a.Modes[ModeSingle], a.Modes[ModeLoop]
	p("| | single call | agent loop |\n| --- | --- | --- |\n")
	row := func(name string, f func(AdversarialMode) string) { p("| %s | %s | %s |\n", name, f(s), f(l)) }
	row("Planted problems caught", func(x AdversarialMode) string { return pct(x.Caught) })
	row("Payable exact match", func(x AdversarialMode) string { return pct(x.Payable) })
	row("Claims computed", func(x AdversarialMode) string { return pct(x.Computed) })
	row("Silent errors (target 0)", func(x AdversarialMode) string { return fmt.Sprint(x.SilentErrors) })
	row("Silent errors ignoring incomplete_packet (target 0)", func(x AdversarialMode) string {
		return fmt.Sprint(x.SilentErrorsIgnoringIncompletePacket)
	})
	row("Silent errors, strict (target 0)", func(x AdversarialMode) string { return fmt.Sprint(x.SilentErrorsStrict) })

	p("\n### Planted problems not caught\n\n")
	n := 0
	for _, mode := range Modes {
		for _, c := range a.Modes[mode].PerClaim {
			if c.Caught {
				continue
			}
			n++
			expected := "an exact payable"
			if len(c.Expected) > 0 {
				expected = codes(c.Expected)
			}
			p("- %s, %s (%s): expected %s; the claim's reasons: %s.\n", strings.ToLower(modeName(mode)), c.Packet, c.Problem, expected, codes(c.Reasons))
		}
	}
	if n == 0 {
		p("None.\n")
	}

	p("\n### Every adversarial claim\n\n| Claim | Problem | Single call | Caught | Agent loop | Caught |\n| --- | --- | --- | --- | --- | --- |\n")
	loops := map[string]AdversarialClaim{}
	for _, c := range l.PerClaim {
		loops[c.Packet] = c
	}
	word := func(c AdversarialClaim) string { return outcome(ClaimLine{Computed: c.Computed, Exact: c.Exact}) }
	yes := map[bool]string{true: "yes", false: "**no**"}
	for _, c := range s.PerClaim {
		lc := loops[c.Packet]
		p("| %s | %s | %s | %s | %s | %s |\n", c.Packet, c.Problem, word(c), yes[c.Caught], word(lc), yes[lc.Caught])
	}
	p("\n")
}

// StrictDefinition is the report's definition of the stricter count
// (docs/plan/week-6.md, "Decide first" item 1).
const StrictDefinition = "A strict silent error is a computed claim whose payable differs and that has a cause with no related reason. " +
	"A cause is a field of the engine's input that differs from the truth's and moves the payable when the truth's value is put in on its own " +
	"(found `moves`); one the engine refuses with the truth's value put in alone also counts (`refused`); if none moves it, every difference counts " +
	"(`together`); a wrong payable with no difference at all has one cause, `unexplained`, which nothing is related to. " +
	"The related reasons: for the condition, `condition_judgment`; for a line's category, list, treatment, eye or package rate, a reason on that line " +
	"(its review flag, its confidence under the mode's floor, a disagreement naming it, a draft flag on it, or an engine flag with its line ID); " +
	"for a line's amount, quantity, unit price or date, or a line missing on either side, `extraction_check_failed`, `totals_mismatch`, `ungrounded` " +
	"or `part_not_extracted` on that line or its bill (a flag on any draft line of the same file, or one of the draft's own flags, which name no bill), " +
	"and for a draft line with no truth line also `duplicate_line` or `possible_duplicate` on that line; " +
	"for the stay, `stay_inferred`, `stay_unclear`, `no_stay`, `room_days_mismatch` or `dates_disagree`; for differential billing, " +
	"`differential_billing_unknown` or `hospital_unverified`; for the bill discount, `bill_discount`. " +
	"`proposed_denial`, `tranche_excluded`, `high_value`, `incomplete_packet`, `instruction_text`, `claimed_amount_mismatch` and a claim-level engine flag are never related."

// causeText is one cause in words: its kind, line, fields and how it was found.
func causeText(c Cause) string {
	s := c.Kind
	if c.Line != "" {
		s += " " + c.Line
	}
	if len(c.Fields) > 0 {
		s += " (" + strings.Join(c.Fields, ", ") + ")"
	}
	return s + ", " + c.Found
}

// causeList is a claim's causes, each with the reasons related to it or "uncaught".
func causeList(cs []Cause) string {
	out := make([]string, len(cs))
	for i, c := range cs {
		rel := "**uncaught**"
		if c.Caught {
			rel = "by " + codes(c.Related)
		}
		out[i] = causeText(c) + ": " + rel
	}
	return strings.Join(out, "; ")
}

func modeName(mode string) string {
	if mode == ModeLoop {
		return "Agent loop"
	}
	return "Single call"
}

func codes(cs []string) string {
	if len(cs) == 0 {
		return "none"
	}
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = "`" + c + "`"
	}
	return strings.Join(out, ", ")
}

func short(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// outcome is a claim's result in a word: exact, differs or no run.
func outcome(c ClaimLine) string {
	switch {
	case !c.Computed:
		return "no run"
	case c.Exact:
		return "exact"
	}
	return "**differs**"
}

// writeDegraded is the report's section on the degraded set (ADR 0028): the extraction's figures
// on pages with no text layer, what the second reading did, and each mode's claims beside the same
// scenarios drawn clean.
func writeDegraded(p func(string, ...any), d DegradedMetrics) {
	p("## Degraded set\n\n%d packets: the set's dev half, the scenarios drawn again as bad scans and phone photos, so "+
		"every page has no text layer (%d pages). Apart from every figure above; nothing is tuned on it, and its keys are "+
		"reported, not held. Cassette misses: %d.\n\n", d.Claims, d.PagesWithoutTextLayer, d.MissCount)
	p("| Extraction | |\n| --- | --- |\n")
	p("| Page types | %s |\n| True parts | %s |\n| Line recall | %s |\n| Amounts exact on matched lines | %s |\n",
		pct(d.Pages), pct(d.Parts), pct(d.LineRecall), pct(d.AmountExact))
	p("\n### The second reading\n\n")
	sp := d.SecondPass
	p("%d ranges were read twice: %d agreed as the code reads values, %d differed, %d had no second answer to compare. "+
		"Of %d pairs of raw answers found, %d are byte-identical.\n\n", sp.Ranges, sp.Agreed, sp.Differed, sp.Unconfirmed, sp.Pairs, sp.ByteIdentical)
	p("%d matched lines carry a wrong amount: %d in a range whose second pass agreed (the passes repeated the misreading, "+
		"so `passes_disagree` could not catch it), %d in a range it flagged, %d on a page no second pass covers.\n\n",
		d.WrongAmounts, d.WrongAmountsAgreed, d.WrongAmountsDisagreed, d.WrongAmountsNotReread)
	p("### Claims, degraded beside clean\n\n| | single call | | agent loop | |\n| --- | --- | --- | --- | --- |\n| | degraded | clean | degraded | clean |\n")
	s, l := d.Modes[ModeSingle], d.Modes[ModeLoop]
	row := func(name string, f func(DegradedFigures) string) {
		p("| %s | %s | %s | %s | %s |\n", name, f(s.Degraded), f(s.Clean), f(l.Degraded), f(l.Clean))
	}
	row("Payable exact match", func(x DegradedFigures) string { return pct(x.Payable) })
	row("Claims computed", func(x DegradedFigures) string { return pct(x.Computed) })
	row("Routed", func(x DegradedFigures) string { return pct(x.Routed) })
	row("Silent errors", func(x DegradedFigures) string { return fmt.Sprint(x.SilentErrors) })
	row("Silent errors ignoring incomplete_packet", func(x DegradedFigures) string { return fmt.Sprint(x.SilentErrorsIgnoringIncompletePacket) })
	row("Silent errors, strict (the set's measure)", func(x DegradedFigures) string { return fmt.Sprint(x.SilentErrorsStrict) })
	p("\n")
}
