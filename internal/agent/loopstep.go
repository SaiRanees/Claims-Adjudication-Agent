package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// The agent loop's steps (week 5, session 6; ADR 0020). Each is a pure function of the claim and
// the conversation so far, so the eval (RunLoop, in one process) and the workflow (one activity
// per model turn and per tool call, the conversation in Postgres) take the same steps and build
// the same requests. Workflow code holds no clock, randomness or I/O; these functions hold none
// either.

// MaxTurns is the most model turns a run makes (ADR 0020).
const MaxTurns = 12

// DefaultLimits are the workflow's limits for a run: MaxTurns, and a token budget of twice the
// median input tokens of the dev half's recorded runs, rounded up to the next 5,000. The 57 runs
// recorded on 3 December 2026 used 15,250 to 67,322 input tokens, median 30,996; no recorded run
// reaches the budget before it submits (TestAgentLoopReplay in evals/extraction).
var DefaultLimits = LoopLimits{MaxTurns: MaxTurns, TokenBudget: 65_000}

// maxSubmissions is how many times submit_adjudication is checked: the first, and one retry.
const maxSubmissions = 2

// AttemptLoopTurn is the kind of a classification's attempt that is one of the loop's turns.
const AttemptLoopTurn extraction.AttemptKind = "loop_turn"

// LoopEnd is why a run ended, or LoopRunning.
type LoopEnd string

// The ends of a run.
const (
	LoopRunning LoopEnd = ""
	// LoopSubmitted: submit_adjudication was accepted.
	LoopSubmitted LoopEnd = "submitted"
	// LoopInvalid: both submissions were refused.
	LoopInvalid LoopEnd = "invalid"
	// LoopMalformed: a turn the loop can't answer: a stop other than the end, no call, or a
	// call to a tool that isn't declared.
	LoopMalformed LoopEnd = "malformed"
	// LoopTurnLimit and LoopTokenBudget: the run reached MaxTurns or its token budget without
	// a submission. Both route with step_limit and no adjudication.
	LoopTurnLimit   LoopEnd = "turn_limit"
	LoopTokenBudget LoopEnd = "token_budget"
)

// StepLimit says the run ended at a limit, with no answer.
func (e LoopEnd) StepLimit() bool { return e == LoopTurnLimit || e == LoopTokenBudget }

// Ends lists every end but LoopRunning.
func Ends() []LoopEnd {
	return []LoopEnd{LoopSubmitted, LoopInvalid, LoopMalformed, LoopTurnLimit, LoopTokenBudget}
}

// LoopLimits bound a run: its turns, and the input tokens its turns may use together. A zero
// budget sets no token limit.
type LoopLimits struct {
	MaxTurns    int
	TokenBudget int64
}

// LoopJob is one claim's loop: the draft, the wording's vocabulary and lookups, the pack its
// policy period selects, and the member's cover, of which the tools read only dates.
type LoopJob struct {
	Draft extraction.Draft
	Vocab *extraction.Vocabulary
	Index *policy.Index
	Pack  *rules.Pack
	Cover rules.Cover
}

func (j LoopJob) classifierJob() extraction.ClassifierJob {
	return extraction.ClassifierJob{Input: extraction.ClassifierInputOf(j.Draft), Vocab: j.Vocab}
}

// LoopState is what a run's tool calls have done so far: the lines flagged for review, the
// submissions checked, and the accepted one. StateOf rebuilds it from a conversation.
type LoopState struct {
	// Flags maps each flagged line's label to the first reason given for it.
	Flags       map[string]string
	Submissions int
	// Submitted is the accepted submission, validated and assembled, or nil.
	Submitted *extraction.Classification
	// Errors are the last refused submission's errors.
	Errors []string
}

// TurnCalls checks a model turn's answer and returns its calls, or why the run can't go on: a
// stop other than the end, no call, or a call to a tool that isn't declared. A call whose
// arguments don't fit its tool is answered with an error, not ended on.
func TurnCalls(req llm.Request, res llm.Response) ([]llm.ToolCall, LoopEnd, string) {
	if res.Stop != llm.StopEnd {
		return nil, LoopMalformed, fmt.Sprintf("the turn stopped: %s (%s)", res.Stop, res.StopDetail)
	}
	if len(res.Calls) == 0 {
		return nil, LoopMalformed, "the turn made no call"
	}
	for _, c := range res.Calls {
		if !slices.ContainsFunc(req.Tools, func(t llm.Tool) bool { return t.Name == c.Name }) {
			return nil, LoopMalformed, fmt.Sprintf("the turn called %q, which isn't a tool", c.Name)
		}
		if !isJSONObject(c.Arguments) {
			return nil, LoopMalformed, fmt.Sprintf("the arguments of %s aren't a JSON object", c.Name)
		}
	}
	return res.Calls, LoopRunning, ""
}

func isJSONObject(b []byte) bool {
	var m map[string]json.RawMessage
	return json.Unmarshal(b, &m) == nil && m != nil
}

// Respond answers a model turn's calls in order and updates the state. An error is a fault in
// the code or the setup, never the model's: a bad call is answered with an error result.
func Respond(job LoopJob, tools []llm.Tool, s *LoopState, calls []llm.ToolCall) ([]llm.ToolResult, error) {
	out := make([]llm.ToolResult, 0, len(calls))
	for _, c := range calls {
		r, err := respondOne(job, tools, s, c)
		if err != nil {
			return nil, fmt.Errorf("agent: answering %s: %w", c.Name, err)
		}
		out = append(out, r)
	}
	return out, nil
}

// StateOf rebuilds a run's state from its conversation by answering each model turn's calls
// again, and checks each stored answer is the one the code gives now: a stored conversation the
// code can't reproduce would build requests the eval never made.
func StateOf(job LoopJob, tools []llm.Tool, turns []llm.Turn) (LoopState, error) {
	var s LoopState
	for i := 0; i+1 < len(turns); i += 2 {
		got, err := Respond(job, tools, &s, turns[i].Calls)
		if err != nil {
			return LoopState{}, err
		}
		if !sameResults(got, turns[i+1].Results) {
			return LoopState{}, fmt.Errorf("agent: turn %d's stored results aren't what the tools answer now", i/2+1)
		}
	}
	if len(turns)%2 == 1 {
		// The last model turn's calls aren't answered yet: answer them to see their effect.
		if _, err := Respond(job, tools, &s, turns[len(turns)-1].Calls); err != nil {
			return LoopState{}, err
		}
	}
	return s, nil
}

func sameResults(a, b []llm.ToolResult) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].CallID != b[i].CallID || a[i].Name != b[i].Name || a[i].IsError != b[i].IsError {
			return false
		}
		x, errX := canonical(a[i].Content)
		y, errY := canonical(b[i].Content)
		if errX != nil || errY != nil || string(x) != string(y) {
			return false
		}
	}
	return true
}

func canonical(b []byte) ([]byte, error) {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

// NextEnd decides, after a turn's calls are answered, whether the run ends: on an accepted
// submission, on the second refused one, at the turn limit, or once the turns' input tokens
// reach the budget.
func NextEnd(s LoopState, turns int, inputTokens int64, limits LoopLimits) LoopEnd {
	switch {
	case s.Submitted != nil:
		return LoopSubmitted
	case s.Submissions >= maxSubmissions:
		return LoopInvalid
	case turns >= limits.MaxTurns:
		return LoopTurnLimit
	case limits.TokenBudget > 0 && inputTokens >= limits.TokenBudget:
		return LoopTokenBudget
	}
	return LoopRunning
}

// LoopOutcome is a finished run's classification: the accepted submission with every flagged line
// marked for review, or an invalid one saying why the run ended without one.
func LoopOutcome(s LoopState, end LoopEnd, detail string) (extraction.Classification, error) {
	invalid := func(reasons ...string) extraction.Classification {
		return extraction.Classification{Valid: false, Lines: []extraction.ClassifiedLine{}, ModelInstructionLike: []string{},
			Disagreements: []extraction.Disagreement{}, Errors: reasons}
	}
	switch end {
	case LoopSubmitted:
		if s.Submitted == nil {
			return extraction.Classification{}, errors.New("agent: a submitted run holds no submission")
		}
		c := *s.Submitted
		c.Lines = slices.Clone(c.Lines)
		for i := range c.Lines {
			if _, ok := s.Flags[c.Lines[i].Label]; ok {
				c.Lines[i].Review = true
			}
		}
		return c, nil
	case LoopInvalid:
		return invalid(s.Errors...), nil
	case LoopMalformed:
		return invalid(detail), nil
	case LoopTurnLimit, LoopTokenBudget:
		return invalid("step_limit: " + string(end)), nil
	case LoopRunning:
	}
	return extraction.Classification{}, fmt.Errorf("agent: a run that hasn't ended (%q) has no outcome", end)
}

// Finish is a finished run's classification with its attempts, one per turn in order, the last
// carrying how the run ended: what the eval scores and the workflow stores.
func Finish(s LoopState, end LoopEnd, detail string, hashes []string) (extraction.Classification, error) {
	c, err := LoopOutcome(s, end, detail)
	if err != nil {
		return extraction.Classification{}, err
	}
	for i, h := range hashes {
		c.Attempts = append(c.Attempts, extraction.Attempt{Kind: AttemptLoopTurn, Hash: h, Outcome: "turn"})
		if i == len(hashes)-1 {
			c.Attempts[i].Outcome = string(end)
		}
	}
	return c, nil
}

// LoopRun is a run in one process: the conversation, each turn's request hash and tokens, how it
// ended and the classification it gave.
type LoopRun struct {
	Turns          []llm.Turn
	Hashes         []string
	Usage          []llm.Usage
	InputTokens    int64
	End            LoopEnd
	Classification extraction.Classification
	// Missed is the hash of the turn whose call failed, when one did: the turn a later record
	// run asks for.
	Missed string
}

// RunLoop runs a claim's loop in one process, as the eval and the recorder do: a turn at a time
// through the caller, each call answered by the tools, until the run ends. An error is the
// caller's (a cassette miss, the day's limit) or the code's; the run so far comes back with it,
// so a recording stopped at the day's limit resumes by replaying the turns it has.
func RunLoop(ctx context.Context, client extraction.Caller, cfg llm.Config, job LoopJob, limits LoopLimits) (LoopRun, error) {
	tools, err := Tools()
	if err != nil {
		return LoopRun{}, err
	}
	var run LoopRun
	var s LoopState
	finish := func(end LoopEnd, detail string) (LoopRun, error) {
		run.End = end
		c, err := Finish(s, end, detail, run.Hashes)
		if err != nil {
			return run, err
		}
		run.Classification = c
		return run, nil
	}
	for {
		req, err := LoopRequest(cfg, job.Vocab, run.Turns)
		if err != nil {
			return run, err
		}
		res, err := client.Call(ctx, req)
		if err != nil {
			if h, herr := llm.RequestHash(req); herr == nil {
				run.Missed = h
			}
			return run, err
		}
		run.Hashes = append(run.Hashes, res.Hash)
		run.Usage = append(run.Usage, res.Usage)
		run.InputTokens += res.Usage.InputTokens
		calls, end, detail := TurnCalls(req, res.Response)
		if end != LoopRunning {
			return finish(end, detail)
		}
		results, err := Respond(job, tools, &s, calls)
		if err != nil {
			return run, err
		}
		run.Turns = append(run.Turns, llm.Turn{Role: llm.RoleModel, Calls: calls}, llm.Turn{Role: llm.RoleTool, Results: results})
		if end := NextEnd(s, len(run.Hashes), run.InputTokens, limits); end != LoopRunning {
			return finish(end, "")
		}
	}
}
