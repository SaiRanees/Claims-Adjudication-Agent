package endtoend

import (
	"context"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/agent"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// ReleaseEstimate is what the release run would ask, before any call: the extraction's first
// attempts and the classifier's one request a claim exactly, the loop's turns as a projection.
// Nothing here calls a model.
type ReleaseEstimate struct {
	Claims, AdversarialClaims int
	// Stored is the answers already in the store, which a resume doesn't ask again.
	Stored int
	// Extraction is the first attempts of every page, bill range and discharge summary the store
	// lacks, with their cost at most (the free tier's prices are $0). Re-asks, re-extractions and
	// splits can't be known before the answers. ExtractionCalls is its calls in all.
	Extraction      extraction.Estimate
	ExtractionCalls int
	// ClassifierCalls is one request a claim, for the single call.
	ClassifierCalls int
	// LoopTypical projects the loop's requests at the dev half's average a claim
	// (TurnsPerClaimX100, in hundredths), and LoopWorst at the turn limit every claim.
	LoopTypical, LoopWorst int
	TurnsPerClaimX100      int
	MaxTurns               int
	// Model is the one model every job runs on, and DailyCap its requests a day.
	Model    string
	DailyCap int
}

// Typical is the calls the whole run would ask at the dev half's loop average.
func (e ReleaseEstimate) Typical() int { return e.ExtractionCalls + e.ClassifierCalls + e.LoopTypical }

// Worst is the calls the whole run would ask if every claim used every loop turn.
func (e ReleaseEstimate) Worst() int { return e.ExtractionCalls + e.ClassifierCalls + e.LoopWorst }

// Days is how many quota days n calls take at the daily cap.
func (e ReleaseEstimate) Days(n int) int {
	if e.DailyCap <= 0 {
		return 1
	}
	return (n + e.DailyCap - 1) / e.DailyCap
}

// DevLoopTurnsX100 is the dev half's loop requests a claim, in hundredths, from its end-to-end
// report: the average the estimate projects the loop's turns with.
func DevLoopTurnsX100(m Metrics) int {
	l := m.Modes[ModeLoop]
	if l.Claims == 0 {
		return 0
	}
	return (l.Own.Requests*100 + l.Claims/2) / l.Claims
}

// EstimateRelease counts the requests the run would send for these packets and the adversarial
// ones, leaving out what the store already holds, and projects the loop. cfg is the run's, the
// worker's models only. lim gives what is left of the day's limit, or nil.
func EstimateRelease(ctx context.Context, cfg llm.Config, packets, adversarial []extraction.Packet, storeDir string, lim *llm.Limiter, turnsX100 int) (ReleaseEstimate, error) {
	cfg.Compare = nil
	all := append(append([]extraction.Packet{}, packets...), adversarial...)
	ex, err := extraction.EstimateRun(ctx, cfg, all, llm.NewCassetteStore(storeDir), lim)
	if err != nil {
		return ReleaseEstimate{}, err
	}
	e := ReleaseEstimate{Claims: len(packets), AdversarialClaims: len(adversarial), Extraction: ex, TurnsPerClaimX100: turnsX100,
		MaxTurns: agent.DefaultLimits.MaxTurns, Model: cfg.Jobs[jobs.JobLineClassifier].Model}
	for _, c := range ex.Calls {
		e.ExtractionCalls += c.Calls
	}
	e.DailyCap = cfg.Models[e.Model].Limits.RequestsPerDay
	e.ClassifierCalls = len(all)
	e.LoopTypical = (len(all)*turnsX100 + 50) / 100
	e.LoopWorst = len(all) * e.MaxTurns
	{
		stored, err := ReadStore(storeDir)
		if err != nil {
			return ReleaseEstimate{}, err
		}
		e.Stored = len(stored)
	}
	return e, nil
}
