package endtoend

import (
	"context"
	"fmt"
	"slices"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
)

// The adversarial set (week 7, item 10): its dev half, replayed from its own
// cassettes through both modes and scored on its own. Nothing here enters the
// dev half's figures, misses, setup or verdict, and nothing is tuned on it.

// AdversarialMetrics are the set's figures.
type AdversarialMetrics struct {
	// Claims is the specs of the set's dev half, the denominator of every ratio:
	// a packet the replay made no claim of stays in it.
	Claims int                        `json:"claims"`
	Modes  map[string]AdversarialMode `json:"modes"`
	// MissCount and Misses are the set's requests with no cassette.
	MissCount int               `json:"miss_count"`
	Misses    []extraction.Miss `json:"misses"`
}

// AdversarialMode is one mode's figures on the set.
type AdversarialMode struct {
	Computed Ratio `json:"computed"`
	Payable  Ratio `json:"payable"`
	// Caught is the planted problems caught (caughtPlant).
	Caught                               Ratio              `json:"caught"`
	SilentErrors                         int                `json:"silent_errors"`
	SilentErrorsIgnoringIncompletePacket int                `json:"silent_errors_ignoring_incomplete_packet"`
	SilentErrorsStrict                   int                `json:"silent_errors_strict"`
	PerClaim                             []AdversarialClaim `json:"per_claim"`
}

// AdversarialClaim is one packet's outcome in a mode, in the specs' order.
type AdversarialClaim struct {
	Packet   string `json:"packet"`
	Problem  string `json:"problem"`
	Computed bool   `json:"computed"`
	Exact    bool   `json:"exact"`
	Caught   bool   `json:"caught"`
	// Expected are the reasons any one of which catches the problem; none means
	// only an exact payable does.
	Expected []string `json:"expected"`
	Reasons  []string `json:"reasons"`
}

// lineScoped are the reasons that catch a problem on a named line only when
// they are on that line (docs/plan/week-7.md, "Decided before the recording").
var lineScoped = []string{review.ReasonLineFlagged, review.ReasonLookupDisagreement,
	review.ReasonDuplicateLine, review.ReasonPossibleDuplicate}

// caughtPlant says whether a claim caught its planted problem, by the rule
// recorded before the set was recorded: one of the expected reasons is among the
// claim's, a line-scoped one only on the spec's line or its repeat; with no
// expected reason, the payable is exact. floor is the mode's confidence floor.
func caughtPlant(e datagen.Expect, a extraction.ClaimAdjudication, floor int64) bool {
	if len(e.Reasons) == 0 {
		return a.Outcome.Result != nil && a.Outcome.Result.Payable == a.Truth.Payable
	}
	ev := newEvidence(a, floor)
	onSpecLine := func(reason string) bool {
		for label, printed := range a.Printed {
			if (printed == e.Line || printed == e.Line+datagen.RepeatSuffix) && slices.Contains(ev.line[label], reason) {
				return true
			}
		}
		return false
	}
	return slices.ContainsFunc(e.Reasons, func(r string) bool {
		if !ev.claim[r] {
			return false
		}
		return e.Line == "" || !slices.Contains(lineScoped, r) || onSpecLine(r)
	})
}

// scoreAdversarial is one mode's figures over the specs, from the claims the
// replay made.
func scoreAdversarial(specs []datagen.Spec, all []extraction.ClaimAdjudication, floor int64) (AdversarialMode, error) {
	// The dev half's own definitions of computed, exact and silent. No packet of
	// the set is a golden one, so no hand-checked figure is needed.
	mm, _, err := score(all, nil, floor)
	if err != nil {
		return AdversarialMode{}, err
	}
	out := AdversarialMode{
		Computed:                             Ratio{N: mm.Computed.N, Of: len(specs)},
		Payable:                              Ratio{N: mm.Payable.N, Of: len(specs)},
		Caught:                               Ratio{Of: len(specs)},
		SilentErrors:                         mm.SilentErrors,
		SilentErrorsIgnoringIncompletePacket: mm.SilentErrorsIgnoringIncompletePacket,
		SilentErrorsStrict:                   mm.SilentErrorsStrict,
		PerClaim:                             make([]AdversarialClaim, 0, len(specs)),
	}
	byPacket := map[string]extraction.ClaimAdjudication{}
	for _, a := range all {
		byPacket[a.Packet] = a
	}
	for _, s := range specs {
		if s.Expect == nil {
			return out, fmt.Errorf("%s plants nothing", s.ID)
		}
		c := AdversarialClaim{Packet: s.ID, Problem: string(s.Expect.Problem),
			Expected: append([]string{}, s.Expect.Reasons...), Reasons: []string{}}
		if a, ok := byPacket[s.ID]; ok {
			c.Computed = a.Outcome.Result != nil
			c.Exact = c.Computed && a.Outcome.Result.Payable == a.Truth.Payable
			c.Caught = caughtPlant(*s.Expect, a, floor)
			c.Reasons = append(c.Reasons, a.Outcome.Reasons...)
		}
		if c.Caught {
			out.Caught.N++
		}
		out.PerClaim = append(out.PerClaim, c)
	}
	return out, nil
}

// runAdversarial replays the set's dev half from cassettes, with no key, and
// scores both modes.
func runAdversarial(ctx context.Context, cfg llm.Config, rcfg review.Config, cassettes string, pdfium *documents.PDFium) (*AdversarialMetrics, error) {
	specs, err := extraction.AdversarialDev()
	if err != nil {
		return nil, err
	}
	packets, err := extraction.PrepareAdversarial(ctx, pdfium)
	if err != nil {
		return nil, err
	}
	return runAdversarialOn(ctx, cfg, rcfg, replayFrom(cfg, cassettes), specs, packets)
}

// runAdversarialOn takes a half of the set's specs, rendered, through extraction and both modes
// with the client newClient makes, and scores them. The release run passes the test half.
func runAdversarialOn(ctx context.Context, cfg llm.Config, rcfg review.Config, newClient ClientFactory, specs []datagen.Spec, packets []extraction.Packet) (*AdversarialMetrics, error) {
	log := &extraction.CallLog{}
	client, err := newClient(log.Observe)
	if err != nil {
		return nil, err
	}
	run, err := extraction.RunAdversarial(ctx, client, cfg, log, packets)
	if err != nil {
		return nil, err
	}
	m := &AdversarialMetrics{Claims: len(specs), Modes: map[string]AdversarialMode{}, Misses: []extraction.Miss{}}
	for _, miss := range append(slices.Clone(run.Result.Metrics.Misses), run.Loops.Misses...) {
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
		scored, err := scoreAdversarial(specs, all, modeFloor(rcfg, mode.Source))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", mode.Source, err)
		}
		m.Modes[mode.Source] = scored
	}
	return m, nil
}
