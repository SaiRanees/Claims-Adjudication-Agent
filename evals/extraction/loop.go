package extraction

import (
	"context"
	"fmt"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/agent"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

// The agent loop on the dev half (week 5, session 6; ADR 0020). Each dev claim's draft, the
// one the line classifier reads, goes through agent.RunLoop: the workflow's own steps, a turn at
// a time, each call answered by the tools on the truth's cover and the pack its policy period
// selects. The loop's submission is a classification like the single call's, scored the same way.

// pendingAgentLoop is how many dev claims miss a loop turn's cassette: all 57 before the
// recording, 0 after. The replay test needs exactly this many, so a recording is followed by a
// change here, never the other way round.
const pendingAgentLoop = 57

// recordLoopLimits are the limits the recording runs under: the turn cap and no token budget,
// so the recorded runs show what a budget should be (docs/plan/week-5.md, session 6).
var recordLoopLimits = agent.LoopLimits{MaxTurns: agent.MaxTurns}

// LoopItem is one dev claim's loop: the classifier's item, and the loop's job on the truth's
// cover and pack.
type LoopItem struct {
	ClassifierItem
	Loop agent.LoopJob
}

// LoopItems makes each classifier item's loop job: the same draft and vocabulary, the wording's
// lookups, and the pack and cover the truth's policy holds.
func LoopItems(items []ClassifierItem) ([]LoopItem, error) {
	reg, err := rulepacks.Registry()
	if err != nil {
		return nil, err
	}
	ix, err := policy.ForWording(wordingUIN)
	if err != nil {
		return nil, err
	}
	out := make([]LoopItem, 0, len(items))
	for _, it := range items {
		e := it.Truth.Engine
		period, cover, facts, err := datagen.EngineInput(e.Policy, e.Cover, e.Facts)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", it.Packet, err)
		}
		pack, err := reg.Select(period, facts.Admission)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", it.Packet, err)
		}
		out = append(out, LoopItem{ClassifierItem: it, Loop: agent.LoopJob{
			Draft: it.Draft, Vocab: it.Job.Vocab, Index: ix, Pack: pack, Cover: cover,
		}})
	}
	return out, nil
}

// LoopEval is what running the loop on a set of claims gave.
type LoopEval struct {
	Model  string
	Claims int // tried, misses included
	Misses []Miss
	// Results are the claims whose run ended, whatever the end.
	Results []LoopResult
	// Hashes are every turn's request hash, a missed one included.
	Hashes map[string]bool
}

// LoopResult is one claim's run.
type LoopResult struct {
	Item LoopItem
	Run  agent.LoopRun
}

// Classifier returns the runs as a ClassifierRun, so the loop's submissions are scored and
// logged as the single call's answers are.
func (e LoopEval) Classifier() ClassifierRun {
	run := ClassifierRun{Model: e.Model, Claims: e.Claims, Misses: e.Misses, Hashes: e.Hashes, Answered: map[string]bool{}}
	for _, r := range e.Results {
		run.Results = append(run.Results, ClassifierResult{Item: r.Item.ClassifierItem, Got: r.Run.Classification})
	}
	return run
}

// RunLoops runs the loop on each claim through client, under limits. A cassette miss (or an
// unavailable provider) leaves the claim for a later run and moves on; a stop error (the day's
// limit, a rate limit, the budget) ends the run and is returned with what was done, so the next
// record run replays the turns it has and asks only for the rest.
func RunLoops(ctx context.Context, client jobs.Caller, cfg llm.Config, items []LoopItem, limits agent.LoopLimits) (LoopEval, error) {
	ev := LoopEval{Model: cfg.Jobs[agent.JobAgentLoop].Model, Hashes: map[string]bool{}}
	for _, it := range items {
		run, err := agent.RunLoop(ctx, client, cfg, it.Loop, limits)
		for _, h := range run.Hashes {
			ev.Hashes[h] = true
		}
		if run.Missed != "" {
			ev.Hashes[run.Missed] = true
		}
		switch {
		case err == nil:
		case StopErr(err):
			return ev, err
		case missErr(err):
			ev.Claims++
			ev.Misses = append(ev.Misses, Miss{Job: agent.JobAgentLoop, Model: ev.Model, Packet: it.Packet,
				What: fmt.Sprintf("turn %d", len(run.Hashes)+1), Hash: run.Missed})
			continue
		default:
			return ev, fmt.Errorf("%s on %s: %w", it.Packet, ev.Model, err)
		}
		ev.Claims++
		ev.Results = append(ev.Results, LoopResult{Item: it, Run: run})
	}
	return ev, nil
}
