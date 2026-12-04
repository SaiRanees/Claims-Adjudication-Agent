-- The ledger (ADR 0024; docs/plan/week-6.md, session 6): what each finalized claim spent from
-- its policy year, as insert-only entries. A balance is the sum of its entries, so no row that
-- holds money is ever updated; finalize serialises a policy year with a transaction-scoped
-- advisory lock instead of a locked balance row (the departure from architecture.md that ADR
-- 0024 records).
--
-- Each entry is one amount of one kind, above zero:
--   paid              the payable, which the engine reads back as the year's earlier use of the
--                     sum insured and bonus (counted per policy year);
--   cataract_left,    what the claim's cataract lines were admitted at, per eye, before the
--   cataract_right    co-payment (counted per policy year and member);
--   modern_treatment  what the claim's C.I.6 lines were admitted at (per year and member).
-- A finalized claim writes each kind at most once. An opening entry is earlier use from before
-- the system, written only by the seed: it names no claim and no adjudication.
--
-- claims_app gets SELECT and INSERT. scripts/db-check.sh holds the same grants and fails on any
-- difference.
BEGIN;

-- The keys the ledger's foreign keys need, so an entry's member, policy year and claim belong
-- to one policy.
ALTER TABLE members ADD CONSTRAINT members_id_policy_key UNIQUE (id, policy_id);
ALTER TABLE policy_periods ADD CONSTRAINT policy_periods_id_policy_key UNIQUE (id, policy_id);
ALTER TABLE claims ADD CONSTRAINT claims_id_member_key UNIQUE (id, member_id);

CREATE TABLE ledger_entries (
    id               uuid        PRIMARY KEY,
    policy_id        uuid        NOT NULL REFERENCES policies (id),
    policy_period_id uuid        NOT NULL,
    member_id        uuid        NOT NULL,
    source           text        NOT NULL,
    -- The claim and the approved adjudication version that spent it; both NULL for an opening
    -- entry.
    claim_id         uuid,
    adjudication_id  uuid,
    kind             text        NOT NULL,
    amount_paise     bigint      NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT ledger_entries_source_check CHECK (source IN ('finalize', 'opening')),
    CONSTRAINT ledger_entries_kind_check
        CHECK (kind IN ('paid', 'cataract_left', 'cataract_right', 'modern_treatment')),
    CONSTRAINT ledger_entries_amount_check CHECK (amount_paise > 0),
    -- A finalize names its claim and version, and an opening entry names neither.
    CONSTRAINT ledger_entries_claim_check CHECK (
        (source = 'finalize' AND claim_id IS NOT NULL AND adjudication_id IS NOT NULL)
        OR (source = 'opening' AND claim_id IS NULL AND adjudication_id IS NULL)),
    -- One entry of each kind per finalized claim.
    CONSTRAINT ledger_entries_claim_kind_key UNIQUE (claim_id, kind),
    CONSTRAINT ledger_entries_period_fkey FOREIGN KEY (policy_period_id, policy_id)
        REFERENCES policy_periods (id, policy_id),
    CONSTRAINT ledger_entries_member_fkey FOREIGN KEY (member_id, policy_id)
        REFERENCES members (id, policy_id),
    CONSTRAINT ledger_entries_claim_fkey FOREIGN KEY (claim_id, member_id)
        REFERENCES claims (id, member_id),
    CONSTRAINT ledger_entries_adjudication_fkey FOREIGN KEY (adjudication_id, claim_id)
        REFERENCES adjudications (id, claim_id)
);
-- The cover read sums a year's entries, and a member's within it.
CREATE INDEX ledger_entries_period_member_idx ON ledger_entries (policy_period_id, member_id);

-- What the services may do. Keep scripts/db-check.sh in step with this list.
GRANT SELECT, INSERT ON ledger_entries TO claims_app;

COMMIT;
