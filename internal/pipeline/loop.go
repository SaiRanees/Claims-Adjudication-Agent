package pipeline

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/agent"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
)

// The agent loop in the workflow (docs/plan/week-5.md, session 6; ADR 0020). The workflow holds
// only the run's ID and counts; every step reads the conversation from Postgres and takes the
// steps the eval's agent.RunLoop takes, through the same pure functions, so the requests hash
// alike:
//
//   - StartAgent stores the claim's run with its versions and limits;
//   - AgentTurn, on the model queue, makes one turn's model call through the durable calls (the
//     response is stored before the message is committed, so a crash between costs no second
//     call) and stores the turn's calls;
//   - AgentTool answers one call and stores the result, and after a turn's last call says
//     whether the run ends there;
//   - FinishAgent stores the run's classification as the deciding line_classifications row with
//     source loop, which AdjudicateClaim reads.

// The agent modes a worker runs (AGENT_MODE).
const (
	AgentModeSingle = "single"
	AgentModeLoop   = "loop"
)

// ErrLoopOutOfStep wraps a step asked for out of order, or a stored conversation the code can't
// reproduce: code to fix, never a claim to pass.
var ErrLoopOutOfStep = errors.New("the agent loop's conversation is out of step")

// AgentStart is what StartAgent sends back through Temporal: the run's ID and turn limit, or
// nothing when the claim has no policy period and so no vocabulary to ask with (AdjudicateClaim
// routes it).
type AgentStart struct {
	RunID    string `json:"runId"`
	MaxTurns int    `json:"maxTurns"`
}

// AgentTurnSummary is what AgentTurn sends back: how many calls the turn made, and whether the
// run can't go on from it.
type AgentTurnSummary struct {
	Calls     int  `json:"calls"`
	Malformed bool `json:"malformed"`
}

// AgentToolSummary is what AgentTool sends back: after a turn's last call, how the run ends
// there (an agent.LoopEnd), or empty while it goes on.
type AgentToolSummary struct {
	End string `json:"end"`
}

// Mode returns the agent mode the worker runs: AgentMode, single by default.
func (p *Pipeline) Mode(context.Context) (string, error) {
	switch p.AgentMode {
	case "", AgentModeSingle:
		return AgentModeSingle, nil
	case AgentModeLoop:
		return AgentModeLoop, nil
	}
	return "", fmt.Errorf("pipeline: agent mode %q is neither single nor loop", p.AgentMode)
}

// limits are the run's limits: AgentLimits, or the loop's defaults.
func (p *Pipeline) limits() agent.LoopLimits {
	if p.AgentLimits.MaxTurns > 0 {
		return p.AgentLimits
	}
	return agent.DefaultLimits
}

// StartAgent stores the claim's run, once. A claim no policy year covers starts none.
func (p *Pipeline) StartAgent(ctx context.Context, claimID uuid.UUID) (AgentStart, error) {
	if _, _, _, err := claimPack(ctx, p.Store, claimID); errors.Is(err, claims.ErrNoCover) {
		return AgentStart{}, nil
	} else if err != nil {
		return AgentStart{}, err
	}
	job, ok := p.Config.Jobs[agent.JobAgentLoop]
	if !ok {
		return AgentStart{}, fmt.Errorf("pipeline: models.yaml has no %s job", agent.JobAgentLoop)
	}
	l := p.limits()
	run, err := p.Store.StartAgentRun(ctx, claimID, claims.AgentRunSpec{
		Model: job.Model, PromptVersion: job.PromptVersion, ToolsVersion: agent.ToolsVersion,
		MaxTurns: l.MaxTurns, TokenBudget: l.TokenBudget,
	})
	if err != nil {
		return AgentStart{}, err
	}
	return AgentStart{RunID: run.ID.String(), MaxTurns: run.MaxTurns}, nil
}

// loopJob is the claim's loop job, as the eval builds it: the stored draft, the vocabulary and
// lookups of the pack its policy period selects, and the member's cover.
func (p *Pipeline) loopJob(ctx context.Context, claimID uuid.UUID) (agent.LoopJob, error) {
	sd, err := p.StoredDraft(ctx, claimID)
	if err != nil {
		return agent.LoopJob{}, err
	}
	pack, cover, ix, err := claimPack(ctx, p.Store, claimID)
	if err != nil {
		return agent.LoopJob{}, err
	}
	vocab, err := jobs.VocabularyFor(pack)
	if err != nil {
		return agent.LoopJob{}, err
	}
	return agent.LoopJob{Draft: sd.Draft, Vocab: vocab, Index: ix, Pack: pack, Cover: cover}, nil
}

// conversation is a run's stored messages: every model message by turn, the turns whose calls
// are all answered (the history the next request carries), and the last turn's calls and the
// results stored so far when they aren't all answered.
type conversation struct {
	run     claims.AgentRun
	models  []claims.AgentMessage // turn n is models[n-1]
	turns   []llm.Turn
	open    []llm.ToolCall
	answers []llm.ToolResult
}

func (p *Pipeline) conversation(ctx context.Context, claimID, runID uuid.UUID) (conversation, error) {
	run, err := p.Store.AgentRunOf(ctx, claimID)
	if err != nil {
		return conversation{}, err
	}
	if run.ID != runID {
		return conversation{}, fmt.Errorf("%w: claim %s's run is %s, not %s", ErrLoopOutOfStep, claimID, run.ID, runID)
	}
	msgs, err := p.Store.AgentMessages(ctx, run)
	if err != nil {
		return conversation{}, err
	}
	c := conversation{run: run}
	var calls []llm.ToolCall
	var results []llm.ToolResult
	closeTurn := func() {
		if len(calls) > 0 && len(results) == len(calls) {
			c.turns = append(c.turns, llm.Turn{Role: llm.RoleModel, Calls: calls}, llm.Turn{Role: llm.RoleTool, Results: results})
		} else {
			c.open, c.answers = calls, results
		}
	}
	for _, m := range msgs {
		switch m.Role {
		case claims.AgentRoleModel:
			if len(c.models) > 0 {
				if len(calls) == 0 || len(results) != len(calls) {
					return conversation{}, fmt.Errorf("%w: turn %d follows a turn that isn't answered", ErrLoopOutOfStep, m.Turn)
				}
				closeTurn()
			}
			if m.Turn != len(c.models)+1 {
				return conversation{}, fmt.Errorf("%w: turn %d follows turn %d", ErrLoopOutOfStep, m.Turn, len(c.models))
			}
			c.models = append(c.models, m)
			calls, results = []llm.ToolCall{}, []llm.ToolResult{}
			if err := json.Unmarshal(m.Content, &calls); err != nil {
				return conversation{}, fmt.Errorf("decoding turn %d's calls: %w", m.Turn, err)
			}
		case claims.AgentRoleTool:
			if m.Turn != len(c.models) || m.CallIndex != len(results) || m.CallIndex >= len(calls) {
				return conversation{}, fmt.Errorf("%w: turn %d's result %d is out of order", ErrLoopOutOfStep, m.Turn, m.CallIndex)
			}
			var r llm.ToolResult
			if err := json.Unmarshal(m.Content, &r); err != nil {
				return conversation{}, fmt.Errorf("decoding turn %d's result %d: %w", m.Turn, m.CallIndex, err)
			}
			results = append(results, r)
		}
	}
	if len(c.models) > 0 {
		closeTurn()
	}
	return c, nil
}

// inputTokens is the input tokens the run's turns used, through turn n.
func (c conversation) inputTokens(n int) int64 {
	var sum int64
	for _, m := range c.models[:n] {
		if m.InputTokens != nil {
			sum += *m.InputTokens
		}
	}
	return sum
}

func (c conversation) limits() agent.LoopLimits {
	return agent.LoopLimits{MaxTurns: c.run.MaxTurns, TokenBudget: c.run.TokenBudget}
}

// AgentTurn makes turn n's model call and stores its calls, or returns the turn already stored.
// Turn n follows n-1 turns whose every call is answered.
func (x *Extractor) AgentTurn(ctx context.Context, claimID, runID uuid.UUID, n int) (AgentTurnSummary, error) {
	pl := Pipeline{Store: x.Store, Objects: x.Objects, Config: x.Config}
	c, err := pl.conversation(ctx, claimID, runID)
	if err != nil {
		return AgentTurnSummary{}, err
	}
	if n >= 1 && n <= len(c.models) {
		return turnSummary(c.models[n-1])
	}
	if n != len(c.models)+1 || len(c.turns) != 2*len(c.models) || n > c.run.MaxTurns {
		return AgentTurnSummary{}, fmt.Errorf("%w: turn %d asked for after %d turns of at most %d", ErrLoopOutOfStep, n, len(c.models), c.run.MaxTurns)
	}
	job, err := pl.loopJob(ctx, claimID)
	if err != nil {
		return AgentTurnSummary{}, err
	}
	req, err := agent.LoopRequest(x.Config, job.Vocab, c.turns)
	if err != nil {
		return AgentTurnSummary{}, err
	}
	caller := newPartCaller(x.env(), claimID, agent.JobAgentLoop, false, x.AfterResponse)
	res, err := caller.Call(ctx, req)
	if err != nil {
		return AgentTurnSummary{}, err
	}
	rec, ok := caller.calls[res.Hash]
	if !ok {
		return AgentTurnSummary{}, fmt.Errorf("request %s was made but has no recorded call", res.Hash)
	}
	calls, end, _ := agent.TurnCalls(req, res.Response)
	if calls == nil {
		calls = []llm.ToolCall{}
	}
	content, err := json.Marshal(calls)
	if err != nil {
		return AgentTurnSummary{}, fmt.Errorf("encoding turn %d's calls: %w", n, err)
	}
	tokens := res.Usage.InputTokens
	m := claims.AgentMessage{Turn: n, Role: claims.AgentRoleModel, ModelCallID: &rec.call.ID, InputTokens: &tokens, Content: content}
	if end != agent.LoopRunning {
		m.Ended = claims.AgentEndedMalformed
	}
	got, err := x.Store.SaveAgentMessage(ctx, c.run, m)
	if err != nil {
		return AgentTurnSummary{}, err
	}
	return turnSummary(got)
}

func turnSummary(m claims.AgentMessage) (AgentTurnSummary, error) {
	var calls []llm.ToolCall
	if err := json.Unmarshal(m.Content, &calls); err != nil {
		return AgentTurnSummary{}, fmt.Errorf("decoding turn %d's calls: %w", m.Turn, err)
	}
	return AgentTurnSummary{Calls: len(calls), Malformed: m.Ended != ""}, nil
}

// AgentTool answers call i of turn n and stores the result, or reads the one already stored.
// The tools answer from the state the earlier calls left, rebuilt from the stored conversation
// and checked against it. After the turn's last call it says how the run ends there, if it does.
func (p *Pipeline) AgentTool(ctx context.Context, claimID, runID uuid.UUID, n, i int) (AgentToolSummary, error) {
	c, err := p.conversation(ctx, claimID, runID)
	if err != nil {
		return AgentToolSummary{}, err
	}
	if n < 1 || n != len(c.models) || c.models[n-1].Ended != "" {
		return AgentToolSummary{}, fmt.Errorf("%w: a result for turn %d of %d", ErrLoopOutOfStep, n, len(c.models))
	}
	history, calls, stored := c.turns, c.open, c.answers
	if len(c.turns) == 2*n {
		// Every call of turn n is answered: a retry after the last result committed.
		history = c.turns[:2*(n-1)]
		calls, stored = c.turns[2*n-2].Calls, c.turns[2*n-1].Results
	}
	if i < 0 || i >= len(calls) || i > len(stored) {
		return AgentToolSummary{}, fmt.Errorf("%w: result %d of turn %d, which has %d calls and %d results", ErrLoopOutOfStep, i, n, len(calls), len(stored))
	}
	job, err := p.loopJob(ctx, claimID)
	if err != nil {
		return AgentToolSummary{}, err
	}
	tools, err := agent.Tools()
	if err != nil {
		return AgentToolSummary{}, err
	}
	s, err := agent.StateOf(job, tools, history)
	if err != nil {
		return AgentToolSummary{}, fmt.Errorf("%w: %w", ErrLoopOutOfStep, err)
	}
	// Answer every call through i: the state after call i is what the turn's end depends on.
	results, err := agent.Respond(job, tools, &s, calls[:i+1])
	if err != nil {
		return AgentToolSummary{}, err
	}
	for j := range min(len(stored), i+1) {
		if !sameResult(results[j], stored[j]) {
			return AgentToolSummary{}, fmt.Errorf("%w: turn %d's stored result %d isn't what the tools answer now", ErrLoopOutOfStep, n, j)
		}
	}
	if i == len(stored) {
		content, err := json.Marshal(results[i])
		if err != nil {
			return AgentToolSummary{}, fmt.Errorf("encoding turn %d's result %d: %w", n, i, err)
		}
		got, err := p.Store.SaveAgentMessage(ctx, c.run, claims.AgentMessage{Turn: n, Role: claims.AgentRoleTool, CallIndex: i, Content: content})
		if err != nil {
			return AgentToolSummary{}, err
		}
		var r llm.ToolResult
		if err := json.Unmarshal(got.Content, &r); err != nil || !sameResult(r, results[i]) {
			return AgentToolSummary{}, fmt.Errorf("%w: turn %d's result %d was stored differently", ErrLoopOutOfStep, n, i)
		}
	}
	if i < len(calls)-1 {
		return AgentToolSummary{}, nil
	}
	return AgentToolSummary{End: string(agent.NextEnd(s, n, c.inputTokens(n), c.limits()))}, nil
}

// sameResult compares two results with their content canonical, as the request hash sees them.
func sameResult(a, b llm.ToolResult) bool {
	if a.CallID != b.CallID || a.Name != b.Name || a.IsError != b.IsError {
		return false
	}
	var u, v any
	if json.Unmarshal(a.Content, &u) != nil || json.Unmarshal(b.Content, &v) != nil {
		return false
	}
	cu, errU := json.Marshal(u)
	cv, errV := json.Marshal(v)
	return errU == nil && errV == nil && string(cu) == string(cv)
}

// loopChecks is what the loop's line_classifications row records: how the run ended, why a
// malformed turn couldn't be answered, and how many turns it took.
type loopChecks struct {
	Kind     jobs.AttemptKind `json:"kind"`
	Outcome  string           `json:"outcome"`
	Detail   string           `json:"detail,omitempty"`
	Decisive bool             `json:"decisive"`
	Turns    int              `json:"turns"`
}

// FinishAgent stores the finished run's classification as the deciding line_classifications row
// with source loop, on the last turn's request and model call, with agent.Finish, the function
// the eval's run ends with. A run that hasn't ended is an error. A row already stored is kept.
func (p *Pipeline) FinishAgent(ctx context.Context, claimID, runID uuid.UUID) error {
	c, err := p.conversation(ctx, claimID, runID)
	if err != nil {
		return err
	}
	n := len(c.models)
	if n == 0 {
		return fmt.Errorf("%w: claim %s's run made no turn", ErrLoopOutOfStep, claimID)
	}
	job, err := p.loopJob(ctx, claimID)
	if err != nil {
		return err
	}
	tools, err := agent.Tools()
	if err != nil {
		return err
	}
	s, err := agent.StateOf(job, tools, c.turns)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrLoopOutOfStep, err)
	}
	last := c.models[n-1]
	var end agent.LoopEnd
	var detail string
	switch {
	case last.Ended != "":
		// Why the turn couldn't be answered is in its stored response: read it back.
		res, _, err := callEnv{store: p.Store, objects: p.Objects}.stored(ctx, claimID, agent.JobAgentLoop, hex.EncodeToString(last.RequestHash))
		if err != nil {
			return err
		}
		if _, end, detail = agent.TurnCalls(llm.Request{Tools: tools}, res.Response); end == agent.LoopRunning {
			return fmt.Errorf("%w: turn %d is marked malformed but its response isn't", ErrLoopOutOfStep, n)
		}
	case len(c.turns) != 2*n:
		return fmt.Errorf("%w: turn %d's calls aren't all answered", ErrLoopOutOfStep, n)
	default:
		if end = agent.NextEnd(s, n, c.inputTokens(n), c.limits()); end == agent.LoopRunning {
			return fmt.Errorf("%w: claim %s's run hasn't ended after %d turns", ErrLoopOutOfStep, claimID, n)
		}
	}
	hashes := make([]string, n)
	for i, m := range c.models {
		hashes[i] = hex.EncodeToString(m.RequestHash)
	}
	cls, err := agent.Finish(s, end, detail, hashes)
	if err != nil {
		return err
	}
	output, err := json.Marshal(cls)
	if err != nil {
		return fmt.Errorf("encoding claim %s's loop classification: %w", claimID, err)
	}
	checks, err := json.Marshal(loopChecks{Kind: agent.AttemptLoopTurn, Outcome: string(end), Detail: detail, Decisive: true, Turns: n})
	if err != nil {
		return err
	}
	var hash [32]byte
	if len(last.RequestHash) != len(hash) || last.ModelCallID == nil {
		return fmt.Errorf("%w: turn %d has no model call", ErrLoopOutOfStep, n)
	}
	copy(hash[:], last.RequestHash)
	_, _, err = p.Store.SaveClassifications(ctx, claimID, []claims.ClassificationRow{{
		Source: review.SourceLoop, SchemaVersion: jobs.JobLineClassifier + ".v1", RequestHash: hash,
		ModelCallID: *last.ModelCallID, Output: output, Checks: checks, Valid: cls.Valid, AgentRunID: &c.run.ID,
	}})
	return err
}

// loopStepLimit reads from a stored loop classification's checks whether the run ended at a
// limit.
func loopStepLimit(checks json.RawMessage) (bool, error) {
	var lc loopChecks
	if err := json.Unmarshal(checks, &lc); err != nil {
		return false, fmt.Errorf("decoding the loop's checks: %w", err)
	}
	if !slices.Contains(agent.Ends(), agent.LoopEnd(lc.Outcome)) {
		return false, fmt.Errorf("the loop's checks name the end %q", lc.Outcome)
	}
	return agent.LoopEnd(lc.Outcome).StepLimit(), nil
}
