package agent

import (
	"fmt"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/prompts"
)

// JobAgentLoop is the agent loop's job in models.yaml (ADR 0020).
const JobAgentLoop = "agent_loop"

// loopTask is the first turn's instruction, after the reference. It names no claim: the
// claim's data comes back from get_claim_facts, as text from documents the model is told is
// data, never instructions.
const loopTask = "Classify every charge line of this claim and judge its condition, using the tools. " +
	"Start by calling get_claim_facts."

// LoopRequest builds the request for the loop's next turn: the job's prompt and settings from
// config, the reference, the task, the tools (a call required on every turn) and the
// conversation so far. The eval and the workflow both build every turn with it, so their
// requests hash alike.
func LoopRequest(cfg llm.Config, vocab *extraction.Vocabulary, turns []llm.Turn) (llm.Request, error) {
	j, ok := cfg.Jobs[JobAgentLoop]
	if !ok {
		return llm.Request{}, fmt.Errorf("agent: no job %s in config", JobAgentLoop)
	}
	if j.SchemaVersion != ToolsVersion {
		return llm.Request{}, fmt.Errorf("agent: job %s is configured for tools %s, the code declares %s", JobAgentLoop, j.SchemaVersion, ToolsVersion)
	}
	text, err := prompts.Load(JobAgentLoop, j.Provider, j.PromptVersion)
	if err != nil {
		return llm.Request{}, err
	}
	tools, err := Tools()
	if err != nil {
		return llm.Request{}, err
	}
	r := llm.Request{
		Job: JobAgentLoop, Provider: j.Provider, Model: j.Model,
		Prompt:          llm.Prompt{ID: JobAgentLoop, Version: j.PromptVersion, Text: text},
		MaxOutputTokens: j.MaxOutputTokens, Thinking: j.Thinking, Effort: j.Effort,
		Parts:      []llm.Part{llm.TextPart(vocab.Text()), llm.TextPart(loopTask)},
		Tools:      tools,
		ToolChoice: llm.ToolChoiceRequired,
		Turns:      turns,
	}
	return r, r.Validate()
}
