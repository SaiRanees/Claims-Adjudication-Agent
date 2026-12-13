// Package endtoend is the end-to-end eval (week 5, session 7): every dev-half
// packet through preparation, page classification, grouping, line items and
// claim facts from the committed cassettes, normalisation, then the line
// classifier and, separately, the agent loop, the engine on the truth's cover
// and routing, scored against the engine run on the truth's own facts. Both
// modes are scored on the same claims and the same drafts, and the report
// names which mode the workflow's default should be by the rule written before
// the loop ran (docs/plan/week-5.md, "Decide first"; ADR 0020).
//
// It only replays: recording is each job's own recorder's. Its reports and
// thresholds change only by a run of `go run ./cmd/evalrunner endtoend` and
// `go run ./cmd/evalrunner thresholds --eval endtoend` (CLAUDE.md, rule 9).
package endtoend

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/engine"
	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/agent"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// The agent modes, as AGENT_MODE spells them.
const (
	ModeSingle = review.SourceSingle
	ModeLoop   = review.SourceLoop
)

// Modes are the modes in report order.
var Modes = []string{ModeSingle, ModeLoop}

// Ratio is n right of a denominator.
type Ratio = extraction.Ratio

// Setup is everything that moves the report's numbers besides the packets:
// each job's model and prompt (the agent loop's included), the loop's limits,
// the engine, the packs the claims ran under and the routing thresholds.
type Setup struct {
	Half          string              `json:"half"`
	Extraction    extraction.Setup    `json:"extraction"`
	AgentLoop     extraction.JobSetup `json:"agent_loop"`
	LoopLimits    LoopLimits          `json:"loop_limits"`
	EngineVersion string              `json:"engine_version"`
	Packs         []string            `json:"packs"`
	RoutingSHA256 string              `json:"routing_sha256"`
}

// LoopLimits are the loop's turn limit and token budget.
type LoopLimits struct {
	MaxTurns    int   `json:"max_turns"`
	TokenBudget int64 `json:"token_budget"`
}

// Usage is one set of requests' count, tokens and cost.
type Usage struct {
	Requests       int   `json:"requests"`
	InputTokens    int64 `json:"input_tokens"`
	OutputTokens   int64 `json:"output_tokens"`
	ThinkingTokens int64 `json:"thinking_tokens"`
	CostMicros     int64 `json:"cost_usd_micros"`
}

func (u *Usage) add(c llm.CallRecord) {
	u.Requests++
	u.InputTokens += c.Usage.InputTokens
	u.OutputTokens += c.Usage.OutputTokens
	u.ThinkingTokens += c.Usage.ThinkingTokens
	u.CostMicros += c.CostMicros
}

func (u Usage) plus(o Usage) Usage {
	return Usage{
		Requests: u.Requests + o.Requests, InputTokens: u.InputTokens + o.InputTokens, OutputTokens: u.OutputTokens + o.OutputTokens,
		ThinkingTokens: u.ThinkingTokens + o.ThinkingTokens, CostMicros: u.CostMicros + o.CostMicros,
	}
}

// ModeMetrics are one mode's figures on the dev half.
type ModeMetrics struct {
	Claims int `json:"claims"`
	// Computed are the claims the engine ran on; the rest were routed without
	// a run (not_computable, step_limit).
	Computed         Ratio `json:"computed"`
	RoutedWithoutRun int   `json:"routed_without_run"`
	// Payable is the claims whose payable equals the engine's on the truth's
	// facts; a claim with no run isn't exact. GoldenPayable is the golden
	// packets' payable against the hand-checked claim_payable rows of
	// evals/engine/golden-cases.csv.
	Payable       Ratio `json:"payable"`
	GoldenPayable Ratio `json:"golden_payable"`
	// Lines is the truth's engine lines whose payable the claim's run matches:
	// a line of a claim with no run, or with no draft line paired to it, isn't
	// exact.
	Lines Ratio `json:"lines"`
	// ClauseRefs is the deductions (the engine's adjustments on the claims it ran on) that carry a
	// clause ID the rule pack has: architecture.md's target of every deduction citing its clause,
	// 100%. An unmodelled rule's adjustment cites none.
	ClauseRefs Ratio `json:"clause_refs"`
	// SilentErrors are computed claims whose payable differs from the truth's
	// and that have no reason to go to a person; the second count also
	// ignores incomplete_packet. The target of both is zero.
	SilentErrors                         int `json:"silent_errors"`
	SilentErrorsIgnoringIncompletePacket int `json:"silent_errors_ignoring_incomplete_packet"`
	// SilentErrorsStrict are computed claims whose payable differs from the
	// truth's and that have a cause with no related reason (causes.go;
	// docs/plan/week-6.md, "Decide first" item 1). The target is zero.
	SilentErrorsStrict int `json:"silent_errors_strict"`
	// AskedClaims and AskedV2Claims count the claims whose Asked and AskedV2 aren't empty.
	AskedClaims   int `json:"asked_claims"`
	AskedV2Claims int `json:"asked_v2_claims"`
	// Routed is the claims with at least one reason. Every claim still stops
	// at a person; a claim with none has an empty task.
	Routed  Ratio          `json:"routed"`
	Reasons map[string]int `json:"reasons"`
	// Path is the whole path's requests, tokens and cost (the shared
	// extraction and the mode's own step); Own is the mode's own step.
	Path Usage `json:"path"`
	Own  Usage `json:"own"`
	// Differ are the computed claims whose payable differs from the truth's,
	// and NotComputed the claims routed without a run.
	Differ      []ClaimDiff  `json:"differ"`
	NotComputed []ClaimNoRun `json:"not_computed"`
	// PerClaim is every claim's outcome and reasons, in claim order: the record the
	// demo packet is chosen by (docs/plan/week-5.md, "Decide first" item 14).
	PerClaim []ClaimLine `json:"per_claim"`
}

// ClaimLine is one claim's outcome in a mode.
type ClaimLine struct {
	Packet   string   `json:"packet"`
	Computed bool     `json:"computed"`
	Exact    bool     `json:"exact"`
	Reasons  []string `json:"reasons"`
	// Asked is what the ask would request before extraction (ADR 0025): the gating list's page
	// types the packet lacks. AskedV2 is what checklist_v2 would request with the classifier's
	// categories and the computed payable: the numerals of the claim documents it requires and
	// the packet lacks. Neither gates anything in week 7.
	Asked   []string `json:"asked"`
	AskedV2 []string `json:"asked_v2"`
}

// ClaimDiff is a computed claim whose payable differs from the truth's.
type ClaimDiff struct {
	Packet       string   `json:"packet"`
	PayablePaise int64    `json:"payable_paise"`
	TruthPaise   int64    `json:"truth_paise"`
	Reasons      []string `json:"reasons"`
	// Causes are why it differs and whether each has a related reason; Caught
	// is every cause's having one.
	Causes []Cause `json:"causes"`
	Caught bool    `json:"caught"`
}

// ClaimNoRun is a claim routed without an engine run.
type ClaimNoRun struct {
	Packet  string   `json:"packet"`
	Why     []string `json:"why"`
	Reasons []string `json:"reasons"`
}

// Metrics are the run's numbers. CI compares them, with the setup and the
// verdict, with the latest committed report.
type Metrics struct {
	Claims       int                    `json:"claims"`
	GoldenClaims int                    `json:"golden_claims"`
	Modes        map[string]ModeMetrics `json:"modes"`
	// Shared is the extraction both modes share: page classification, line
	// items and claim facts on the worker's models.
	Shared Usage `json:"shared"`
	// FixturesPassed counts the fixture lines that pass; FixtureLines are
	// each fixture in each mode. The fixtures are outside the dev half.
	FixturesPassed Ratio                    `json:"fixtures_passed"`
	FixtureLines   []extraction.FixtureLine `json:"fixture_lines"`
	// Misses are requests of the worker's jobs with no cassette.
	Misses []extraction.Miss `json:"misses"`
	// Adversarial is the adversarial set's own figures; reports from before it
	// have none.
	Adversarial *AdversarialMetrics `json:"adversarial,omitempty"`
	// Degraded is the degraded set's own figures (ADR 0028); reports from before it have none.
	Degraded *DegradedMetrics `json:"degraded,omitempty"`
}

// Result is a run: its setup, metrics and verdict.
type Result struct {
	Setup   Setup
	Metrics Metrics
	Verdict Verdict
}

// workerJob says a call is one of the worker's jobs on the worker's model: what
// a request counts toward and what a miss fails. A compare variant (another
// model on a job) is neither.
func workerJob(cfg llm.Config, job, model string) bool {
	j, ok := cfg.Jobs[job]
	return ok && j.Model == model
}

// ClientFactory makes a model client whose answered calls observe sees. A run asks for one client
// for the extraction and the single call and one for the loop, each with a call log of its own, so
// the same code runs from cassettes (the dev half's replay) and from a store that asks the model
// for what it lacks (the release run, ADR 0029).
type ClientFactory func(observe func(llm.CallRecord)) (*llm.Client, error)

// replayFrom answers from the cassettes in dir only.
func replayFrom(cfg llm.Config, dir string) ClientFactory {
	return func(observe func(llm.CallRecord)) (*llm.Client, error) {
		return llm.NewClient(llm.Options{Mode: llm.ModeReplay, Cassettes: llm.NewCassetteStore(dir), Config: cfg, Observe: observe})
	}
}

// core is a half's two modes scored: what Run and the release run share. Clean is every claim of
// each mode, which the degraded set compares itself with.
type core struct {
	Setup   Setup
	Metrics Metrics
	Clean   map[string][]extraction.ClaimAdjudication
	Routing review.Config
	// Extraction is the shared extraction's own figures (page types, parts, lines, fields, the
	// checklist and the single call's categories), and LoopClassifier the loop's categories scored
	// the same way. The dev report doesn't carry them (the extraction report does); the release
	// report does, so the test half's figures sit beside the dev half's.
	Extraction     extraction.Metrics
	LoopClassifier map[string]extraction.Classifier
}

// Run replays the end-to-end eval on packets (the dev half) from the cassettes
// in cassettes, with no key, and scores both modes; the fixtures replay from
// fixtureCassettes and the adversarial set from adversarialCassettes, and
// pdfium reads both.
func Run(ctx context.Context, cassettes, fixtureCassettes, adversarialCassettes, degradedCassettes string, packets []extraction.Packet, pdfium *documents.PDFium) (Result, error) {
	cfg, err := llm.DefaultConfig()
	if err != nil {
		return Result{}, err
	}
	c, err := runCore(ctx, cfg, extraction.HalfDev, replayFrom(cfg, cassettes), packets)
	if err != nil {
		return Result{}, err
	}
	m, setup, rcfg, cleanAll := c.Metrics, c.Setup, c.Routing, c.Clean
	if m.FixtureLines, err = extraction.FixtureLines(ctx, pdfium, fixtureCassettes); err != nil {
		return Result{}, err
	}
	for _, l := range m.FixtureLines {
		m.FixturesPassed.Of++
		if l.Pass {
			m.FixturesPassed.N++
		}
	}
	if m.Adversarial, err = runAdversarial(ctx, cfg, rcfg, adversarialCassettes, pdfium); err != nil {
		return Result{}, fmt.Errorf("the adversarial set: %w", err)
	}
	if m.Degraded, err = runDegraded(ctx, cfg, rcfg, degradedCassettes, pdfium, cleanAll); err != nil {
		return Result{}, fmt.Errorf("the degraded set: %w", err)
	}
	return Result{Setup: setup, Metrics: m, Verdict: Decide(m.Modes[ModeSingle], m.Modes[ModeLoop])}, nil
}

// runCore takes a half's packets through extraction, the single call and the loop, the engine and
// routing, and scores both modes on the same drafts. A stop (the day's limit, a 429, a spending
// cap) ends it with the error.
func runCore(ctx context.Context, cfg llm.Config, half string, newClient ClientFactory, packets []extraction.Packet) (core, error) {
	setup, err := newSetup(cfg, half)
	if err != nil {
		return core{}, err
	}
	log := &extraction.CallLog{}
	client, err := newClient(log.Observe)
	if err != nil {
		return core{}, err
	}
	res, err := extraction.Evaluate(ctx, client, cfg, log, packets)
	if err != nil {
		return core{}, err
	}

	// The loop reads the same drafts the single call did: the replay's own.
	vocab, _, err := extraction.ClassifierVocabulary()
	if err != nil {
		return core{}, err
	}
	items, err := extraction.ClassifierItems(res.Drafts, packets, vocab)
	if err != nil {
		return core{}, err
	}
	loops, err := extraction.LoopItems(items)
	if err != nil {
		return core{}, err
	}
	loopLog := &extraction.CallLog{}
	loopClient, err := newClient(loopLog.Observe)
	if err != nil {
		return core{}, err
	}
	ev, err := extraction.RunLoops(ctx, loopClient, cfg, loops, agent.DefaultLimits)
	if err != nil {
		return core{}, err
	}

	m := Metrics{Claims: len(res.Drafts), Modes: map[string]ModeMetrics{}, Misses: []extraction.Miss{}}
	for _, miss := range append(slices.Clone(res.Metrics.Misses), ev.Misses...) {
		if workerJob(cfg, miss.Job, miss.Model) {
			m.Misses = append(m.Misses, miss)
		}
	}
	own := map[string]Usage{}
	for _, c := range log.Calls() {
		switch {
		case !workerJob(cfg, c.Job, c.Model):
		case c.Job == jobs.JobLineClassifier:
			u := own[ModeSingle]
			u.add(c)
			own[ModeSingle] = u
		default:
			m.Shared.add(c)
		}
	}
	for _, c := range loopLog.Calls() {
		if workerJob(cfg, c.Job, c.Model) && c.Job == agent.JobAgentLoop {
			u := own[ModeLoop]
			u.add(c)
			own[ModeLoop] = u
		}
	}

	checked, err := engine.Checked()
	if err != nil {
		return core{}, err
	}
	rcfg, err := review.LoadConfig()
	if err != nil {
		return core{}, err
	}
	packs := map[string]bool{}
	cleanAll := map[string][]extraction.ClaimAdjudication{}
	for _, mode := range []extraction.ModeAnswers{extraction.SingleAnswers(res), extraction.LoopAnswers(ev)} {
		all, err := extraction.AdjudicateMode(res, packets, rcfg, mode)
		if err != nil {
			return core{}, fmt.Errorf("%s: %w", mode.Source, err)
		}
		mm, golden, err := score(all, checked, modeFloor(rcfg, mode.Source))
		if err != nil {
			return core{}, fmt.Errorf("%s: %w", mode.Source, err)
		}
		mm.Own = own[mode.Source]
		mm.Path = m.Shared.plus(mm.Own)
		m.Modes[mode.Source] = mm
		m.GoldenClaims = golden
		cleanAll[mode.Source] = all
		for _, a := range all {
			packs[a.Truth.Pack.String()] = true
		}
	}
	setup.Packs = slices.Sorted(maps.Keys(packs))

	return core{Setup: setup, Metrics: m, Clean: cleanAll, Routing: rcfg,
		Extraction: res.Metrics, LoopClassifier: extraction.ScoreClassifierRun(ev.Classifier(), res.Drafts)}, nil
}

func newSetup(cfg llm.Config, half string) (Setup, error) {
	ex, err := extraction.NewSetup(cfg, half)
	if err != nil {
		return Setup{}, err
	}
	loop, err := extraction.JobSetupOf(cfg, agent.JobAgentLoop)
	if err != nil {
		return Setup{}, err
	}
	return Setup{
		Half: half, Extraction: ex, AgentLoop: loop,
		LoopLimits:    LoopLimits{MaxTurns: agent.DefaultLimits.MaxTurns, TokenBudget: agent.DefaultLimits.TokenBudget},
		EngineVersion: rules.EngineVersion, RoutingSHA256: review.ConfigSHA256(),
	}, nil
}

// modeFloor is a mode's confidence floor in routing.yaml: a line under it has
// low_confidence on that line.
func modeFloor(c review.Config, source string) int64 {
	if source == ModeLoop {
		return c.Loop.ConfidenceFloor
	}
	return c.Single.ConfidenceFloor
}

// goldenCaseID is a golden packet's case in golden-cases.csv: the packet's ID
// without its "golden-" prefix.
func goldenCaseID(packet string) string { return strings.TrimPrefix(packet, "golden-") }

// checkedPayable is a case's hand-checked claim payable.
func checkedPayable(checked map[string][]engine.Row, id string) (int64, bool) {
	for _, r := range checked[id] {
		if r.Kind == "claim_payable" && r.HasPaise {
			return r.Paise, true
		}
	}
	return 0, false
}

// score is one mode's figures over every claim, and how many golden packets
// it compared with golden-cases.csv. A golden packet with no checked payable,
// or whose truth the engine pays differently from the checked figure, is an
// error: the packets and the CSV have drifted apart.
func score(all []extraction.ClaimAdjudication, checked map[string][]engine.Row, floor int64) (ModeMetrics, int, error) {
	mm := ModeMetrics{Claims: len(all), Reasons: map[string]int{}, Differ: []ClaimDiff{}, NotComputed: []ClaimNoRun{}, PerClaim: []ClaimLine{}}
	golden := 0
	for _, a := range all {
		o := a.Outcome
		mm.Computed.Of++
		mm.Payable.Of++
		mm.Routed.Of++
		for _, r := range o.Reasons {
			mm.Reasons[r]++
		}
		asked, askedV2 := whatWouldBeAsked(a)
		if len(asked) > 0 {
			mm.AskedClaims++
		}
		if len(askedV2) > 0 {
			mm.AskedV2Claims++
		}
		mm.PerClaim = append(mm.PerClaim, ClaimLine{Packet: a.Packet, Computed: o.Result != nil,
			Exact: o.Result != nil && o.Result.Payable == a.Truth.Payable, Reasons: o.Reasons, Asked: asked, AskedV2: askedV2})
		if len(o.Reasons) > 0 {
			mm.Routed.N++
		}
		if a.Group == extraction.GroupGolden {
			golden++
			want, ok := checkedPayable(checked, goldenCaseID(a.Packet))
			if !ok {
				return mm, 0, fmt.Errorf("%s: golden-cases.csv has no claim_payable for case %s", a.Packet, goldenCaseID(a.Packet))
			}
			if int64(a.Truth.Payable) != want {
				return mm, 0, fmt.Errorf("%s: the engine pays the truth %d, golden-cases.csv %d", a.Packet, int64(a.Truth.Payable), want)
			}
			mm.GoldenPayable.Of++
			if o.Result != nil && int64(o.Result.Payable) == want {
				mm.GoldenPayable.N++
			}
		}
		paid := map[string]int64{}
		if o.Result != nil {
			for _, l := range o.Result.Lines {
				paid[l.ID] = int64(l.Payable)
			}
		}
		byTruth := map[string]string{}
		for label, id := range a.TruthLine {
			byTruth[id] = label
		}
		for _, l := range a.Truth.Lines {
			mm.Lines.Of++
			if label := byTruth[l.ID]; label != "" {
				if p, ok := paid[label]; ok && p == int64(l.Payable) {
					mm.Lines.N++
				}
			}
		}
		if o.Result != nil {
			for _, adj := range o.Result.Adjustments {
				mm.ClauseRefs.Of++
				if _, ok := clauseOf(a.Pack, adj.Clause); ok {
					mm.ClauseRefs.N++
				}
			}
		}
		switch {
		case o.Result == nil:
			mm.RoutedWithoutRun++
			mm.NotComputed = append(mm.NotComputed, ClaimNoRun{Packet: a.Packet, Why: o.NotComputable, Reasons: o.Reasons})
		case o.Result.Payable == a.Truth.Payable:
			mm.Computed.N++
			mm.Payable.N++
		default:
			mm.Computed.N++
			causes, err := Causes(a, floor)
			if err != nil {
				return mm, 0, err
			}
			caught := Caught(causes)
			mm.Differ = append(mm.Differ, ClaimDiff{Packet: a.Packet, PayablePaise: int64(o.Result.Payable), TruthPaise: int64(a.Truth.Payable),
				Reasons: o.Reasons, Causes: causes, Caught: caught})
			if !caught {
				mm.SilentErrorsStrict++
			}
			if len(o.Reasons) == 0 {
				mm.SilentErrors++
			}
			if !slices.ContainsFunc(o.Reasons, func(r string) bool { return r != review.ReasonIncompletePacket }) {
				mm.SilentErrorsIgnoringIncompletePacket++
			}
		}
	}
	slices.SortFunc(mm.Differ, func(x, y ClaimDiff) int { return cmp.Compare(x.Packet, y.Packet) })
	slices.SortFunc(mm.NotComputed, func(x, y ClaimNoRun) int { return cmp.Compare(x.Packet, y.Packet) })
	return mm, golden, nil
}

// clauseOf is the pack's clause with this ID, if the adjustment cites one and the pack has it.
func clauseOf(p *rules.Pack, id string) (rules.Clause, bool) {
	if p == nil || id == "" {
		return rules.Clause{}, false
	}
	return p.Clause(id)
}

// whatWouldBeAsked is what each way of asking would request of the claim: the gating list's page
// types from the grouped parts and the claimed amount, and checklist_v2's missing claim documents
// with the classifier's categories (an investigation billed) and the computed payable, or the
// claimed amount where the engine didn't run. Both lists are empty, never nil.
func whatWouldBeAsked(a extraction.ClaimAdjudication) (asked, askedV2 []string) {
	asked, askedV2 = []string{}, []string{}
	present := jobs.PartTypes(a.Draft.Input.Parts)
	claimed := a.Draft.Context.ClaimedPaise
	for _, t := range jobs.GatingMissing(present, claimed) {
		asked = append(asked, string(t))
	}
	v2 := jobs.ContextV2{Surgery: a.Draft.Context.Surgery, ImplantBilled: a.Draft.Context.ImplantBilled, KYCAmountPaise: claimed}
	if a.Outcome.Result != nil {
		v2.KYCAmountPaise = int64(a.Outcome.Result.Payable)
	}
	if a.Classification != nil {
		for _, l := range a.Classification.Lines {
			if l.Category == rules.CategoryDiagnostics {
				v2.InvestigationBilled = true
			}
		}
	}
	for _, it := range jobs.ChecklistV2(present, v2) {
		if it.Required && !it.Present {
			askedV2 = append(askedV2, it.Numeral)
		}
	}
	return asked, askedV2
}
