-- The agent loop (docs/plan/week-5.md, session 6; ADR 0020): a claim's run and its conversation,
-- one row per model turn and one per tool result, each written once. The deciding
-- classification is a line_classifications row with source 'loop' that names its run.
BEGIN;

-- One run of the loop for a claim: the versions it ran under and its limits. A claim runs the
-- loop once.
CREATE TABLE agent_runs (
    id             uuid        PRIMARY KEY,
    claim_id       uuid        NOT NULL REFERENCES claims (id),
    model          text        NOT NULL,
    prompt_version text        NOT NULL,
    tools_version  text        NOT NULL,
    max_turns      integer     NOT NULL,
    -- The input tokens the run's turns may use together; 0 sets no budget.
    token_budget   bigint      NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_runs_claim_key UNIQUE (claim_id),
    CONSTRAINT agent_runs_id_claim_key UNIQUE (id, claim_id),
    CONSTRAINT agent_runs_model_check CHECK (length(model) BETWEEN 1 AND 100),
    CONSTRAINT agent_runs_prompt_version_check CHECK (prompt_version ~ '^v[0-9]+$'),
    CONSTRAINT agent_runs_tools_version_check CHECK (tools_version ~ '^v[0-9]+$'),
    CONSTRAINT agent_runs_max_turns_check CHECK (max_turns BETWEEN 1 AND 64),
    CONSTRAINT agent_runs_token_budget_check CHECK (token_budget >= 0)
);

-- One message of a run. A model message is a turn's calls, with the model call that made them;
-- a tool message is one call's result, numbered by the call it answers. Turns are numbered from
-- 1, and each (turn, role, call) is written once.
CREATE TABLE agent_messages (
    run_id        uuid        NOT NULL,
    claim_id      uuid        NOT NULL,
    turn          integer     NOT NULL,
    role          text        NOT NULL,
    call_index    integer     NOT NULL,
    model_call_id uuid,
    -- A model message: the turn's calls as llm.ToolCall encodes them, an empty array for a turn
    -- that made none. A tool message: the llm.ToolResult.
    content       jsonb       NOT NULL,
    -- On a model message, the turn's input tokens, which the token budget counts.
    input_tokens  bigint,
    -- Why the run can't go on from this turn, on the model message of a malformed turn.
    ended         text,
    created_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_messages_pkey PRIMARY KEY (run_id, turn, role, call_index),
    CONSTRAINT agent_messages_turn_check CHECK (turn BETWEEN 1 AND 64),
    CONSTRAINT agent_messages_role_check CHECK (role IN ('model', 'tool')),
    CONSTRAINT agent_messages_call_index_check CHECK (call_index BETWEEN 0 AND 63),
    -- A model message has its model call, its tokens and index 0; a tool message has none.
    CONSTRAINT agent_messages_model_check CHECK (
        (role = 'model') = (model_call_id IS NOT NULL)
        AND (role = 'model') = (input_tokens IS NOT NULL)
        AND (role = 'tool' OR call_index = 0)),
    CONSTRAINT agent_messages_input_tokens_check CHECK (input_tokens >= 0),
    CONSTRAINT agent_messages_model_call_key UNIQUE (model_call_id),
    CONSTRAINT agent_messages_content_check CHECK (
        jsonb_typeof(content) = CASE role WHEN 'model' THEN 'array' ELSE 'object' END
        AND octet_length(content::text) <= 1048576),
    CONSTRAINT agent_messages_ended_check CHECK (ended IS NULL OR (role = 'model' AND ended = 'malformed')),
    CONSTRAINT agent_messages_run_fkey FOREIGN KEY (run_id, claim_id) REFERENCES agent_runs (id, claim_id),
    CONSTRAINT agent_messages_model_call_fkey FOREIGN KEY (model_call_id, claim_id)
        REFERENCES model_calls (id, claim_id)
);

-- A loop's classification names its run; the single call's names none.
ALTER TABLE line_classifications
    ADD COLUMN agent_run_id uuid,
    ADD CONSTRAINT line_classifications_agent_run_fkey FOREIGN KEY (agent_run_id, claim_id)
        REFERENCES agent_runs (id, claim_id),
    ADD CONSTRAINT line_classifications_agent_run_check
        CHECK ((source = 'loop') = (agent_run_id IS NOT NULL));

-- What the services may do. Keep scripts/db-check.sh in step with this list. Both tables are
-- insert-only, like the rest of the adjudication record; line_classifications' grant already
-- covers the new column.
GRANT SELECT, INSERT ON agent_runs, agent_messages TO claims_app;

COMMIT;
