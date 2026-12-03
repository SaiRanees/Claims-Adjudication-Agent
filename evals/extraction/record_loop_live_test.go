//go:build live

// The agent loop's record and live runs call Gemini with GEMINI_API_KEY. They build only with
// -tags live, never run in CI, and run through `go run ./cmd/dev record-loop` and `live-loop`,
// which pass the key from .env without printing it and refuse while the app's worker runs.

package extraction

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/agent"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// recordLoopLimits are the limits the recording runs under: the turn cap and no token budget,
// so the recorded runs show what a budget should be (docs/plan/week-5.md, session 6).
var recordLoopLimits = agent.LoopLimits{MaxTurns: agent.MaxTurns}

// devLoopItems are the dev half's loop jobs, in split order.
func devLoopItems(t *testing.T) []LoopItem {
	t.Helper()
	items, _ := devClassifierItems(t)
	loops, err := LoopItems(items)
	if err != nil {
		t.Fatal(err)
	}
	return loops
}

// TestRecordAgentLoop records the loop on the dev half's 57 claims, calling Gemini only for
// turns without a cassette: a turn's hash covers every earlier turn, so a run stopped by the
// day's limit resumes the next day by replaying the turns it has. The client's limiter keeps it
// under the free tier's limits from models.yaml, the input tokens a minute included.
func TestRecordAgentLoop(t *testing.T) {
	tally := &callTally{t: t}
	client, cfg := liveClientFor(t, llm.ModeRecord, cassetteDir, tally.observe)
	tally.cfg = &cfg
	items := devLoopItems(t)
	start := time.Now()
	ev, err := RunLoops(t.Context(), client, cfg, items, recordLoopLimits)
	logLoopRuns(t, ev)
	tally.log()
	if err != nil {
		t.Logf("stopped after %d of %d claims: %v", ev.Claims, len(items), err)
	}
	t.Logf("%d of %d claims remain to record, %s; run go run ./cmd/dev record-loop again after the quota resets at midnight Pacific",
		len(items)-ev.Claims+len(ev.Misses), len(items), time.Since(start).Round(time.Second))
}

// TestLiveAgentLoop runs the loop live on dev claims, writing nothing: the loop for iterating on
// its prompt before the recording. LOOP_PACKETS names the claims (comma-separated packet IDs).
func TestLiveAgentLoop(t *testing.T) {
	tally := &callTally{t: t}
	client, cfg := liveClientFor(t, llm.ModeLive, cassetteDir, tally.observe)
	tally.cfg = &cfg
	items := devLoopItems(t)
	ids := os.Getenv("LOOP_PACKETS")
	if ids == "" {
		t.Fatal("name the claims in LOOP_PACKETS: go run ./cmd/dev live-loop <packet> ...")
	}
	var chosen []LoopItem
	for _, id := range strings.Split(ids, ",") {
		i := slices.IndexFunc(items, func(it LoopItem) bool { return it.Packet == strings.TrimSpace(id) })
		if i < 0 {
			t.Fatalf("LOOP_PACKETS names %q, which isn't a dev-half claim", id)
		}
		chosen = append(chosen, items[i])
	}
	ev, err := RunLoops(t.Context(), client, cfg, chosen, recordLoopLimits)
	logLoopRuns(t, ev)
	tally.log()
	if err != nil {
		t.Fatal(err)
	}
}

// logLoopRuns logs each run's turns (the tools each called, never their text), how it ended and
// its tokens, then scores the submissions as the single call's answers are scored.
func logLoopRuns(t *testing.T, ev LoopEval) {
	t.Helper()
	for _, r := range ev.Results {
		var steps []string
		for i := 0; i < len(r.Run.Turns); i += 2 {
			var names []string
			for j, c := range r.Run.Turns[i].Calls {
				n := c.Name
				if c.Name == agent.ToolCheckWaitingPeriod {
					// An item ID and two booleans: no document text.
					n += string(c.Arguments)
				}
				if r.Run.Turns[i+1].Results[j].IsError {
					n += "(refused: " + string(r.Run.Turns[i+1].Results[j].Content) + ")"
				}
				names = append(names, n)
			}
			steps = append(steps, strings.Join(names, "+"))
		}
		t.Logf("%s: %d turns, ended %s, %d input tokens: %s", r.Item.Packet, len(r.Run.Hashes), r.Run.End, r.Run.InputTokens, strings.Join(steps, " > "))
	}
	for _, m := range ev.Misses {
		t.Logf("%s: missed at %s (%.12s)", m.Packet, m.What, m.Hash)
	}
	logClassifierRun(t, ev.Classifier())
}
