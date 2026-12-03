package extraction

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/agent"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// replayLoops runs the loop on the dev half from the committed cassettes, with no key, under
// limits.
func replayLoops(t *testing.T, limits agent.LoopLimits) (LoopEval, []LoopItem) {
	t.Helper()
	items, _ := devClassifierItems(t)
	loops, err := LoopItems(items)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	client, err := llm.NewClient(llm.Options{Mode: llm.ModeReplay, Cassettes: llm.NewCassetteStore(cassetteDir), Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	ev, err := RunLoops(t.Context(), client, cfg, loops, limits)
	if err != nil {
		t.Fatal(err)
	}
	return ev, loops
}

// TestAgentLoopReplay replays the loop on the dev half's 57 claims from the committed cassettes
// under the workflow's limits: exactly pendingAgentLoop misses, every cassette answering a
// dev-half turn, and every run ending as it was recorded, by a submission within the limits.
// With -v it prints what the loop's confidence floor and token budget were set from.
func TestAgentLoopReplay(t *testing.T) {
	ev, loops := replayLoops(t, agent.DefaultLimits)
	if len(ev.Misses) != pendingAgentLoop {
		t.Errorf("%d cassette misses, want pendingAgentLoop = %d; record with go run ./cmd/dev record-loop, then set it", len(ev.Misses), pendingAgentLoop)
	}
	if ev.Claims != len(loops) || len(ev.Misses)+len(ev.Results) != len(loops) || len(loops) != 57 {
		t.Errorf("%d claims of %d, %d misses, %d results", ev.Claims, len(loops), len(ev.Misses), len(ev.Results))
	}
	files, err := os.ReadDir(filepath.Join(cassetteDir, agent.JobAgentLoop))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, f := range files {
		if h := strings.TrimSuffix(f.Name(), ".json"); !ev.Hashes[h] {
			t.Errorf("cassette %s answers no dev-half turn", f.Name())
		}
	}
	var tokens []int64
	turns := map[int]int{}
	for _, r := range ev.Results {
		if r.Run.End != agent.LoopSubmitted {
			t.Errorf("%s: ended %s after %d turns and %d input tokens", r.Item.Packet, r.Run.End, len(r.Run.Hashes), r.Run.InputTokens)
		}
		if len(r.Run.Hashes) > agent.MaxTurns {
			t.Errorf("%s: %d turns", r.Item.Packet, len(r.Run.Hashes))
		}
		tokens = append(tokens, r.Run.InputTokens)
		turns[len(r.Run.Hashes)]++
	}
	if len(tokens) == 0 {
		return
	}
	slices.Sort(tokens)
	t.Logf("%d runs: turns %v; input tokens %d to %d, median %d; the budget is %d", len(tokens), turns,
		tokens[0], tokens[len(tokens)-1], tokens[len(tokens)/2], agent.DefaultLimits.TokenBudget)
	total := newClassifier()
	for _, r := range ev.Classifier().Results {
		total.plus(scoreClassifier(r))
	}
	t.Logf("lines right by confidence %v, wrong %v; wrong at 90 or more: %d lines, %d conditions",
		total.Right, total.Wrong, total.WrongSure, total.ConditionWrongSure)
}

// TestTheLoopsLimitsEndARecordedRun: the same recorded turns under a lower turn limit, or a
// budget the first turns already use, end with step_limit and no classification, and the
// replay asks for no turn past the limit.
func TestTheLoopsLimitsEndARecordedRun(t *testing.T) {
	tests := []struct {
		name   string
		limits agent.LoopLimits
		want   agent.LoopEnd
	}{
		{"one turn", agent.LoopLimits{MaxTurns: 1}, agent.LoopTurnLimit},
		{"a budget the first turn uses", agent.LoopLimits{MaxTurns: agent.MaxTurns, TokenBudget: 1}, agent.LoopTokenBudget},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev, _ := replayLoops(t, tt.limits)
			ended := 0
			for _, r := range ev.Results {
				if r.Run.End == agent.LoopSubmitted {
					continue // a run that submits on its first turn
				}
				ended++
				if r.Run.End != tt.want || len(r.Run.Hashes) != 1 || r.Run.Classification.Valid {
					t.Errorf("%s: ended %s after %d turns, valid %v", r.Item.Packet, r.Run.End, len(r.Run.Hashes), r.Run.Classification.Valid)
				}
			}
			if ended == 0 || len(ev.Misses) != 0 {
				t.Errorf("%d runs ended at the limit, %d misses", ended, len(ev.Misses))
			}
		})
	}
}
