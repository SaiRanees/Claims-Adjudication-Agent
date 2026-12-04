-- Synthetic development data. Nothing here is a real person, policy or claim.
--
-- One individual Arogya Sanjeevani policy on the Go Digit wording (UIN GODHLIP24179V022324):
-- the 2026-27 policy year with a sum insured of ₹5,00,000, and one insured member who has
-- been covered continuously since 1 April 2023.
--
-- Two more synthetic policies are only for the tests that finalize claims (ADR 0024). A finalized
-- claim writes ledger entries, which are never deleted and spend its policy year's cover, so
-- these tests get policy years of their own and every other test's cover stays untouched:
--   SYN-AS-000002, the claims store's ledger and finalize tests: the 2026-27 year, ₹5,00,000;
--   SYN-AS-000003, the review acceptance test, which takes seeded-surgery-implant-03's packet
--     to decided: its spec's year (1 August 2025 to 31 July 2026), sum insured (₹5,00,000) and
--     continuous cover (since 1 August 2020), with a cumulative bonus of ₹1,00,00,000 so the
--     cover cap doesn't bind for many runs. The bonus only raises that cap; the sub-limits come
--     from the sum insured, so the engine pays what the eval pays. It is far above what the
--     wording allows, and is a test fixture, not a policy.
-- When a test reports its policy year spent, `go run ./cmd/dev reset` clears the ledger.
--
-- Safe to re-run: existing rows are left alone. `go run ./cmd/dev reset` deletes all local data.

BEGIN;

INSERT INTO policies (id, insurer_code, policy_number, product_code, wording_uin,
                      cover_type, first_inception_date)
VALUES ('01930000-0000-7000-8000-000000000001', 'GODIGIT', 'SYN-AS-000001',
        'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2023-04-01')
ON CONFLICT (id) DO NOTHING;

INSERT INTO policy_periods (id, policy_id, starts_on, ends_on,
                            sum_insured_paise, cumulative_bonus_paise)
VALUES ('01930000-0000-7000-8000-000000000101', '01930000-0000-7000-8000-000000000001',
        DATE '2026-04-01', DATE '2027-03-31', 50000000, 0)
ON CONFLICT (id) DO NOTHING;

INSERT INTO members (id, policy_id, member_code, full_name, date_of_birth,
                     relationship, covered_since)
VALUES ('01930000-0000-7000-8000-000000000201', '01930000-0000-7000-8000-000000000001',
        'M01', 'Synthetic Member One', DATE '1986-07-14', 'self', DATE '2023-04-01')
ON CONFLICT (id) DO NOTHING;

INSERT INTO policies (id, insurer_code, policy_number, product_code, wording_uin,
                      cover_type, first_inception_date)
VALUES ('01930000-0000-7000-8000-000000000002', 'GODIGIT', 'SYN-AS-000002',
        'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2023-04-01'),
       ('01930000-0000-7000-8000-000000000003', 'GODIGIT', 'SYN-AS-000003',
        'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2020-08-01')
ON CONFLICT (id) DO NOTHING;

INSERT INTO policy_periods (id, policy_id, starts_on, ends_on,
                            sum_insured_paise, cumulative_bonus_paise)
VALUES ('01930000-0000-7000-8000-000000000102', '01930000-0000-7000-8000-000000000002',
        DATE '2026-04-01', DATE '2027-03-31', 50000000, 0),
       ('01930000-0000-7000-8000-000000000103', '01930000-0000-7000-8000-000000000003',
        DATE '2025-08-01', DATE '2026-07-31', 50000000, 1000000000)
ON CONFLICT (id) DO NOTHING;

INSERT INTO members (id, policy_id, member_code, full_name, date_of_birth,
                     relationship, covered_since)
VALUES ('01930000-0000-7000-8000-000000000202', '01930000-0000-7000-8000-000000000002',
        'M01', 'Synthetic Ledger Member', DATE '1979-02-03', 'self', DATE '2023-04-01'),
       ('01930000-0000-7000-8000-000000000203', '01930000-0000-7000-8000-000000000003',
        'M01', 'Synthetic Review Member', DATE '1968-11-21', 'self', DATE '2020-08-01')
ON CONFLICT (id) DO NOTHING;

COMMIT;
