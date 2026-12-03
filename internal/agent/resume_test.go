package agent

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// countingProvider answers a loop's turn n with its script's turn n, chosen by the number of
// earlier turns the request carries, and records the hash of every request it is sent: the
// calls a provider would be paid for.
type countingProvider struct {
	turns  [][]llm.ToolCall
	hashes []string
}

func (p *countingProvider) Name() string { return "gemini" }

func (p *countingProvider) Capabilities() llm.Capabilities {
	return llm.Capabilities{JSONSchemaOutput: true, StrictToolInputs: true, ThinkingLevels: []string{"minimal", "low", "medium", "high"}}
}

func (p *countingProvider) Generate(_ context.Context, req llm.Request) (llm.Response, error) {
	h, err := llm.RequestHash(req)
	if err != nil {
		return llm.Response{}, err
	}
	p.hashes = append(p.hashes, h)
	n := len(req.Turns) / 2 // a model turn and its tool results for each earlier turn
	if n >= len(p.turns) {
		return llm.Response{}, fmt.Errorf("the script has %d turns, asked for turn %d", len(p.turns), n+1)
	}
	return llm.Response{Stop: llm.StopEnd, Calls: p.turns[n], Usage: llm.Usage{InputTokens: 1000}}, nil
}

// The resume test (docs/plan/week-5.md, session 6): a record run that reaches the day's limit
// partway through a claim stops there, and the next day's run replays the turns already
// recorded from their cassettes and asks the provider only for the rest. The provider never
// sees a request twice, and the resumed run is the run an unbroken one makes.
func TestARecordRunResumesAfterTheDaysLimit(t *testing.T) {
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	model := cfg.Jobs[JobAgentLoop].Model
	script := [][]llm.ToolCall{
		{call("c1", ToolGetClaimFacts, `{"section":"all"}`)},
		{call("c2", ToolLookupItemList, `{"text":"Ward A room","list":"annexure-a"}`)},
		{call("c3", ToolLookupItemList, `{"text":"Dr. visit","list":"annexure-a"}`)},
		{call("c4", ToolSubmitAdjudication, validSubmission)},
	}
	cassettes := llm.NewCassetteStore(t.TempDir())
	provider := &countingProvider{turns: script}
	// day is a record client whose limiter allows perDay requests, counted in a usage file of
	// the day's own: a new file is a new day.
	day := func(perDay int) *llm.Client {
		lim, err := llm.NewLimiter(map[string]llm.Limits{model: {RequestsPerMinute: 100, RequestsPerDay: perDay}},
			filepath.Join(t.TempDir(), "llm-usage.json"))
		if err != nil {
			t.Fatal(err)
		}
		c, err := llm.NewClient(llm.Options{Mode: llm.ModeRecord, Provider: provider, Cassettes: cassettes, Limiter: lim, Config: cfg})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	// Day one allows two requests: the run records turns 1 and 2 and stops at turn 3.
	first, err := RunLoop(t.Context(), day(2), cfg, loopJob(t), DefaultLimits)
	if !errors.Is(err, llm.ErrDailyLimit) {
		t.Fatalf("day one ended with %v, want the day's limit", err)
	}
	if len(first.Hashes) != 2 || first.Missed == "" || len(provider.hashes) != 2 {
		t.Fatalf("day one: %d turns recorded, missed %q, %d requests sent; want 2, turn 3's hash, 2",
			len(first.Hashes), first.Missed, len(provider.hashes))
	}

	// Day two replays turns 1 and 2 and asks only for turns 3 and 4.
	second, err := RunLoop(t.Context(), day(2), cfg, loopJob(t), DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	if second.End != LoopSubmitted || !second.Classification.Valid || len(second.Hashes) != len(script) {
		t.Fatalf("day two ended %s after %d turns, valid %v", second.End, len(second.Hashes), second.Classification.Valid)
	}
	if !slices.Equal(second.Hashes[:2], first.Hashes) || second.Hashes[2] != first.Missed {
		t.Errorf("day two's turns %q don't continue day one's %q (missed %s)", second.Hashes, first.Hashes, first.Missed)
	}
	if !slices.Equal(provider.hashes, second.Hashes) {
		t.Errorf("the provider was sent %q, want each of %q once", provider.hashes, second.Hashes)
	}

	// And a third run, with no request left to make, sends nothing and ends the same way.
	third, err := RunLoop(t.Context(), day(1), cfg, loopJob(t), DefaultLimits)
	if err != nil || !slices.Equal(third.Hashes, second.Hashes) || len(provider.hashes) != len(script) {
		t.Errorf("a replay of the finished run: %v, %d turns, %d requests sent", err, len(third.Hashes), len(provider.hashes))
	}
}
