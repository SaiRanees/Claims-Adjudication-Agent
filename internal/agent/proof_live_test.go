//go:build live

// Session 5's function-calling proof (docs/plan/week-5.md): up to three live turns of the agent
// loop on gemini-3.5-flash-lite, thinking minimal, with strict declarations and a call required
// on every turn. It builds only with -tags live, never runs in CI, writes no cassette, and runs
// through `go run ./cmd/dev loop-proof`, which passes GEMINI_API_KEY from .env without printing
// it. It logs names, IDs, signature lengths and token counts, never the key.

package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm/gemini"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

// proofClaim is a dev-half claim whose projection the committed golden holds: a diabetic in an
// ICU, so the condition fields and Definition 24 are both in play.
const proofClaim = "seeded-icu-step-down-03"

// proofTurns is the most turns the proof makes: three calls of the plan's 13.
const proofTurns = 3

func TestLiveLoopProof(t *testing.T) {
	key := os.Getenv("GEMINI_API_KEY")
	if key == "" {
		t.Fatal("GEMINI_API_KEY isn't set; run go run ./cmd/dev loop-proof")
	}
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	reg, err := rulepacks.Registry()
	if err != nil {
		t.Fatal(err)
	}
	vocab, err := extraction.VocabularyFor(reg.Packs()[0])
	if err != nil {
		t.Fatal(err)
	}
	ix, err := policy.ForWording(reg.Packs()[0].Wording.UIN)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "evals", "extraction", "testdata", "classifier-projection.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden map[string]json.RawMessage
	if err := json.Unmarshal(b, &golden); err != nil {
		t.Fatal(err)
	}
	projection, ok := golden[proofClaim]
	if !ok {
		t.Fatalf("the projection golden has no %s", proofClaim)
	}

	lim, err := llm.NewLimiter(cfg.Limits(), filepath.Join("..", "..", "out", "llm-usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := gemini.New(context.Background(), key, gemini.Options{})
	if err != nil {
		t.Fatal(err)
	}
	client, err := llm.NewClient(llm.Options{Mode: llm.ModeLive, Provider: p, Limiter: lim, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}

	var turns []llm.Turn
	for n := 1; n <= proofTurns; n++ {
		req, err := LoopRequest(cfg, vocab, turns)
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Call(t.Context(), req)
		if err != nil {
			t.Fatalf("turn %d: %v", n, err)
		}
		t.Logf("turn %d on %s: stop %s (%s), %d input, %d output, %d thinking tokens, %d calls, %d bytes of text",
			n, res.ModelVersion, res.Stop, res.StopDetail, res.Usage.InputTokens, res.Usage.OutputTokens, res.Usage.ThinkingTokens,
			len(res.Calls), len(res.Output))
		for i, c := range res.Calls {
			t.Logf("turn %d call %d: %s, id %q, a %d-byte signature, %d bytes of arguments", n, i, c.Name, c.ID, len(c.Signature), len(c.Arguments))
			if c.Name != ToolSubmitAdjudication {
				t.Logf("turn %d call %d arguments: %s", n, i, c.Arguments)
			}
		}
		if res.Stop != llm.StopEnd {
			t.Fatalf("turn %d stopped with %s (%s)", n, res.Stop, res.StopDetail)
		}
		if len(res.Calls) == 0 {
			t.Fatalf("turn %d made no call though one is required", n)
		}
		if err := llm.CheckCalls(req, res.Calls); err != nil {
			t.Fatalf("turn %d: %v", n, err)
		}
		results := make([]llm.ToolResult, 0, len(res.Calls))
		submitted := false
		for _, c := range res.Calls {
			results = append(results, proofResult(t, c, projection, ix))
			submitted = submitted || c.Name == ToolSubmitAdjudication
		}
		if submitted {
			t.Logf("turn %d submitted; the proof ends", n)
			return
		}
		turns = append(turns, llm.Turn{Role: llm.RoleModel, Calls: res.Calls}, llm.Turn{Role: llm.RoleTool, Results: results})
	}
}

// proofResult answers a call well enough for the next turn: the claim's projection, a real
// lookup, or a plain acknowledgement. The loop's own tools replace it in session 6.
func proofResult(t *testing.T, c llm.ToolCall, projection json.RawMessage, ix *policy.Index) llm.ToolResult {
	t.Helper()
	res := llm.ToolResult{CallID: c.ID, Name: c.Name}
	switch c.Name {
	case ToolGetClaimFacts:
		res.Content = projection
	case ToolLookupItemList:
		var a struct {
			Text string `json:"text"`
			List string `json:"list"`
		}
		if err := json.Unmarshal(c.Arguments, &a); err != nil {
			t.Fatal(err)
		}
		var found []policy.Match
		switch a.List {
		case ListAnnexureA:
			found = ix.Annexure(a.Text)
		case ListExcl02:
			found = ix.Excl02(a.Text)
		case ListModernTreatment:
			found = ix.ModernTreatment(a.Text)
		}
		ids := []string{}
		for _, m := range found {
			ids = append(ids, m.Item.ID())
		}
		b, _ := json.Marshal(map[string]any{"item_ids": ids})
		res.Content = b
	default:
		res.Content = json.RawMessage(`{"recorded": true}`)
	}
	return res
}
