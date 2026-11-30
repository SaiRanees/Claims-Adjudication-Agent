-- The tables the workflow's extraction steps write (docs/plan/week-4.md, "Data"; ADRs 0017 and
-- 0019): what each accepted file's pages hold, how grouping split them into parts, every
-- model answer with its checks, and the register of hospitals the engine's differential-billing
-- answer comes from.
--
-- Page text and copied fields are document content. They live here and never in logs, traces,
-- audit events or Temporal. The app role gets SELECT and INSERT and no UPDATE or DELETE on the
-- three results tables, so a re-ask or a re-extraction adds a row, and SELECT only on hospitals,
-- which the seed fills. scripts/db-check.sh holds the same grants and fails on any difference.
--
-- Every constraint is named, so a later migration can drop it without reading \d first.
BEGIN;

-- The same-claim guarantee for extractions: a row can't name a file or a model call of another
-- claim. A composite foreign key needs a unique key to point at.
ALTER TABLE documents
    ADD CONSTRAINT documents_id_claim_key UNIQUE (id, claim_id);
ALTER TABLE model_calls
    ADD CONSTRAINT model_calls_id_claim_key UNIQUE (id, claim_id);

-- One row per page of an accepted file, written by PrepareFile from documents.Prepare. A file
-- already prepared has all its rows, and its pages are never changed.
CREATE TABLE document_pages (
    document_id         uuid        NOT NULL REFERENCES documents (id),
    page_number         integer     NOT NULL,
    -- SHA-256 of the page rendered in grayscale at a fixed size, as lower-case hex.
    fingerprint         text        NOT NULL,
    has_text_layer      boolean     NOT NULL,
    -- PDFium's plain text for the page, and the text spans with their boxes.
    text                text        NOT NULL,
    spans               jsonb       NOT NULL,
    -- The earlier page of the claim this page repeats, in this file or another. Recorded, never
    -- dropped.
    repeats_document_id uuid,
    repeats_page_number integer,
    created_at          timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT document_pages_pkey PRIMARY KEY (document_id, page_number),
    CONSTRAINT document_pages_page_number_check CHECK (page_number BETWEEN 1 AND 500),
    CONSTRAINT document_pages_fingerprint_check CHECK (fingerprint ~ '^[0-9a-f]{64}$'),
    CONSTRAINT document_pages_text_size_check CHECK (octet_length(text) <= 1048576),
    CONSTRAINT document_pages_text_layer_check CHECK (NOT has_text_layer OR text <> ''),
    CONSTRAINT document_pages_spans_check CHECK (jsonb_typeof(spans) = 'array'),
    CONSTRAINT document_pages_repeats_fkey FOREIGN KEY (repeats_document_id, repeats_page_number)
        REFERENCES document_pages (document_id, page_number),
    CONSTRAINT document_pages_repeats_both_check
        CHECK ((repeats_document_id IS NULL) = (repeats_page_number IS NULL)),
    -- A page repeats an earlier one: within its own file, one before it.
    CONSTRAINT document_pages_repeats_earlier_check CHECK (
        repeats_document_id IS NULL
        OR repeats_document_id <> document_id
        OR repeats_page_number < page_number)
);

-- A logical document inside one file: a type and a page range, written by GroupClaim. Ranges in
-- one file can't overlap, so re-running grouping can't add a second answer for a page.
CREATE TABLE document_parts (
    id               uuid        PRIMARY KEY,
    document_id      uuid        NOT NULL REFERENCES documents (id),
    -- The page types of page_classification.v1, which differ from the generator's document types
    -- in using underscores.
    type             text        NOT NULL,
    first_page       integer     NOT NULL,
    last_page        integer     NOT NULL,
    -- The first document number its pages print, as printed.
    document_number  text,
    -- Pages the model typed differently that grouping put here, for review.
    relabelled_pages integer[]   NOT NULL DEFAULT '{}',
    created_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT document_parts_type_check CHECK (type IN (
        'claim_form', 'photo_id', 'admission_advice', 'hospital_bill', 'pharmacy_bill',
        'payment_receipt', 'discharge_summary', 'investigation_report', 'prescription',
        'ot_notes', 'implant_invoice', 'bank_details', 'kyc', 'other')),
    CONSTRAINT document_parts_pages_check CHECK (first_page >= 1 AND last_page >= first_page),
    CONSTRAINT document_parts_number_check CHECK (length(document_number) BETWEEN 1 AND 200),
    -- Both ends are pages of the file.
    CONSTRAINT document_parts_first_page_fkey FOREIGN KEY (document_id, first_page)
        REFERENCES document_pages (document_id, page_number),
    CONSTRAINT document_parts_last_page_fkey FOREIGN KEY (document_id, last_page)
        REFERENCES document_pages (document_id, page_number),
    CONSTRAINT document_parts_no_overlap
        EXCLUDE USING gist (document_id WITH =, int4range(first_page, last_page, '[]') WITH &&)
);

-- One model answer for a page or a page range of a file, with the result of each check run on
-- it. Unique (claim, job, request hash), so a retried step finds its answer instead of paying
-- for the call again; a re-ask or a re-extraction is a different request and adds a row.
CREATE TABLE extractions (
    id             uuid        PRIMARY KEY,
    claim_id       uuid        NOT NULL REFERENCES claims (id),
    document_id    uuid        NOT NULL,
    job            text        NOT NULL,
    -- The output schema's name and version, such as claim_facts.v1.
    schema_version text        NOT NULL,
    request_hash   bytea       NOT NULL,
    model_call_id  uuid        NOT NULL,
    first_page     integer     NOT NULL,
    last_page      integer     NOT NULL,
    -- The decoded output, as the job's Go type encodes it.
    output         jsonb       NOT NULL,
    -- Each check's name and result: grounding, arithmetic, totals and the like.
    checks         jsonb       NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT extractions_job_check
        CHECK (job IN ('page_classification', 'line_items', 'claim_facts')),
    CONSTRAINT extractions_schema_version_check CHECK (schema_version ~ '^[a-z][a-z0-9_]*\.v[0-9]+$'),
    CONSTRAINT extractions_request_hash_check CHECK (length(request_hash) = 32),
    CONSTRAINT extractions_pages_check CHECK (first_page >= 1 AND last_page >= first_page),
    -- Page classification reads one page at a time.
    CONSTRAINT extractions_one_page_check CHECK (job <> 'page_classification' OR first_page = last_page),
    CONSTRAINT extractions_output_check
        CHECK (jsonb_typeof(output) = 'object' AND octet_length(output::text) <= 1048576),
    CONSTRAINT extractions_checks_check CHECK (jsonb_typeof(checks) = 'object'),
    CONSTRAINT extractions_request_key UNIQUE (claim_id, job, request_hash),
    CONSTRAINT extractions_model_call_key UNIQUE (model_call_id),
    CONSTRAINT extractions_document_fkey FOREIGN KEY (document_id, claim_id)
        REFERENCES documents (id, claim_id),
    CONSTRAINT extractions_model_call_fkey FOREIGN KEY (model_call_id, claim_id)
        REFERENCES model_calls (id, claim_id),
    CONSTRAINT extractions_first_page_fkey FOREIGN KEY (document_id, first_page)
        REFERENCES document_pages (document_id, page_number),
    CONSTRAINT extractions_last_page_fkey FOREIGN KEY (document_id, last_page)
        REFERENCES document_pages (document_id, page_number)
);
CREATE INDEX extractions_document_idx ON extractions (document_id, job);

-- Reference data (ADR 0019): whether a hospital bills by room category, which no page prints.
-- Keyed by the registration number every hospital page prints. A hospital that isn't here, or a
-- packet that prints no registration, is unknown to the engine, which flags it. The seed fills
-- this table and the services only read it.
CREATE TABLE hospitals (
    id                   uuid        PRIMARY KEY,
    registration         text        NOT NULL,
    name                 text        NOT NULL,
    differential_billing text        NOT NULL,
    created_at           timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT hospitals_registration_key UNIQUE (registration),
    CONSTRAINT hospitals_registration_check CHECK (registration ~ '^[A-Za-z0-9/_-]{1,64}$'),
    CONSTRAINT hospitals_name_check CHECK (length(name) BETWEEN 1 AND 200),
    CONSTRAINT hospitals_differential_billing_check
        CHECK (differential_billing IN ('yes', 'no', 'unknown'))
);

-- What the services may do. Keep scripts/db-check.sh in step with this list.
GRANT SELECT, INSERT ON document_pages, document_parts, extractions TO claims_app;
GRANT SELECT ON hospitals TO claims_app;

COMMIT;
