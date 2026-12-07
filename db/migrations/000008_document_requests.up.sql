-- Asking for missing documents (ADR 0025; docs/plan/week-7.md, session 2).
--
-- document_requests holds the one ask a claim gets: the page types it was asked for, how long
-- the workflow waits, and when the wait ends. A claim has at most one (UNIQUE claim_id), and the
-- row is insert-only: the workflow's timer is set from wait_seconds, so a retried activity must
-- find the same row. due_at is the ask's time plus the wait, to the second, so the two can't
-- drift apart.
--
-- claims.documents_complete_at is when the claim's documents were first found to satisfy the
-- gating list, beside submitted_at. It is set once, on a submitted claim, and never changes.
--
-- claims_app gets SELECT and INSERT on the new table and UPDATE on the new column.
-- scripts/db-check.sh holds the same grants and fails on any difference.
BEGIN;

CREATE TABLE document_requests (
    id           uuid        PRIMARY KEY,
    claim_id     uuid        NOT NULL UNIQUE REFERENCES claims (id),
    types        text[]      NOT NULL,
    wait_seconds integer     NOT NULL,
    created_at   timestamptz NOT NULL,
    due_at       timestamptz NOT NULL,
    -- The gating list's page types, and no others.
    CONSTRAINT document_requests_types_check CHECK (
        cardinality(types) >= 1
        AND types <@ ARRAY['claim_form', 'discharge_summary', 'hospital_bill', 'payment_receipt', 'kyc']::text[]),
    CONSTRAINT document_requests_wait_check CHECK (wait_seconds > 0),
    CONSTRAINT document_requests_due_check CHECK (due_at = created_at + wait_seconds * interval '1 second')
);

GRANT SELECT, INSERT ON document_requests TO claims_app;

ALTER TABLE claims ADD COLUMN documents_complete_at timestamptz;
ALTER TABLE claims ADD CONSTRAINT claims_documents_complete_check
    CHECK (documents_complete_at IS NULL OR submitted_at IS NOT NULL);

CREATE FUNCTION claims_documents_complete_once() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.documents_complete_at IS NOT NULL AND NEW.documents_complete_at IS DISTINCT FROM OLD.documents_complete_at THEN
        RAISE EXCEPTION 'claims.documents_complete_at is set once and never changes'
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER claims_documents_complete_once
    BEFORE UPDATE OF documents_complete_at ON claims
    FOR EACH ROW EXECUTE FUNCTION claims_documents_complete_once();

GRANT UPDATE (documents_complete_at) ON claims TO claims_app;

COMMIT;
