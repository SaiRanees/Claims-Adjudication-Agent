-- The tables the engine and routing write (docs/plan/week-5.md, "Data"; ADR 0022): the claim's
-- draft stored once with its lines, the line classifier's answers, each adjudication version
-- with its lines and adjustments, and the review task that sends every claim to a person.
--
-- Descriptions and model output are document content. They live here and never in logs,
-- traces, audit events or Temporal. Every table is insert-only for the app role: it gets SELECT
-- and INSERT, never UPDATE or DELETE, so a recompute is a new version and a re-ask a new row.
-- review_tasks gets its update columns with the review UI, in its own migration.
-- scripts/db-check.sh holds the same grants and fails on any difference.
--
-- Every constraint accepts anything the pipeline can emit (a line whose arithmetic fails keeps
-- its flag, which routing reads), so a bad claim is routed with a reason, never failed by an
-- insert. Only what the engine guarantees is a CHECK: a payable is at most what was billed, and
-- a deduction is above zero. Nothing caps a payable at the claimed amount.
--
-- Every constraint is named, so a later migration can drop it without reading \d first.
BEGIN;

-- The draft's header: dates, stay, differential billing, bill discount, the condition facts as
-- printed and the draft's flags, as extraction.Draft encodes them without its lines. One per
-- claim, written once; lines_sha256 is the SHA-256 of the encoded lines, so a second write can
-- tell the same draft from a different one.
CREATE TABLE claim_drafts (
    claim_id     uuid        PRIMARY KEY REFERENCES claims (id),
    header       jsonb       NOT NULL,
    lines_sha256 bytea       NOT NULL,
    line_count   integer     NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT claim_drafts_header_check
        CHECK (jsonb_typeof(header) = 'object' AND octet_length(header::text) <= 1048576),
    CONSTRAINT claim_drafts_lines_sha256_check CHECK (length(lines_sha256) = 32),
    CONSTRAINT claim_drafts_line_count_check CHECK (line_count >= 0)
);

-- One normalised bill line. A value that wasn't printed or didn't parse is NULL and the line is
-- flagged. No arithmetic CHECK: a line whose quantity times unit price isn't its amount keeps
-- its check_* flag.
CREATE TABLE line_items (
    id               uuid        PRIMARY KEY,
    claim_id         uuid        NOT NULL,
    -- B1-L007: bill 1 in claim order, line 7.
    label            text        NOT NULL,
    document_id      uuid        NOT NULL,
    page_number      integer     NOT NULL,
    bill_type        text        NOT NULL,
    service_date     date,
    description      text        NOT NULL,
    quantity         bigint,
    unit_price_paise bigint,
    amount_paise     bigint,
    -- The code-side rules' candidates: category, Annexure A items and treatment, each with the
    -- rule that fired.
    candidates       jsonb       NOT NULL,
    flags            text[]      NOT NULL DEFAULT '{}',
    created_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT line_items_claim_label_key UNIQUE (claim_id, label),
    CONSTRAINT line_items_id_claim_key UNIQUE (id, claim_id),
    CONSTRAINT line_items_label_check CHECK (label ~ '^B[0-9]{1,4}-L[0-9]{3,5}$'),
    CONSTRAINT line_items_bill_type_check CHECK (bill_type IN ('hospital_bill', 'pharmacy_bill')),
    CONSTRAINT line_items_description_check CHECK (octet_length(description) <= 4096),
    CONSTRAINT line_items_quantity_check CHECK (quantity >= 0),
    CONSTRAINT line_items_unit_price_check CHECK (unit_price_paise >= 0),
    CONSTRAINT line_items_amount_check CHECK (amount_paise >= 0),
    CONSTRAINT line_items_candidates_check CHECK (jsonb_typeof(candidates) = 'object'),
    CONSTRAINT line_items_flags_check CHECK (cardinality(flags) <= 64),
    -- A line belongs to its claim's stored draft, and to a page of one of its claim's files.
    CONSTRAINT line_items_draft_fkey FOREIGN KEY (claim_id) REFERENCES claim_drafts (claim_id),
    CONSTRAINT line_items_document_fkey FOREIGN KEY (document_id, claim_id)
        REFERENCES documents (id, claim_id),
    CONSTRAINT line_items_page_fkey FOREIGN KEY (document_id, page_number)
        REFERENCES document_pages (document_id, page_number)
);

-- One line classifier answer: the single call's (source single) or the loop's submission
-- (source loop, session 6). Unique (claim, source, request hash), so a retried step finds its
-- answer; a re-ask is another request and another row. An answer still invalid after its
-- re-ask is stored as invalid, which routing reads.
CREATE TABLE line_classifications (
    id             uuid        PRIMARY KEY,
    claim_id       uuid        NOT NULL REFERENCES claims (id),
    source         text        NOT NULL,
    schema_version text        NOT NULL,
    request_hash   bytea       NOT NULL,
    model_call_id  uuid        NOT NULL,
    -- The validated classification, as extraction.Classification encodes it.
    output         jsonb       NOT NULL,
    checks         jsonb       NOT NULL,
    validity       text        NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT line_classifications_request_key UNIQUE (claim_id, source, request_hash),
    CONSTRAINT line_classifications_model_call_key UNIQUE (model_call_id),
    CONSTRAINT line_classifications_id_claim_key UNIQUE (id, claim_id),
    CONSTRAINT line_classifications_source_check CHECK (source IN ('single', 'loop')),
    CONSTRAINT line_classifications_schema_version_check
        CHECK (schema_version ~ '^[a-z][a-z0-9_]*\.v[0-9]+$'),
    CONSTRAINT line_classifications_request_hash_check CHECK (length(request_hash) = 32),
    CONSTRAINT line_classifications_output_check
        CHECK (jsonb_typeof(output) = 'object' AND octet_length(output::text) <= 1048576),
    CONSTRAINT line_classifications_checks_check CHECK (jsonb_typeof(checks) = 'object'),
    CONSTRAINT line_classifications_validity_check CHECK (validity IN ('valid', 'invalid')),
    CONSTRAINT line_classifications_model_call_fkey FOREIGN KEY (model_call_id, claim_id)
        REFERENCES model_calls (id, claim_id)
);

-- One adjudication version: the engine's result on the stored draft and one classification,
-- under a pinned rule pack, with the reasons routing found. A recompute is a new version.
CREATE TABLE adjudications (
    id                     uuid        PRIMARY KEY,
    claim_id               uuid        NOT NULL REFERENCES claims (id),
    version                integer     NOT NULL,
    -- rules.Identity's string: id@version+sha256:hex.
    rule_pack              text        NOT NULL,
    engine_version         text        NOT NULL,
    line_classification_id uuid        NOT NULL,
    claimed_paise          bigint      NOT NULL,
    billed_paise           bigint      NOT NULL,
    payable_paise          bigint      NOT NULL,
    -- The engine's flags as rules.Flag encodes them: code, line and figure.
    flags                  jsonb       NOT NULL,
    reason_codes           text[]      NOT NULL DEFAULT '{}',
    created_at             timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT adjudications_claim_version_key UNIQUE (claim_id, version),
    CONSTRAINT adjudications_id_claim_key UNIQUE (id, claim_id),
    CONSTRAINT adjudications_version_check CHECK (version >= 1),
    CONSTRAINT adjudications_rule_pack_check CHECK (length(rule_pack) BETWEEN 1 AND 200),
    CONSTRAINT adjudications_engine_version_check CHECK (engine_version ~ '^[0-9]+\.[0-9]+\.[0-9]+$'),
    CONSTRAINT adjudications_amounts_check
        CHECK (claimed_paise >= 0 AND billed_paise >= 0 AND payable_paise >= 0),
    -- The engine's guarantee. Nothing caps the payable at the claimed amount.
    CONSTRAINT adjudications_payable_check CHECK (payable_paise <= billed_paise),
    CONSTRAINT adjudications_flags_check CHECK (jsonb_typeof(flags) = 'array'),
    CONSTRAINT adjudications_reason_codes_check CHECK (cardinality(reason_codes) <= 64),
    CONSTRAINT adjudications_classification_fkey FOREIGN KEY (line_classification_id, claim_id)
        REFERENCES line_classifications (id, claim_id)
);

-- One line of one adjudication version: what the engine ran it as, and what it pays.
CREATE TABLE adjudication_lines (
    adjudication_id uuid        NOT NULL,
    claim_id        uuid        NOT NULL,
    line_item_id    uuid        NOT NULL,
    category        text        NOT NULL,
    -- The Annexure A list the line ran as, such as list-ii, or NULL.
    item_list       text,
    treatment       text,
    eye             text,
    confidence      integer     NOT NULL,
    clause_ids      text[]      NOT NULL DEFAULT '{}',
    billed_paise    bigint      NOT NULL,
    payable_paise   bigint      NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT adjudication_lines_pkey PRIMARY KEY (adjudication_id, line_item_id),
    CONSTRAINT adjudication_lines_category_check CHECK (category IN (
        'room-rent', 'nursing', 'patient-diet', 'icu-charges', 'professional-fees',
        'operation-theatre', 'other-hospital-charges', 'pharmacy-consumables',
        'implants-devices', 'diagnostics', 'road-ambulance')),
    CONSTRAINT adjudication_lines_item_list_check
        CHECK (item_list IN ('list-i', 'list-ii', 'list-iii', 'list-iv', 'list-v')),
    CONSTRAINT adjudication_lines_treatment_check CHECK (treatment IN ('cataract', 'modern-treatment')),
    -- An eye is named for a cataract, and only then.
    CONSTRAINT adjudication_lines_eye_check
        CHECK (eye IS NULL OR (eye IN ('left', 'right') AND treatment IS NOT DISTINCT FROM 'cataract')),
    CONSTRAINT adjudication_lines_confidence_check CHECK (confidence BETWEEN 0 AND 100),
    CONSTRAINT adjudication_lines_clause_ids_check CHECK (cardinality(clause_ids) <= 3),
    CONSTRAINT adjudication_lines_amounts_check CHECK (billed_paise >= 0 AND payable_paise >= 0),
    CONSTRAINT adjudication_lines_payable_check CHECK (payable_paise <= billed_paise),
    CONSTRAINT adjudication_lines_adjudication_fkey FOREIGN KEY (adjudication_id, claim_id)
        REFERENCES adjudications (id, claim_id),
    CONSTRAINT adjudication_lines_line_item_fkey FOREIGN KEY (line_item_id, claim_id)
        REFERENCES line_items (id, claim_id)
);

-- One rule's reduction of one line (or, with no line, of the whole claim), in the engine's
-- order, with an explanation code wrote from the rule and its inputs.
CREATE TABLE adjustments (
    id              uuid        PRIMARY KEY,
    adjudication_id uuid        NOT NULL,
    claim_id        uuid        NOT NULL,
    seq             integer     NOT NULL,
    line_item_id    uuid,
    rule_id         text        NOT NULL,
    -- Empty for an unmodelled rule, which cites no clause.
    clause_id       text        NOT NULL,
    deducted_paise  bigint      NOT NULL,
    -- The figures the rule used, as rules.Input encodes them.
    inputs          jsonb       NOT NULL,
    explanation     text        NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT adjustments_seq_key UNIQUE (adjudication_id, seq),
    CONSTRAINT adjustments_seq_check CHECK (seq >= 1),
    CONSTRAINT adjustments_rule_id_check CHECK (length(rule_id) BETWEEN 1 AND 200),
    CONSTRAINT adjustments_clause_id_check CHECK (length(clause_id) <= 200),
    -- The engine never writes a zero adjustment.
    CONSTRAINT adjustments_deducted_check CHECK (deducted_paise > 0),
    CONSTRAINT adjustments_inputs_check CHECK (jsonb_typeof(inputs) = 'array'),
    CONSTRAINT adjustments_explanation_check CHECK (length(explanation) BETWEEN 1 AND 2000),
    CONSTRAINT adjustments_adjudication_fkey FOREIGN KEY (adjudication_id, claim_id)
        REFERENCES adjudications (id, claim_id),
    CONSTRAINT adjustments_line_item_fkey FOREIGN KEY (line_item_id, claim_id)
        REFERENCES line_items (id, claim_id)
);

-- The task that puts a claim in front of a person, with why (ADR 0022). A claim the engine
-- couldn't run has a task and no adjudication. Every claim gets one; an empty reason list
-- means nothing was found. One open task per claim.
CREATE TABLE review_tasks (
    id               uuid        PRIMARY KEY,
    claim_id         uuid        NOT NULL REFERENCES claims (id),
    adjudication_id  uuid,
    reason_codes     text[]      NOT NULL DEFAULT '{}',
    status           text        NOT NULL DEFAULT 'open',
    assignee         text,
    lease_expires_at timestamptz,
    outcome          text,
    decided_at       timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT review_tasks_status_check CHECK (status IN ('open', 'leased', 'decided')),
    CONSTRAINT review_tasks_outcome_check CHECK (outcome IN ('approve', 'correct', 'override')),
    CONSTRAINT review_tasks_reason_codes_check CHECK (cardinality(reason_codes) <= 64),
    CONSTRAINT review_tasks_assignee_check CHECK (length(assignee) BETWEEN 1 AND 200),
    -- A leased task has its reviewer and lease, and a decided one its outcome and time.
    CONSTRAINT review_tasks_leased_check
        CHECK (status <> 'leased' OR (assignee IS NOT NULL AND lease_expires_at IS NOT NULL)),
    CONSTRAINT review_tasks_decided_check
        CHECK ((status = 'decided') = (outcome IS NOT NULL AND decided_at IS NOT NULL)),
    CONSTRAINT review_tasks_adjudication_fkey FOREIGN KEY (adjudication_id, claim_id)
        REFERENCES adjudications (id, claim_id)
);
CREATE UNIQUE INDEX review_tasks_one_open_idx ON review_tasks (claim_id) WHERE status <> 'decided';

-- What the services may do. Keep scripts/db-check.sh in step with this list.
GRANT SELECT, INSERT ON claim_drafts, line_items, line_classifications, adjudications,
    adjudication_lines, adjustments, review_tasks TO claims_app;

COMMIT;
