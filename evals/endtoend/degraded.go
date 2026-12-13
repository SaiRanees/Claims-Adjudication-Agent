package endtoend

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/engine"
	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
)

// The degraded set (week 8, session 3, ADR 0028): the dev half's scenarios drawn again as bad scans
// and phone photos, so every page has no text layer, replayed from the set's own cassettes through
// both modes. Nothing here enters the dev half's figures, misses, setup or verdict, and nothing is
// tuned on it. Its keys are its own and are reported, not held, until the test half has run.

// DegradedMetrics are the set's figures.
type DegradedMetrics struct {
	// Claims is the packets of the set's dev half, the denominator of every claim ratio.
	Claims int `json:"claims"`
	// Pages and the figures after it are the extraction's, scored against the truth the clean
	// packet has: page types, true parts, then the lines of every bill.
	Pages                 extraction.Ratio `json:"page_types"`
	Parts                 extraction.Ratio `json:"parts_exact"`
	PagesWithoutTextLayer int              `json:"pages_without_text_layer"`
	LineRecall            extraction.Ratio `json:"line_recall"`
	AmountExact           extraction.Ratio `json:"amount_exact"`
	// WrongAmounts are matched lines whose first-pass amount is wrong. The rest says what the
	// second pass did about each: AgreedWrong are those in a range whose second pass agreed as the
	// code reads values (a repeated misreading the pass can't catch), Disagreed those in a range it
	// flagged, NotReread those on a page no second pass covers.
	WrongAmounts          int `json:"wrong_amounts"`
	WrongAmountsAgreed    int `json:"wrong_amounts_agreed"`
	WrongAmountsDisagreed int `json:"wrong_amounts_disagreed"`
	WrongAmountsNotReread int `json:"wrong_amounts_not_reread"`
	// SecondPass counts what the second reading did.
	SecondPass SecondPassMetrics          `json:"second_pass"`
	Modes      map[string]DegradedMode    `json:"modes"`
	MissCount  int                        `json:"miss_count"`
	Misses     []extraction.Miss          `json:"misses"`
	PerClaim   map[string][]DegradedClaim `json:"per_claim"`
}

// SecondPassMetrics are the second readings of the set's bills and discharge summaries.
type SecondPassMetrics struct {
	// Ranges are the ranges read twice. Agreed ranges had no difference as the code reads values,
	// Differed ranges had at least one, Unconfirmed ranges had no second answer to compare.
	Ranges      int `json:"ranges"`
	Agreed      int `json:"agreed"`
	Differed    int `json:"differed"`
	Unconfirmed int `json:"unconfirmed"`
	// Pairs are the first and second raw answers found in the cassettes, ByteIdentical those that
	// are the same byte for byte. A pair that differs in bytes may still agree as the code reads it.
	Pairs         int `json:"pairs"`
	ByteIdentical int `json:"byte_identical"`
}

// DegradedMode is one mode's figures on the set and on the same scenarios drawn clean.
type DegradedMode struct {
	Degraded DegradedFigures `json:"degraded"`
	Clean    DegradedFigures `json:"clean"`
}

// DegradedFigures are one mode's claim-level figures over the set's scenarios.
type DegradedFigures struct {
	Computed                             Ratio `json:"computed"`
	Payable                              Ratio `json:"payable"`
	Routed                               Ratio `json:"routed"`
	SilentErrors                         int   `json:"silent_errors"`
	SilentErrorsIgnoringIncompletePacket int   `json:"silent_errors_ignoring_incomplete_packet"`
	SilentErrorsStrict                   int   `json:"silent_errors_strict"`
}

// DegradedClaim is one packet's outcome in one mode, degraded and clean, in the set's order.
type DegradedClaim struct {
	Packet        string   `json:"packet"`
	Mode          string   `json:"mode"`
	Computed      bool     `json:"computed"`
	Exact         bool     `json:"exact"`
	Reasons       []string `json:"reasons"`
	CleanComputed bool     `json:"clean_computed"`
	CleanExact    bool     `json:"clean_exact"`
}

// figuresOf is a mode's claim-level figures over a set of claims, by the dev half's definitions.
func figuresOf(all []extraction.ClaimAdjudication, checked map[string][]engine.Row, claims int, floor int64) (DegradedFigures, error) {
	mm, _, err := score(all, checked, floor)
	if err != nil {
		return DegradedFigures{}, err
	}
	return DegradedFigures{
		Computed:                             Ratio{N: mm.Computed.N, Of: claims},
		Payable:                              Ratio{N: mm.Payable.N, Of: claims},
		Routed:                               Ratio{N: mm.Routed.N, Of: claims},
		SilentErrors:                         mm.SilentErrors,
		SilentErrorsIgnoringIncompletePacket: mm.SilentErrorsIgnoringIncompletePacket,
		SilentErrorsStrict:                   mm.SilentErrorsStrict,
	}, nil
}

// rawOutput reads the recorded answer of one request of a job from a cassette directory.
func rawOutput(dir, job, hash string) (string, bool, error) {
	b, err := os.ReadFile(filepath.Join(dir, job, hash+".json"))
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	var c llm.Cassette
	if err := json.Unmarshal(b, &c); err != nil {
		return "", false, fmt.Errorf("%s/%s: %w", job, hash, err)
	}
	return c.Output, true, nil
}

// secondPassFigures counts what the second readings did, from the extraction's own results and the
// cassettes' raw answers.
func secondPassFigures(res extraction.Result, cassettes string) (SecondPassMetrics, error) {
	var out SecondPassMetrics
	add := func(job string, attempts []jobs.Attempt, sp *jobs.SecondPass) error {
		if sp != nil {
			for _, r := range sp.Ranges {
				out.Ranges++
				switch {
				case r.Unconfirmed != "":
					out.Unconfirmed++
				case len(r.Differences) > 0:
					out.Differed++
				default:
					out.Agreed++
				}
			}
		}
		for _, second := range attempts {
			if second.Sample != jobs.SecondSample || second.Outcome != "ok" {
				continue
			}
			i := slices.IndexFunc(attempts, func(a jobs.Attempt) bool {
				return a.Sample == 0 && a.Kind == second.Kind && a.First == second.First && a.Last == second.Last && a.Outcome == "ok"
			})
			if i < 0 {
				continue
			}
			a, okA, err := rawOutput(cassettes, job, attempts[i].Hash)
			if err != nil {
				return err
			}
			b, okB, err := rawOutput(cassettes, job, second.Hash)
			if err != nil {
				return err
			}
			if !okA || !okB {
				continue
			}
			out.Pairs++
			if a == b {
				out.ByteIdentical++
			}
		}
		return nil
	}
	for _, r := range res.Runs[:min(1, len(res.Runs))] {
		for _, b := range r.Results {
			if err := add(jobs.JobLineItems, b.Got.Attempts, b.Got.SecondPass); err != nil {
				return out, err
			}
		}
	}
	for _, f := range res.FactsRun.Results {
		if err := add(jobs.JobClaimFacts, f.Got.Attempts, f.Got.SecondPass); err != nil {
			return out, err
		}
	}
	return out, nil
}

// wrongAmounts sorts the matched lines whose first-pass amount is wrong by what the second pass
// said about the range that holds them.
func wrongAmounts(res extraction.Result, m *DegradedMetrics) {
	for _, r := range res.Runs[:min(1, len(res.Runs))] {
		for _, b := range r.Results {
			if !b.Bill.Found || b.Failed {
				continue
			}
			match := extraction.MatchLines(b.Got.Lines, b.Bill.Truth.Lines)
			for j, i := range match {
				if i < 0 {
					continue
				}
				l, t := b.Got.Lines[i], b.Bill.Truth.Lines[j]
				if l.Amount != nil && l.Amount.Paise == t.Amount.Paise {
					continue
				}
				m.WrongAmounts++
				var rng *jobs.RangeComparison
				if b.Got.SecondPass != nil {
					for k := range b.Got.SecondPass.Ranges {
						if c := &b.Got.SecondPass.Ranges[k]; l.Page >= c.First && l.Page <= c.Last {
							rng = c
						}
					}
				}
				switch {
				case rng == nil:
					m.WrongAmountsNotReread++
				case rng.Unconfirmed != "" || len(rng.Differences) > 0:
					m.WrongAmountsDisagreed++
				default:
					m.WrongAmountsAgreed++
				}
			}
		}
	}
}

// runDegraded replays the set's dev half from cassettes, with no key, scores the extraction and
// both modes, and sets each mode beside the same scenarios drawn clean (clean, from the dev half's
// own claims).
func runDegraded(ctx context.Context, cfg llm.Config, rcfg review.Config, cassettes string, pdfium *documents.PDFium,
	clean map[string][]extraction.ClaimAdjudication) (*DegradedMetrics, error) {
	entries, err := extraction.DegradedDev()
	if err != nil {
		return nil, err
	}
	packets, err := extraction.PrepareDegraded(ctx, pdfium, entries)
	if err != nil {
		return nil, err
	}
	log := &extraction.CallLog{}
	client, err := llm.NewClient(llm.Options{Mode: llm.ModeReplay, Cassettes: llm.NewCassetteStore(cassettes), Config: cfg, Observe: log.Observe})
	if err != nil {
		return nil, err
	}
	run, err := extraction.RunDegraded(ctx, client, cfg, log, packets)
	if err != nil {
		return nil, err
	}
	checked, err := engine.Checked()
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	for _, e := range entries {
		ids[e.Scenario] = true
	}
	em := run.Result.Metrics
	group := em.Classification[extraction.GroupDegraded]
	m := &DegradedMetrics{
		Claims: len(entries), Modes: map[string]DegradedMode{}, Misses: []extraction.Miss{},
		PerClaim: map[string][]DegradedClaim{},
		Pages:    group.Types, Parts: group.Parts, PagesWithoutTextLayer: group.NoTextLayer,
		LineRecall: em.Lines[extraction.GroupDegraded].Recall, AmountExact: em.Lines[extraction.GroupDegraded].Amount,
	}
	wrongAmounts(run.Result, m)
	if m.SecondPass, err = secondPassFigures(run.Result, cassettes); err != nil {
		return nil, err
	}
	for _, miss := range append(slices.Clone(em.Misses), run.Loops.Misses...) {
		if workerJob(cfg, miss.Job, miss.Model) {
			m.Misses = append(m.Misses, miss)
		}
	}
	m.MissCount = len(m.Misses)
	for _, mode := range []extraction.ModeAnswers{extraction.SingleAnswers(run.Result), extraction.LoopAnswers(run.Loops)} {
		all, err := extraction.AdjudicateMode(run.Result, packets, rcfg, mode)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", mode.Source, err)
		}
		floor := modeFloor(rcfg, mode.Source)
		var dm DegradedMode
		if dm.Degraded, err = figuresOf(all, checked, len(entries), floor); err != nil {
			return nil, fmt.Errorf("%s: %w", mode.Source, err)
		}
		cleanSet := slices.DeleteFunc(slices.Clone(clean[mode.Source]), func(a extraction.ClaimAdjudication) bool { return !ids[a.Packet] })
		if dm.Clean, err = figuresOf(cleanSet, checked, len(entries), floor); err != nil {
			return nil, fmt.Errorf("%s clean: %w", mode.Source, err)
		}
		m.Modes[mode.Source] = dm

		cleanBy := map[string]extraction.ClaimAdjudication{}
		for _, a := range cleanSet {
			cleanBy[a.Packet] = a
		}
		degradedBy := map[string]extraction.ClaimAdjudication{}
		for _, a := range all {
			degradedBy[a.Packet] = a
		}
		claims := make([]DegradedClaim, 0, len(entries))
		for _, e := range entries {
			c := DegradedClaim{Packet: e.Scenario, Mode: mode.Source, Reasons: []string{}}
			if a, ok := degradedBy[e.Scenario]; ok {
				c.Computed = a.Outcome.Result != nil
				c.Exact = c.Computed && a.Outcome.Result.Payable == a.Truth.Payable
				c.Reasons = append(c.Reasons, a.Outcome.Reasons...)
			}
			if a, ok := cleanBy[e.Scenario]; ok {
				c.CleanComputed = a.Outcome.Result != nil
				c.CleanExact = c.CleanComputed && a.Outcome.Result.Payable == a.Truth.Payable
			}
			claims = append(claims, c)
		}
		m.PerClaim[mode.Source] = claims
	}
	return m, nil
}
