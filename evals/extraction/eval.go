package extraction

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/prompts"
)

// CompareBills is how many bills, the first in claim order, each compare
// variant in models.yaml is recorded and compared on.
const CompareBills = 10

func pageKey(file string, page int) string { return file + "#" + strconv.Itoa(page) }

func errNoTruth(packet, page string) error {
	return fmt.Errorf("%s: no truth for page %s", packet, page)
}

func errNoPrices(model string) error { return fmt.Errorf("no prices configured for model %s", model) }

// CallLog collects what a client's Observe sees.
type CallLog struct {
	mu    sync.Mutex
	calls []llm.CallRecord
}

// Observe is an llm.Options.Observe.
func (l *CallLog) Observe(c llm.CallRecord) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, c)
}

// Calls returns the calls seen so far.
func (l *CallLog) Calls() []llm.CallRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.calls)
}

// Setup is what the run evaluated: the generator, the half, and each job's
// model, settings and prompt. It is compared between runs with the
// metrics, so a report always names what made its numbers.
type Setup struct {
	GeneratorVersion string     `json:"generator_version"`
	Half             string     `json:"half"`
	Jobs             []JobSetup `json:"jobs"`
	// Compare are the variants recorded on the first CompareBills bills.
	Compare      []JobSetup `json:"compare"`
	CompareBills int        `json:"compare_bills"`
}

// JobSetup is one job's model and settings, and its prompt's SHA-256.
type JobSetup struct {
	Job             string `json:"job"`
	Provider        string `json:"provider"`
	Model           string `json:"model"`
	Thinking        string `json:"thinking"`
	MaxOutputTokens int    `json:"max_output_tokens"`
	PromptVersion   string `json:"prompt_version"`
	PromptSHA256    string `json:"prompt_sha256"`
	SchemaVersion   string `json:"schema_version"`
}

func jobSetup(cfg llm.Config, job string) (JobSetup, error) {
	j, ok := cfg.Jobs[job]
	if !ok {
		return JobSetup{}, fmt.Errorf("no job %s in config", job)
	}
	text, err := prompts.Load(job, j.Provider, j.PromptVersion)
	if err != nil {
		return JobSetup{}, err
	}
	sum := sha256.Sum256(text)
	return JobSetup{
		Job: job, Provider: j.Provider, Model: j.Model, Thinking: j.Thinking, MaxOutputTokens: j.MaxOutputTokens,
		PromptVersion: j.PromptVersion, PromptSHA256: hex.EncodeToString(sum[:]), SchemaVersion: j.SchemaVersion,
	}, nil
}

// NewSetup describes cfg's jobs and compare variants for a half.
func NewSetup(cfg llm.Config, half string) (Setup, error) {
	s := Setup{GeneratorVersion: datagen.Version, Half: half, CompareBills: CompareBills, Jobs: []JobSetup{}, Compare: []JobSetup{}}
	for _, job := range []string{jobs.JobPageClassification, jobs.JobLineItems, jobs.JobClaimFacts, jobs.JobLineClassifier} {
		j, err := jobSetup(cfg, job)
		if err != nil {
			return s, err
		}
		s.Jobs = append(s.Jobs, j)
		for _, v := range cfg.Compare[job] {
			vc, err := cfg.WithVariant(job, v.Model)
			if err != nil {
				return s, err
			}
			j, err := jobSetup(vc, job)
			if err != nil {
				return s, err
			}
			s.Compare = append(s.Compare, j)
		}
	}
	return s, nil
}

// Usage is one job and model's tokens and cost over a run, with the pages
// and packets it read, for the per-page and per-packet figures.
type Usage struct {
	Job            string `json:"job"`
	Model          string `json:"model"`
	Calls          int    `json:"calls"`
	InputTokens    int64  `json:"input_tokens"`
	OutputTokens   int64  `json:"output_tokens"`
	ThinkingTokens int64  `json:"thinking_tokens"`
	CostMicros     int64  `json:"cost_usd_micros"`
	Pages          int    `json:"pages"`
	Packets        int    `json:"packets"`
}

// Comparison sets each model's line items side by side on the first
// CompareBills bills, scored only on the bills every model answered.
type Comparison struct {
	Job   string `json:"job"`
	Bills int    `json:"bills"`
	// Answered are the bills every model answered; the comparison is
	// partial while it is less than Bills.
	Answered int           `json:"answered"`
	Partial  bool          `json:"partial"`
	Models   []ModelScores `json:"models"`
}

// ModelScores are one model's line-item scores in a comparison.
type ModelScores struct {
	Model string `json:"model"`
	Lines Lines  `json:"lines"`
}

// Metrics are a run's numbers. CI compares them, with the setup, with the
// latest committed report.
type Metrics struct {
	// Packets per group: golden, seeded and all.
	Packets        map[string]int            `json:"packets"`
	Classification map[string]Classification `json:"classification"`
	Lines          map[string]Lines          `json:"lines"`
	// Layouts are the line items of every packet by bill layout.
	Layouts map[string]Lines `json:"layouts"`
	// FactsPrinted counts what the packets print (printed.go), and Facts
	// scores the claim-facts job against it, per group.
	FactsPrinted map[string]FactsPrinted `json:"facts_printed"`
	Facts        map[string]Facts        `json:"facts"`
	// Normalization scores the draft of the engine's facts per group. The
	// checklist the packet derives is scored in Classification.
	Normalization map[string]Normalization `json:"normalization"`
	// LineClassifier scores the line classifier per group (week 5). It is
	// absent from a report until the classifier is recorded, and the thresholds
	// hold it only then.
	LineClassifier map[string]Classifier `json:"line_classifier,omitempty"`
	// NeverSeen are the page types the half's truth never shows.
	NeverSeen  []string    `json:"page_types_never_seen"`
	Usage      []Usage     `json:"usage"`
	Comparison *Comparison `json:"comparison"`
	// Misses are the requests with no answer, which a record run fills.
	Misses []Miss `json:"misses"`
}

// Result is a run's metrics with what it did, for tests and the report.
type Result struct {
	Metrics    Metrics
	Classified []ClassifiedPacket
	// Runs are line items through the job's model, then each compare
	// variant.
	Runs []LineRun
	// FactsRun is the claim-facts job over every discharge summary.
	FactsRun FactsRun
	// ClassifierRun is the line classifier over every claim whose draft was
	// made.
	ClassifierRun ClassifierRun
	// Drafts are the packets normalised, in the order of Classified.
	Drafts []PacketDraft
	// Latency is each job and model's provider latency, without replays.
	Latency []Latency
}

// Latency is one job and model's provider latency in a live or record
// run, in milliseconds. A replay has none: cassettes hold no latency.
type Latency struct {
	Job   string `json:"job"`
	Model string `json:"model"`
	Calls int    `json:"calls"`
	P50ms int64  `json:"p50_ms"`
	P95ms int64  `json:"p95_ms"`
}

// Evaluate runs the pipeline on prepared packets through client and scores
// it against their truth: classification and grouping on every packet,
// line items on every bill through the job's model, then each compare
// variant on the first CompareBills bills. log must be the client's
// Observe. A stop error (a daily limit, a 429, the spending cap) ends the
// run and is returned.
func Evaluate(ctx context.Context, client *llm.Client, cfg llm.Config, log *CallLog, packets []Packet) (Result, error) {
	var res Result
	m := Metrics{
		Packets: map[string]int{}, Classification: map[string]Classification{}, Lines: map[string]Lines{},
		Layouts: map[string]Lines{}, Usage: []Usage{}, Misses: []Miss{}, NeverSeen: []string{},
		FactsPrinted: map[string]FactsPrinted{}, Facts: map[string]Facts{}, Normalization: map[string]Normalization{},
	}
	seen := map[jobs.PageType]bool{}
	var bills []Bill
	var summaries []FactsItem
	missedSummaries := map[string]Facts{} // by group
	notFound := map[string]Lines{}        // by group
	notFoundLayout := map[string]Lines{}
	for _, pk := range packets {
		m.Packets[pk.Group]++
		m.Packets[GroupAll]++
		for _, d := range pk.Truth.Documents {
			seen[PageTypeOf(d)] = true
		}
		printed := PrintedFacts(pk.Truth)
		for _, g := range []string{pk.Group, GroupAll} {
			fp, ok := m.FactsPrinted[g]
			if !ok {
				fp = newFactsPrinted()
			}
			fp.add(printed)
			m.FactsPrinted[g] = fp
		}
		c, err := ClassifyPacket(ctx, client, cfg, pk)
		if err != nil {
			return res, err
		}
		res.Classified = append(res.Classified, c)
		m.Misses = append(m.Misses, c.Misses...)
		if !c.Complete() {
			continue
		}
		s, err := scoreClassification(c)
		if err != nil {
			return res, err
		}
		for _, g := range []string{pk.Group, GroupAll} {
			cs := m.Classification[g]
			cs.plus(s)
			m.Classification[g] = cs
		}
		bs, err := Bills(c)
		if err != nil {
			return res, err
		}
		bills = append(bills, bs...)
		fs, err := FactsItems(c)
		if err != nil {
			return res, err
		}
		summaries = append(summaries, fs...)
		for _, d := range pk.Truth.Other {
			if d.Type != datagen.DocDischargeSummary || slices.ContainsFunc(fs, func(f FactsItem) bool { return f.Found && f.Truth.Document == d.Document }) {
				continue
			}
			nf := notFoundFacts(d)
			for _, g := range []string{pk.Group, GroupAll} {
				cur := missedSummaries[g]
				cur.plus(nf)
				missedSummaries[g] = cur
			}
		}
		for _, tb := range pk.Truth.Bills {
			if !slices.ContainsFunc(bs, func(b Bill) bool { return b.Found && b.Truth.Document == tb.Document }) {
				nf := notFoundLines(tb)
				for _, g := range []string{pk.Group, GroupAll} {
					l := notFound[g]
					l.plus(nf)
					notFound[g] = l
				}
				lay := layoutOf(Bill{Found: true, Truth: tb})
				l := notFoundLayout[lay]
				l.plus(nf)
				notFoundLayout[lay] = l
			}
		}
	}
	for _, pt := range jobs.PageTypes() {
		if !seen[pt] {
			m.NeverSeen = append(m.NeverSeen, string(pt))
		}
	}

	main, err := ExtractBills(ctx, client, cfg, bills)
	if err != nil {
		return res, err
	}
	res.Runs = append(res.Runs, main)
	m.Misses = append(m.Misses, main.Misses...)
	for _, r := range main.Results {
		s := scoreBill(r)
		for _, g := range []string{r.Bill.Group, GroupAll} {
			l := m.Lines[g]
			l.plus(s)
			m.Lines[g] = l
		}
		lay := layoutOf(r.Bill)
		l := m.Layouts[lay]
		l.plus(s)
		m.Layouts[lay] = l
	}
	for g, nf := range notFound {
		l := m.Lines[g]
		l.plus(nf)
		m.Lines[g] = l
	}
	for lay, nf := range notFoundLayout {
		l := m.Layouts[lay]
		l.plus(nf)
		m.Layouts[lay] = l
	}

	facts, err := ExtractAllFacts(ctx, client, cfg, summaries)
	if err != nil {
		return res, err
	}
	res.FactsRun = facts
	m.Misses = append(m.Misses, facts.Misses...)
	for _, r := range facts.Results {
		s := scoreFacts(r)
		for _, g := range []string{r.Item.Group, GroupAll} {
			cur, ok := m.Facts[g]
			if !ok {
				cur = newFacts()
			}
			cur.plus(s)
			m.Facts[g] = cur
		}
	}
	for g, nf := range missedSummaries {
		cur, ok := m.Facts[g]
		if !ok {
			cur = newFacts()
		}
		cur.plus(nf)
		m.Facts[g] = cur
	}
	// Every group is listed, so a group with no discharge summary reads 0.
	for _, g := range []string{GroupGolden, GroupSeeded, GroupAll} {
		if _, ok := m.Facts[g]; !ok {
			m.Facts[g] = newFacts()
		}
	}

	if err := normalizeAll(&res, &m, packets, main, facts); err != nil {
		return res, err
	}

	// The line classifier reads each claim's draft, so it runs on the drafts
	// that were made. A stop ends the run with what was done, as for every job.
	crun, cscores, err := classifyDrafts(ctx, client, cfg, res.Drafts, packets)
	res.ClassifierRun = crun
	m.Misses = append(m.Misses, crun.Misses...)
	if err != nil {
		return res, err
	}
	m.LineClassifier = cscores

	variants := cfg.Compare[jobs.JobLineItems]
	if len(variants) > 0 {
		slice := bills[:min(CompareBills, len(bills))]
		runs := []LineRun{main}
		for _, v := range variants {
			vc, err := cfg.WithVariant(jobs.JobLineItems, v.Model)
			if err != nil {
				return res, err
			}
			run, err := ExtractBills(ctx, client, vc, slice)
			if err != nil {
				return res, err
			}
			res.Runs = append(res.Runs, run)
			runs = append(runs, run)
			m.Misses = append(m.Misses, run.Misses...)
		}
		m.Comparison = compare(slice, runs)
	}
	m.Usage = usage(log.Calls(), res, cfg.Jobs[jobs.JobPageClassification].Model)
	res.Latency = latency(log.Calls())
	res.Metrics = m
	return res, nil
}

// compare scores each run on the bills of slice that every run answered.
func compare(slice []Bill, runs []LineRun) *Comparison {
	answered := func(run LineRun) map[string]BillResult {
		out := map[string]BillResult{}
		for _, r := range run.Results {
			out[r.Bill.String()] = r
		}
		return out
	}
	byRun := make([]map[string]BillResult, len(runs))
	for i, run := range runs {
		byRun[i] = answered(run)
	}
	var common []string
	for _, b := range slice {
		ok := true
		for _, a := range byRun {
			if _, has := a[b.String()]; !has {
				ok = false
			}
		}
		if ok {
			common = append(common, b.String())
		}
	}
	c := &Comparison{Job: jobs.JobLineItems, Bills: len(slice), Answered: len(common), Partial: len(common) < len(slice)}
	for i, run := range runs {
		var l Lines
		for _, name := range common {
			l.plus(scoreBill(byRun[i][name]))
		}
		c.Models = append(c.Models, ModelScores{Model: run.Model, Lines: l})
	}
	return c
}

type usageKey struct{ job, model string }

// usage sums each job and model's calls, in a fixed order: classification,
// then line items by run.
func usage(calls []llm.CallRecord, res Result, classModel string) []Usage {
	sums := map[usageKey]*Usage{}
	for _, c := range calls {
		k := usageKey{c.Job, c.Model}
		u := sums[k]
		if u == nil {
			u = &Usage{Job: c.Job, Model: c.Model}
			sums[k] = u
		}
		u.Calls++
		u.InputTokens += c.Usage.InputTokens
		u.OutputTokens += c.Usage.OutputTokens
		u.ThinkingTokens += c.Usage.ThinkingTokens
		u.CostMicros += c.CostMicros
	}
	for _, c := range res.Classified {
		if u := sums[usageKey{jobs.JobPageClassification, classModel}]; u != nil && len(c.Pages) > 0 {
			u.Pages += len(c.Pages)
			u.Packets++
		}
	}
	for _, run := range res.Runs {
		u := sums[usageKey{jobs.JobLineItems, run.Model}]
		if u == nil {
			continue
		}
		packets := map[string]bool{}
		for _, r := range run.Results {
			u.Pages += r.Bill.In.Part.LastPage - r.Bill.In.Part.FirstPage + 1
			packets[r.Bill.Packet] = true
		}
		u.Packets += len(packets)
	}
	if u := sums[usageKey{jobs.JobClaimFacts, res.FactsRun.Model}]; u != nil {
		packets := map[string]bool{}
		for _, r := range res.FactsRun.Results {
			u.Pages += r.Item.In.Part.LastPage - r.Item.In.Part.FirstPage + 1
			packets[r.Item.Packet] = true
		}
		u.Packets += len(packets)
	}
	// The classifier reads a claim, not a page: Packets are the claims it
	// answered, so the report's per-packet figures are per claim.
	if u := sums[usageKey{jobs.JobLineClassifier, res.ClassifierRun.Model}]; u != nil {
		u.Packets += len(res.ClassifierRun.Results)
	}
	out := make([]Usage, 0, len(sums))
	for _, u := range sums {
		out = append(out, *u)
	}
	slices.SortFunc(out, func(a, b Usage) int { return cmp.Or(cmp.Compare(a.Job, b.Job), cmp.Compare(a.Model, b.Model)) })
	return out
}

// latency is each job and model's p50 and p95 over its provider calls,
// nearest rank. Replayed calls have no latency and are left out.
func latency(calls []llm.CallRecord) []Latency {
	by := map[usageKey][]time.Duration{}
	for _, c := range calls {
		if !c.Replayed {
			k := usageKey{c.Job, c.Model}
			by[k] = append(by[k], c.Elapsed)
		}
	}
	var out []Latency
	for _, k := range slices.SortedFunc(maps.Keys(by), func(a, b usageKey) int {
		return cmp.Or(cmp.Compare(a.job, b.job), cmp.Compare(a.model, b.model))
	}) {
		d := by[k]
		slices.Sort(d)
		rank := func(p int) int64 { return d[max(0, (p*len(d)+99)/100-1)].Milliseconds() }
		out = append(out, Latency{Job: k.job, Model: k.model, Calls: len(d), P50ms: rank(50), P95ms: rank(95)})
	}
	return out
}

// JobSetupOf describes one job of cfg: its model, settings and prompt's
// SHA-256. The end-to-end eval names the agent loop's with it.
func JobSetupOf(cfg llm.Config, job string) (JobSetup, error) { return jobSetup(cfg, job) }
