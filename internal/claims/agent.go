package claims

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The agent loop's record (migration 000005; docs/plan/week-5.md, session 6): a claim's one run,
// and its conversation as one row per model turn and one per tool result, each written once.

// AgentRunSpec is what a run is started with: the versions it runs under and its limits.
type AgentRunSpec struct {
	Model         string
	PromptVersion string
	ToolsVersion  string
	MaxTurns      int
	// TokenBudget is the input tokens the run's turns may use together; 0 sets none.
	TokenBudget int64
}

// AgentRun is a stored run.
type AgentRun struct {
	ID      uuid.UUID
	ClaimID uuid.UUID
	AgentRunSpec
}

// ErrNoAgentRun: the claim has no run of the loop.
var ErrNoAgentRun = errors.New("the claim has no agent run")

// StartAgentRun stores the claim's run, or returns the one already stored: a claim runs the loop
// once, so a retried start gets the first run whatever it asks for.
func (s *Store) StartAgentRun(ctx context.Context, claimID uuid.UUID, spec AgentRunSpec) (AgentRun, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return AgentRun{}, fmt.Errorf("making an agent run ID: %w", err)
	}
	var wrote int
	if err := s.db.QueryRow(ctx, `
		WITH ins AS (
			INSERT INTO agent_runs (id, claim_id, model, prompt_version, tools_version, max_turns, token_budget)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (claim_id) DO NOTHING RETURNING 1)
		SELECT count(*) FROM ins`,
		id, claimID, spec.Model, spec.PromptVersion, spec.ToolsVersion, spec.MaxTurns, spec.TokenBudget).Scan(&wrote); err != nil {
		return AgentRun{}, fmt.Errorf("starting claim %s's agent run: %w", claimID, err)
	}
	return s.AgentRunOf(ctx, claimID)
}

// AgentRunOf reads the claim's run; a claim with none is ErrNoAgentRun.
func (s *Store) AgentRunOf(ctx context.Context, claimID uuid.UUID) (AgentRun, error) {
	r := AgentRun{ClaimID: claimID}
	err := s.db.QueryRow(ctx, `
		SELECT id, model, prompt_version, tools_version, max_turns, token_budget FROM agent_runs WHERE claim_id = $1`,
		claimID).Scan(&r.ID, &r.Model, &r.PromptVersion, &r.ToolsVersion, &r.MaxTurns, &r.TokenBudget)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentRun{}, fmt.Errorf("%w: claim %s", ErrNoAgentRun, claimID)
	}
	if err != nil {
		return AgentRun{}, fmt.Errorf("reading claim %s's agent run: %w", claimID, err)
	}
	return r, nil
}

// The roles of a message.
const (
	AgentRoleModel = "model"
	AgentRoleTool  = "tool"
)

// AgentEndedMalformed marks the model message of a turn the run can't go on from.
const AgentEndedMalformed = "malformed"

// AgentMessage is one message of a run: a model turn's calls, or one call's result.
type AgentMessage struct {
	Turn      int
	Role      string
	CallIndex int
	// ModelCallID, RequestHash and InputTokens are a model message's; a tool message has none.
	ModelCallID *uuid.UUID
	RequestHash []byte
	InputTokens *int64
	// Content is the turn's calls (a JSON array) or the call's result (an object).
	Content json.RawMessage
	// Ended is AgentEndedMalformed on a turn the run can't go on from, or empty.
	Ended string
}

// SaveAgentMessage stores a message once by (run, turn, role, call), and returns the message on
// record: the one given, or one an earlier attempt stored first.
func (s *Store) SaveAgentMessage(ctx context.Context, run AgentRun, m AgentMessage) (AgentMessage, error) {
	var ended *string
	if m.Ended != "" {
		ended = &m.Ended
	}
	var wrote int
	if err := s.db.QueryRow(ctx, `
		WITH ins AS (
			INSERT INTO agent_messages (run_id, claim_id, turn, role, call_index, model_call_id, content, input_tokens, ended)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			ON CONFLICT (run_id, turn, role, call_index) DO NOTHING RETURNING 1)
		SELECT count(*) FROM ins`,
		run.ID, run.ClaimID, m.Turn, m.Role, m.CallIndex, m.ModelCallID, m.Content, m.InputTokens, ended).Scan(&wrote); err != nil {
		return AgentMessage{}, fmt.Errorf("saving turn %d's %s message %d of claim %s: %w", m.Turn, m.Role, m.CallIndex, run.ClaimID, err)
	}
	msgs, err := s.AgentMessages(ctx, run)
	if err != nil {
		return AgentMessage{}, err
	}
	for _, got := range msgs {
		if got.Turn == m.Turn && got.Role == m.Role && got.CallIndex == m.CallIndex {
			return got, nil
		}
	}
	return AgentMessage{}, fmt.Errorf("turn %d's %s message %d of claim %s wasn't stored", m.Turn, m.Role, m.CallIndex, run.ClaimID)
}

// AgentMessages reads a run's messages in order: by turn, the model's before the tool's, and the
// results by call.
func (s *Store) AgentMessages(ctx context.Context, run AgentRun) ([]AgentMessage, error) {
	rows, err := s.db.Query(ctx, `
		SELECT m.turn, m.role, m.call_index, m.model_call_id, c.request_hash, m.input_tokens, m.content, m.ended
		FROM agent_messages m
		LEFT JOIN model_calls c ON c.id = m.model_call_id AND c.claim_id = m.claim_id
		WHERE m.run_id = $1 AND m.claim_id = $2
		ORDER BY m.turn, m.role = 'tool', m.call_index`, run.ID, run.ClaimID)
	if err != nil {
		return nil, fmt.Errorf("reading claim %s's agent messages: %w", run.ClaimID, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (AgentMessage, error) {
		var m AgentMessage
		var ended *string
		if err := r.Scan(&m.Turn, &m.Role, &m.CallIndex, &m.ModelCallID, &m.RequestHash, &m.InputTokens, &m.Content, &ended); err != nil {
			return AgentMessage{}, err
		}
		if ended != nil {
			m.Ended = *ended
		}
		return m, nil
	})
	if err != nil {
		return nil, fmt.Errorf("reading claim %s's agent messages: %w", run.ClaimID, err)
	}
	return out, nil
}
