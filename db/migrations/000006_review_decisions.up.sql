-- The review decision (ADR 0024; docs/plan/week-6.md, session 5): a reviewer's lease on a task,
-- the decision itself, and the inputs it changes. A decision never changes a total and never
-- overwrites what the model or the extraction said: each change is a row beside the value it
-- replaces, and the engine recomputes the payable as a new adjudication version with a new task.
--
-- review_tasks gets UPDATE on the five columns a lease and a decision move, and nothing else:
-- its reasons, adjudication, decision and awaits_decision are written once, at insert.
-- review_decisions and input_changes are insert-only. scripts/db-check.sh holds the same grants
-- and fails on any difference.
BEGIN;

-- A decision names its task and claim together, so a task gains the pair as a key.
ALTER TABLE review_tasks ADD CONSTRAINT review_tasks_id_claim_key UNIQUE (id, claim_id);

-- Whether the task's workflow waits for a decision. Set only at insert, by the AdjudicateClaim,
-- RecomputeClaim or FinalizeClaim that opens it; a task opened before ADR 0024 has none, and
-- decideReviewTask refuses it (409 no_waiting_workflow).
ALTER TABLE review_tasks ADD COLUMN awaits_decision boolean NOT NULL DEFAULT false;

-- One reviewer's decision on one task.
CREATE TABLE review_decisions (
    id              uuid        PRIMARY KEY,
    claim_id        uuid        NOT NULL REFERENCES claims (id),
    task_id         uuid        NOT NULL,
    -- The adjudication version the decision was made on; NULL when the engine couldn't run.
    adjudication_id uuid,
    -- The reviewer's subject, from the token.
    reviewer        text        NOT NULL,
    outcome         text        NOT NULL,
    reason_codes    text[]      NOT NULL,
    note            text,
    -- The claim's version the reviewer saw.
    claim_version   integer     NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT review_decisions_task_key UNIQUE (task_id),
    CONSTRAINT review_decisions_id_claim_key UNIQUE (id, claim_id),
    CONSTRAINT review_decisions_reviewer_check CHECK (length(reviewer) BETWEEN 1 AND 200),
    CONSTRAINT review_decisions_outcome_check CHECK (outcome IN ('approve', 'correct', 'override')),
    CONSTRAINT review_decisions_reason_codes_check CHECK (cardinality(reason_codes) BETWEEN 1 AND 20),
    CONSTRAINT review_decisions_note_check CHECK (length(note) <= 2000),
    CONSTRAINT review_decisions_claim_version_check CHECK (claim_version >= 1),
    -- Only an adjudication can be approved.
    CONSTRAINT review_decisions_approve_check CHECK (outcome <> 'approve' OR adjudication_id IS NOT NULL),
    CONSTRAINT review_decisions_task_fkey FOREIGN KEY (task_id, claim_id)
        REFERENCES review_tasks (id, claim_id),
    CONSTRAINT review_decisions_adjudication_fkey FOREIGN KEY (adjudication_id, claim_id)
        REFERENCES adjudications (id, claim_id)
);

-- The decision whose recompute or finalize opened the task; NULL for the first task. A
-- decision opens at most one task, which is how a retried RecomputeClaim or FinalizeClaim finds
-- the task it already opened.
ALTER TABLE review_tasks ADD COLUMN decision_id uuid;
ALTER TABLE review_tasks ADD CONSTRAINT review_tasks_decision_key UNIQUE (decision_id);
ALTER TABLE review_tasks ADD CONSTRAINT review_tasks_decision_fkey FOREIGN KEY (decision_id, claim_id)
    REFERENCES review_decisions (id, claim_id);

-- One input a decision changes, in the order the reviewer gave them. A line's input names the
-- line; a claim-level input (the condition) names none. model_value is what the extraction or
-- the line classifier said, in the same format as value, kept beside the change; NULL when it
-- said nothing for that input.
CREATE TABLE input_changes (
    decision_id  uuid        NOT NULL,
    claim_id     uuid        NOT NULL,
    seq          integer     NOT NULL,
    line_item_id uuid,
    field        text        NOT NULL,
    model_value  text,
    value        text        NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT input_changes_pkey PRIMARY KEY (decision_id, seq),
    CONSTRAINT input_changes_seq_check CHECK (seq BETWEEN 1 AND 100),
    CONSTRAINT input_changes_field_check CHECK (field IN (
        'amountPaise', 'quantity', 'unitPricePaise', 'serviceDate',
        'category', 'itemList', 'treatment', 'eye',
        'preExisting', 'listedGroup', 'accident')),
    -- The eight line inputs name a line, and the three claim-level ones don't.
    CONSTRAINT input_changes_line_check CHECK (
        (field IN ('preExisting', 'listedGroup', 'accident')) = (line_item_id IS NULL)),
    CONSTRAINT input_changes_model_value_check CHECK (length(model_value) <= 64),
    CONSTRAINT input_changes_value_check CHECK (length(value) <= 64),
    CONSTRAINT input_changes_decision_fkey FOREIGN KEY (decision_id, claim_id)
        REFERENCES review_decisions (id, claim_id),
    CONSTRAINT input_changes_line_item_fkey FOREIGN KEY (line_item_id, claim_id)
        REFERENCES line_items (id, claim_id)
);

-- What the services may do. Keep scripts/db-check.sh in step with this list.
GRANT UPDATE (status, assignee, lease_expires_at, outcome, decided_at) ON review_tasks TO claims_app;
GRANT SELECT, INSERT ON review_decisions, input_changes TO claims_app;

COMMIT;
