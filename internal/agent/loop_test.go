package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules/money"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

// scripted is a model that answers each turn with the next of its scripted calls, counting the
// requests it sees, so a test can drive the loop without a provider.
type scripted struct {
	turns    [][]llm.ToolCall
	tokens   int64
	requests []llm.Request
}

func (s *scripted) Call(_ context.Context, req llm.Request) (llm.Result, error) {
	h, err := llm.RequestHash(req)
	if err != nil {
		return llm.Result{}, err
	}
	n := len(s.requests)
	s.requests = append(s.requests, req)
	if n >= len(s.turns) {
		return llm.Result{}, fmt.Errorf("the script has %d turns, asked for turn %d", len(s.turns), n+1)
	}
	return llm.Result{Hash: h, Response: llm.Response{Stop: llm.StopEnd, Calls: s.turns[n], Usage: llm.Usage{InputTokens: s.tokens}}}, nil
}

func call(id, name, args string) llm.ToolCall {
	return llm.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(args)}
}

// validSubmission answers draft()'s two lines: a room and a consultant's fee.
const validSubmission = `{"condition":{"item_id":null,"pre_existing":"no","accident":"no","confidence":95},
"lines":[
 {"label":"B1-L001","category":"room-rent","item_id":null,"treatment":"none","eye":"none","clause_ids":[],"package_rate":false,"review":false,"confidence":95},
 {"label":"B1-L002","category":"professional-fees","item_id":null,"treatment":"none","eye":"none","clause_ids":[],"package_rate":false,"review":false,"confidence":92}],
"instruction_like_text":[]}`

func loopJob(t *testing.T) LoopJob {
	t.Helper()
	reg, err := rulepacks.Registry()
	if err != nil {
		t.Fatal(err)
	}
	pack := reg.Packs()[0]
	vocab, err := extraction.VocabularyFor(pack)
	if err != nil {
		t.Fatal(err)
	}
	since, err := rules.ParseDate("2024-02-01")
	if err != nil {
		t.Fatal(err)
	}
	cover := rules.Cover{Tranches: []rules.Tranche{{SumInsured: money.Paise(50_000_000), ContinuousSince: since}}}
	return LoopJob{Draft: draft(), Vocab: vocab, Index: index(t), Pack: pack, Cover: cover}
}

func runScript(t *testing.T, s *scripted, limits LoopLimits) LoopRun {
	t.Helper()
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	run, err := RunLoop(t.Context(), s, cfg, loopJob(t), limits)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

var unlimited = LoopLimits{MaxTurns: MaxTurns}

func TestALoopSubmitsWithItsFlags(t *testing.T) {
	s := &scripted{turns: [][]llm.ToolCall{
		{call("c1", ToolGetClaimFacts, `{"section":"all"}`)},
		{call("c2", ToolLookupItemList, `{"text":"Consultant Visit","list":"annexure-a"}`),
			call("c3", ToolFlagForReview, `{"labels":["B1-L002"],"reason":"category_uncertain"}`)},
		{call("c4", ToolCheckWaitingPeriod, `{"condition_item_id":null,"pre_existing":false,"accident":false}`)},
		{call("c5", ToolSubmitAdjudication, validSubmission)},
	}}
	run := runScript(t, s, unlimited)
	if run.End != LoopSubmitted || !run.Classification.Valid {
		t.Fatalf("ended %q, valid %v, errors %v", run.End, run.Classification.Valid, run.Classification.Errors)
	}
	if len(s.requests) != 4 || len(run.Hashes) != 4 || len(run.Classification.Attempts) != 4 {
		t.Errorf("%d requests, %d hashes, %d attempts; want 4 of each", len(s.requests), len(run.Hashes), len(run.Classification.Attempts))
	}
	for _, l := range run.Classification.Lines {
		if want := l.Label == "B1-L002"; l.Review != want {
			t.Errorf("%s: review %v, want %v (only B1-L002 was flagged)", l.Label, l.Review, want)
		}
	}
	// Each request carries every earlier turn, in pairs, and the hashes all differ.
	for i, req := range s.requests {
		if len(req.Turns) != 2*i {
			t.Errorf("request %d carries %d turns, want %d", i+1, len(req.Turns), 2*i)
		}
	}
	seen := map[string]bool{}
	for _, h := range run.Hashes {
		if seen[h] {
			t.Errorf("hash %s twice", h)
		}
		seen[h] = true
	}
	// The conversation rebuilds the same state, and a tampered answer is caught.
	tools, err := Tools()
	if err != nil {
		t.Fatal(err)
	}
	st, err := StateOf(loopJob(t), tools, run.Turns)
	if err != nil {
		t.Fatal(err)
	}
	if st.Submitted == nil || st.Flags["B1-L002"] != "category_uncertain" || st.Submissions != 1 {
		t.Errorf("rebuilt state %+v", st)
	}
	bad := append([]llm.Turn(nil), run.Turns...)
	bad[1].Results = []llm.ToolResult{{CallID: "c1", Name: ToolGetClaimFacts, Content: json.RawMessage(`{"lines":[]}`)}}
	if _, err := StateOf(loopJob(t), tools, bad); err == nil {
		t.Error("a stored result the tools don't give was accepted")
	}
}

// TestACataractLineWithNoEyeIsRefusedOnce: the engine can't run a cataract line with no eye, so
// submit_adjudication refuses it as it refuses an unknown clause ID, and a corrected second
// submission is accepted (docs/plan/week-6.md, "Decide first" item 5(b)).
func TestACataractLineWithNoEyeIsRefusedOnce(t *testing.T) {
	noEye := strings.Replace(validSubmission, `"label":"B1-L001","category":"room-rent","item_id":null,"treatment":"none"`,
		`"label":"B1-L001","category":"room-rent","item_id":null,"treatment":"cataract"`, 1)
	if noEye == validSubmission {
		t.Fatal("the submission wasn't changed")
	}
	s := &scripted{turns: [][]llm.ToolCall{
		{call("c1", ToolSubmitAdjudication, noEye)},
		{call("c2", ToolSubmitAdjudication, validSubmission)},
	}}
	run := runScript(t, s, unlimited)
	if run.End != LoopSubmitted || !run.Classification.Valid {
		t.Fatalf("ended %q, valid %v, errors %v", run.End, run.Classification.Valid, run.Classification.Errors)
	}
	first := run.Turns[1].Results[0]
	if !first.IsError || !strings.Contains(string(first.Content), `"submissions_left":1`) ||
		!strings.Contains(string(first.Content), "B1-L001: a cataract line needs its eye") {
		t.Errorf("the refusal: %s", first.Content)
	}
	// The same answer is valid to the single call's validation: only the loop refuses it.
	cj := loopJob(t).classifierJob()
	var ans extraction.LineClassification
	if err := json.Unmarshal([]byte(noEye), &ans); err != nil {
		t.Fatal(err)
	}
	if errs := extraction.ValidateClassification(cj, ans); len(errs) != 0 {
		t.Errorf("the single call's validation now refuses it: %v", errs)
	}
}

func TestASecondRefusedSubmissionEndsInvalid(t *testing.T) {
	// The first names an item ID as a clause, which validation refuses; the second has a
	// category outside the schema's enum, which the schema refuses. Both count.
	itemAsClause := strings.Replace(validSubmission, `"clause_ids":[],"package_rate":false,"review":false,"confidence":95}`,
		`"clause_ids":["list-ii/3"],"package_rate":false,"review":false,"confidence":95}`, 1)
	notACategory := strings.Replace(validSubmission, `"professional-fees"`, `"consultation"`, 1)
	if itemAsClause == validSubmission || notACategory == validSubmission {
		t.Fatal("a submission wasn't changed")
	}
	s := &scripted{turns: [][]llm.ToolCall{
		{call("c1", ToolSubmitAdjudication, itemAsClause)},
		{call("c2", ToolSubmitAdjudication, notACategory)},
	}}
	run := runScript(t, s, unlimited)
	if run.End != LoopInvalid || run.Classification.Valid {
		t.Fatalf("ended %q, valid %v", run.End, run.Classification.Valid)
	}
	first := run.Turns[1].Results[0]
	if !first.IsError || !strings.Contains(string(first.Content), `"submissions_left":1`) || !strings.Contains(string(first.Content), "isn't a clause") {
		t.Errorf("the first refusal: %s", first.Content)
	}
	if len(run.Classification.Errors) == 0 {
		t.Error("an invalid run kept no errors")
	}
}

func TestARunEndsAtItsLimits(t *testing.T) {
	lookups := func(n int) [][]llm.ToolCall {
		var out [][]llm.ToolCall
		for i := range n {
			out = append(out, []llm.ToolCall{call(fmt.Sprintf("c%d", i), ToolLookupItemList, fmt.Sprintf(`{"text":"item %d","list":"annexure-a"}`, i))})
		}
		return out
	}
	t.Run("twelve turns", func(t *testing.T) {
		s := &scripted{turns: lookups(MaxTurns + 3)}
		run := runScript(t, s, unlimited)
		if run.End != LoopTurnLimit || !run.End.StepLimit() || len(s.requests) != MaxTurns {
			t.Errorf("ended %q after %d requests, want %s after %d", run.End, len(s.requests), LoopTurnLimit, MaxTurns)
		}
		if run.Classification.Valid || len(run.Classification.Errors) != 1 || !strings.HasPrefix(run.Classification.Errors[0], "step_limit") {
			t.Errorf("classification %+v", run.Classification)
		}
	})
	t.Run("the token budget", func(t *testing.T) {
		s := &scripted{turns: lookups(MaxTurns), tokens: 10_000}
		run := runScript(t, s, LoopLimits{MaxTurns: MaxTurns, TokenBudget: 25_000})
		if run.End != LoopTokenBudget || !run.End.StepLimit() || len(s.requests) != 3 || run.InputTokens != 30_000 {
			t.Errorf("ended %q after %d requests and %d tokens, want %s after 3 and 30000", run.End, len(s.requests), run.InputTokens, LoopTokenBudget)
		}
	})
}

func TestATurnTheLoopCantAnswerEndsIt(t *testing.T) {
	for name, turn := range map[string][]llm.ToolCall{
		"no call":          {},
		"an unknown tool":  {call("c1", "approve_claim", `{}`)},
		"non-object input": {call("c1", ToolGetClaimFacts, `[1]`)},
	} {
		s := &scripted{turns: [][]llm.ToolCall{turn}}
		run := runScript(t, s, unlimited)
		if run.End != LoopMalformed || run.Classification.Valid || len(run.Classification.Errors) != 1 {
			t.Errorf("%s: ended %q, classification %+v", name, run.End, run.Classification)
		}
	}
	// A call whose arguments break its schema is answered with an error, and the run goes on.
	s := &scripted{turns: [][]llm.ToolCall{
		{call("c1", ToolGetClaimFacts, `{"section":"everything"}`)},
		{call("c2", ToolSubmitAdjudication, validSubmission)},
	}}
	run := runScript(t, s, unlimited)
	if run.End != LoopSubmitted || !run.Turns[1].Results[0].IsError {
		t.Errorf("ended %q, first result %s", run.End, run.Turns[1].Results[0].Content)
	}
}

func TestToolRefusals(t *testing.T) {
	tools, err := Tools()
	if err != nil {
		t.Fatal(err)
	}
	job := loopJob(t)
	for name, c := range map[string]llm.ToolCall{
		"an unknown line":         call("c1", ToolFlagForReview, `{"labels":["B9-L001"],"reason":"other"}`),
		"a condition not listed":  call("c1", ToolCheckWaitingPeriod, `{"condition_item_id":"list-ii/3","pre_existing":false,"accident":false}`),
		"an unknown flag reason":  call("c1", ToolFlagForReview, `{"labels":["B1-L001"],"reason":"approve"}`),
		"an unknown lookup list":  call("c1", ToolLookupItemList, `{"text":"x","list":"annexure-z"}`),
		"a lookup with extra key": call("c1", ToolLookupItemList, `{"text":"x","list":"excl02","limit":3}`),
	} {
		var s LoopState
		res, err := Respond(job, tools, &s, []llm.ToolCall{c})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !res[0].IsError || len(s.Flags) != 0 {
			t.Errorf("%s: answered %s, flags %v", name, res[0].Content, s.Flags)
		}
	}
	noAdmission := job
	noAdmission.Draft.Admission = ""
	var s LoopState
	res, err := Respond(noAdmission, tools, &s, []llm.ToolCall{call("c1", ToolCheckWaitingPeriod, `{"condition_item_id":null,"pre_existing":false,"accident":false}`)})
	if err != nil || !res[0].IsError {
		t.Errorf("no admission date: %v, %s", err, res[0].Content)
	}
}

// moneyName is a field or key name that would carry an amount.
var moneyName = regexp.MustCompile(`(?i)paise|amount|price|payable|billed|deduct|sum_?insured|money|rupee|cost|limit`)

// TestNoToolResultHoldsMoney: no tool's result type has a field named for money or typed as
// money (by reflection, through every nested type), and no key in any result the tools give on a
// claim is named for money.
func TestNoToolResultHoldsMoney(t *testing.T) {
	paise := reflect.TypeFor[money.Paise]()
	var walk func(path string, ty reflect.Type, seen map[reflect.Type]bool)
	walk = func(path string, ty reflect.Type, seen map[reflect.Type]bool) {
		for ty.Kind() == reflect.Pointer || ty.Kind() == reflect.Slice || ty.Kind() == reflect.Map {
			ty = ty.Elem()
		}
		if ty == paise {
			t.Errorf("%s is money.Paise", path)
		}
		if ty.Kind() != reflect.Struct || seen[ty] {
			return
		}
		seen[ty] = true
		for f := range ty.Fields() {
			name := strings.Split(f.Tag.Get("json"), ",")[0]
			if moneyName.MatchString(f.Name) || moneyName.MatchString(name) {
				t.Errorf("%s.%s (json %q) is named for money", path, f.Name, name)
			}
			walk(path+"."+f.Name, f.Type, seen)
		}
	}
	for name, v := range map[string]any{
		ToolGetClaimFacts:      extraction.ClassifierInput{},
		ToolLookupItemList:     LookupResult{},
		ToolCheckWaitingPeriod: WaitingCheck{},
	} {
		walk(name, reflect.TypeOf(v), map[reflect.Type]bool{})
	}

	s := &scripted{turns: [][]llm.ToolCall{
		{call("c1", ToolGetClaimFacts, `{"section":"all"}`), call("c2", ToolGetClaimFacts, `{"section":"lines"}`),
			call("c3", ToolGetClaimFacts, `{"section":"condition_and_stay"}`)},
		{call("c4", ToolLookupItemList, `{"text":"Nebulisation","list":"annexure-a"}`),
			call("c5", ToolLookupItemList, `{"text":"Cataract","list":"excl02"}`),
			call("c6", ToolLookupItemList, `{"text":"Robotic surgery","list":"modern-treatment"}`)},
		{call("c7", ToolCheckWaitingPeriod, `{"condition_item_id":"listed-24-months/1","pre_existing":true,"accident":false}`),
			call("c8", ToolFlagForReview, `{"labels":["B1-L001"],"reason":"other"}`)},
		{call("c9", ToolSubmitAdjudication, `{"condition":{}}`)},
		{call("c10", ToolSubmitAdjudication, validSubmission)},
	}}
	run := runScript(t, s, unlimited)
	var keys func(v any)
	keys = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				if moneyName.MatchString(k) {
					t.Errorf("a result has the key %q", k)
				}
				keys(e)
			}
		case []any:
			for _, e := range x {
				keys(e)
			}
		}
	}
	results := 0
	for _, turn := range run.Turns {
		for _, r := range turn.Results {
			var v any
			if err := json.Unmarshal(r.Content, &v); err != nil {
				t.Fatal(err)
			}
			keys(v)
			results++
		}
	}
	if results != 10 {
		t.Errorf("%d results checked, want 10", results)
	}
}

func TestOutcomeOfARunningLoopIsAnError(t *testing.T) {
	if _, err := LoopOutcome(LoopState{}, LoopRunning, ""); err == nil {
		t.Error("no error")
	}
	if _, err := LoopOutcome(LoopState{}, LoopSubmitted, ""); err == nil || errors.Is(err, context.Canceled) {
		t.Error("a submitted end with no submission: no error")
	}
}

// A run that reaches 12 turns, and one that spends its token budget, each route with step_limit
// and not_computable, and the engine doesn't run on what the run left.
func TestARunAtItsLimitRoutesWithStepLimit(t *testing.T) {
	lookups := func(n int) [][]llm.ToolCall {
		var out [][]llm.ToolCall
		for i := range n {
			out = append(out, []llm.ToolCall{call(fmt.Sprintf("c%d", i), ToolLookupItemList, fmt.Sprintf(`{"text":"item %d","list":"annexure-a"}`, i))})
		}
		return out
	}
	tests := []struct {
		name   string
		s      *scripted
		limits LoopLimits
		want   LoopEnd
	}{
		{"twelve turns", &scripted{turns: lookups(MaxTurns + 1)}, unlimited, LoopTurnLimit},
		{"the token budget", &scripted{turns: lookups(MaxTurns), tokens: 10_000}, LoopLimits{MaxTurns: MaxTurns, TokenBudget: 25_000}, LoopTokenBudget},
	}
	cfg := routing()
	cfg.Loop = review.Floor{ConfidenceFloor: 90, Source: "test"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run := runScript(t, tt.s, tt.limits)
			if run.End != tt.want {
				t.Fatalf("ended %s, want %s", run.End, tt.want)
			}
			job := loopJob(t)
			o, err := Adjudicate(job.Pack, job.Cover, job.Index, cfg, Claim{
				ClaimedPaise: 1100000, Draft: job.Draft, Classification: &run.Classification, Source: review.SourceLoop,
				StepLimit: run.End.StepLimit(),
			})
			if err != nil {
				t.Fatal(err)
			}
			if o.Result != nil || !slices.Contains(o.Reasons, review.ReasonStepLimit) || !slices.Contains(o.Reasons, review.ReasonNotComputable) {
				t.Errorf("outcome %v, want no result and step_limit beside not_computable", o)
			}
		})
	}
}
