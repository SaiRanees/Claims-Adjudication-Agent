-- Synthetic scenario data. Nothing here is a real person, policy or hospital.
--
-- Written once by `go run ./cmd/datagen seed` from the scenario specs in the dev half of
-- evals/extraction/split.csv, and checked against them by a test, so edit the specs or the
-- generator, never this file. `go run ./cmd/dev seed` loads it after dev.sql.
--
-- Each scenario below has a policy, one policy year, one member and a hospital, so a claim for
-- its packet can be created through the API. How a spec becomes a row:
--   * IDs are the first 16 bytes of the SHA-256 of "claims-agent/seed/<kind>/<key>", shaped as
--     UUIDv7s with the timestamp dev.sql's IDs have. A policy, its year and its member are keyed
--     by the scenario's ID, and a hospital by its registration number. A second seed, and
--     `datagen upload`, derive the same IDs.
--   * The policy year, sum insured and cumulative bonus are the spec's. The policy's first
--     inception and the member's covered_since are the tranche's continuous_since.
--   * member_code is the printed member ID without its hyphens: the column takes capitals and
--     digits only.
--   * date_of_birth is the one the packet prints. A spec that prints none gets the date as many
--     years before the admission as its age, so the age at admission is the printed age. Those
--     members are marked below.
--   * A hospital's differential billing is the spec's answer. A hospital that isn't registered is
--     unknown to the engine (ADR 0019).
--
-- The policy tables hold one continuous-cover date per member and a cumulative bonus, so a scenario
-- with two tranches is skipped. Earlier use this year, of the sum insured or a sub-limit, is an
-- opening ledger entry (ADR 0024): it names the policy year and the member, and no claim. Its ID is
-- keyed by the scenario's ID and the entry's kind.
--
-- Seeded: 57 scenarios and 57 hospitals. Skipped: 0.

BEGIN;

INSERT INTO policies (id, insurer_code, policy_number, product_code, wording_uin,
                      cover_type, first_inception_date)
VALUES
  ('01930000-0000-77af-9536-f6dcbc4d4d22', 'GODIGIT', 'SYN-ASG-2025-000102', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2023-04-01'), -- golden-02-room-cap-two-percent-binds
  ('01930000-0000-7861-ae02-232117006d87', 'GODIGIT', 'SYN-ASG-2025-000107', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2023-04-01'), -- golden-07-cover-exceeded
  ('01930000-0000-7d7a-b801-566964a913be', 'GODIGIT', 'SYN-ASG-2025-000110', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2023-04-01'), -- golden-10-co-payment-rounds-once
  ('01930000-0000-7adc-90f2-84a53a912b0e', 'GODIGIT', 'SYN-ASG-2025-000111', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2023-04-01'), -- golden-11-room-just-under-cap
  ('01930000-0000-7e61-9a9f-30e670f0a724', 'GODIGIT', 'SYN-ASG-2025-000112', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2023-04-01'), -- golden-12-lump-sum-room-line
  ('01930000-0000-7a5b-b369-1dc89dc601b4', 'GODIGIT', 'SYN-ASG-2025-000113', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2023-04-01'), -- golden-13-more-days-billed-than-segment
  ('01930000-0000-7d5d-a377-861cb6c72b7f', 'GODIGIT', 'SYN-ASG-2025-000115', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2023-04-01'), -- golden-15-no-room-charge
  ('01930000-0000-70be-b119-c4b85df5e7d3', 'GODIGIT', 'SYN-ASG-2025-000116', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2023-04-01'), -- golden-16-undated-line
  ('01930000-0000-7609-ac52-b1a607f7403f', 'GODIGIT', 'SYN-ASG-2025-000120', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2023-04-01'), -- golden-20-annexure-list-iv
  ('01930000-0000-7ca1-b6fe-76a655a65fac', 'GODIGIT', 'SYN-ASG-2025-000121', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2023-04-01'), -- golden-21-annexure-list-v
  ('01930000-0000-7808-a429-fd7010c17ad9', 'GODIGIT', 'SYN-ASG-2025-000122', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2023-04-01'), -- golden-22-more-days-billed-per-day-ratio
  ('01930000-0000-7119-93d5-d4413b42ffc9', 'GODIGIT', 'SYN-ASG-2025-000132', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2022-04-01'), -- golden-32-package-cataract
  ('01930000-0000-7579-98e2-45810d9926fc', 'GODIGIT', 'SYN-ASG-2025-000135', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2023-07-15'), -- golden-35-listed-24-months-first-day-after
  ('01930000-0000-71a2-81f3-91d4d8642fa8', 'GODIGIT', 'SYN-ASG-2025-000137', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2022-09-10'), -- golden-37-listed-36-months-first-day-after
  ('01930000-0000-7a56-8358-d1f509770397', 'GODIGIT', 'SYN-ASG-2025-000138', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2022-11-20'), -- golden-38-pre-existing-last-day-inside
  ('01930000-0000-7027-9a60-a3346d8ba81d', 'GODIGIT', 'SYN-ASG-2025-000140', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2025-05-01'), -- golden-40-first-30-days-day-30
  ('01930000-0000-792d-8171-ca30a6ba85a0', 'GODIGIT', 'SYN-ASG-2025-000143', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2025-05-01'), -- golden-43-accident-in-first-30-days
  ('01930000-0000-7ab8-9037-875242f6c643', 'GODIGIT', 'SYN-ASG-2025-000144', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2024-04-01'), -- golden-44-second-year-no-30-day-wait
  ('01930000-0000-7d73-a0f9-78f1733070ff', 'GODIGIT', 'SYN-ASG-2026-000146', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2024-02-29'), -- golden-46-29-february-inception-first-day-after
  ('01930000-0000-716a-8140-5bec1f07e6e6', 'GODIGIT', 'SYN-ASG-2025-000147', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2023-06-01'), -- golden-47-listed-and-pre-existing
  ('01930000-0000-7d17-a7cc-0554dc55bb5d', 'GODIGIT', 'SYN-ASG-2025-000149', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2025-06-01'), -- golden-49-onset-before-cover-not-pre-existing
  ('01930000-0000-72eb-9887-d423ec5dabe4', 'GODIGIT', 'SYN-ASG-2025-000152', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2022-04-01'), -- golden-52-ambulance-tied-to-cataract
  ('01930000-0000-75ce-a4a6-8e49cad28abf', 'GODIGIT', 'SYN-ASG-2025-200034', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2021-03-01'), -- seeded-accident-ambulance-02
  ('01930000-0000-78a1-a3de-6cca8f53a008', 'GODIGIT', 'SYN-ASG-2025-200036', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2021-01-01'), -- seeded-accident-ambulance-04
  ('01930000-0000-77e1-ab85-d43d4cf624c2', 'GODIGIT', 'SYN-ASG-2025-200039', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2025-04-01'), -- seeded-accident-ambulance-07
  ('01930000-0000-775a-b6ef-4bb6b0400e2c', 'GODIGIT', 'SYN-ASG-2025-200040', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2019-09-01'), -- seeded-accident-ambulance-08
  ('01930000-0000-74df-adae-644a82cd9730', 'GODIGIT', 'SYN-ASG-2025-200058', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2019-03-01'), -- seeded-accident-ambulance-10
  ('01930000-0000-7b70-b503-b4d2a6b25a98', 'GODIGIT', 'SYN-ASG-2025-200017', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2020-02-01'), -- seeded-cataract-day-care-01
  ('01930000-0000-7175-b534-2858dba92971', 'GODIGIT', 'SYN-ASG-2025-200018', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2021-07-01'), -- seeded-cataract-day-care-02
  ('01930000-0000-7b64-9cf4-43be3a216f87', 'GODIGIT', 'SYN-ASG-2025-200019', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2021-12-01'), -- seeded-cataract-day-care-03
  ('01930000-0000-75aa-ae0c-aba753f474cc', 'GODIGIT', 'SYN-ASG-2025-200021', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2019-10-01'), -- seeded-cataract-day-care-05
  ('01930000-0000-7b65-be8b-7e4e7441ccbd', 'GODIGIT', 'SYN-ASG-2025-200023', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2019-08-01'), -- seeded-cataract-day-care-07
  ('01930000-0000-79de-8fb4-d9ac42dc6a6a', 'GODIGIT', 'SYN-ASG-2025-200053', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2018-02-01'), -- seeded-cataract-day-care-09
  ('01930000-0000-7ce3-9493-a1fe4c8a94e6', 'GODIGIT', 'SYN-ASG-2025-200027', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2021-04-01'), -- seeded-icu-step-down-03
  ('01930000-0000-7ef9-b5c1-7b9953e43dec', 'GODIGIT', 'SYN-ASG-2025-200028', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2018-09-01'), -- seeded-icu-step-down-04
  ('01930000-0000-7a3c-bcad-390dce547254', 'GODIGIT', 'SYN-ASG-2025-200029', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2019-02-01'), -- seeded-icu-step-down-05
  ('01930000-0000-7ac1-80a3-c2e6b20d275f', 'GODIGIT', 'SYN-ASG-2025-200030', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2019-07-01'), -- seeded-icu-step-down-06
  ('01930000-0000-7fd1-ab82-1d58c80909d7', 'GODIGIT', 'SYN-ASG-2025-200031', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2019-12-01'), -- seeded-icu-step-down-07
  ('01930000-0000-7904-8364-ae1176e8e0aa', 'GODIGIT', 'SYN-ASG-2025-200055', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2020-12-01'), -- seeded-icu-step-down-09
  ('01930000-0000-798d-ab88-bb994ed4584f', 'GODIGIT', 'SYN-ASG-2025-200042', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2019-07-01'), -- seeded-long-pharmacy-02
  ('01930000-0000-7912-921f-f0ba2633c709', 'GODIGIT', 'SYN-ASG-2025-200044', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2018-05-01'), -- seeded-long-pharmacy-04
  ('01930000-0000-7063-b1cf-f6ef65b1f324', 'GODIGIT', 'SYN-ASG-2025-200046', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2020-03-01'), -- seeded-long-pharmacy-06
  ('01930000-0000-71aa-9e62-23eaa1a93bd0', 'GODIGIT', 'SYN-ASG-2025-200047', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2021-08-01'), -- seeded-long-pharmacy-07
  ('01930000-0000-70a9-b7c4-e63121e3bfb7', 'GODIGIT', 'SYN-ASG-2025-200059', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2018-08-01'), -- seeded-long-pharmacy-09
  ('01930000-0000-73e1-adf5-cc4ee77f7e0e', 'GODIGIT', 'SYN-ASG-2025-200001', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2021-06-01'), -- seeded-medical-01
  ('01930000-0000-7e82-bcef-ef42988b20b9', 'GODIGIT', 'SYN-ASG-2025-200002', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2018-11-01'), -- seeded-medical-02
  ('01930000-0000-727c-9219-023ee897f23c', 'GODIGIT', 'SYN-ASG-2025-200003', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2019-04-01'), -- seeded-medical-03
  ('01930000-0000-7063-8b69-9dc556d975cc', 'GODIGIT', 'SYN-ASG-2025-200005', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2020-02-01'), -- seeded-medical-05
  ('01930000-0000-7af1-828d-579c28d2a8b5', 'GODIGIT', 'SYN-ASG-2025-200006', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2019-07-01'), -- seeded-medical-06
  ('01930000-0000-79f1-93d2-4d37babcda2b', 'GODIGIT', 'SYN-ASG-2025-200007', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2018-12-01'), -- seeded-medical-07
  ('01930000-0000-76cb-8922-45a5fed55e35', 'GODIGIT', 'SYN-ASG-2025-200049', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2020-06-01'), -- seeded-medical-09
  ('01930000-0000-754c-9127-3c0de388623f', 'GODIGIT', 'SYN-ASG-2025-200009', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2019-10-01'), -- seeded-surgery-implant-01
  ('01930000-0000-7567-bf30-98f7af759891', 'GODIGIT', 'SYN-ASG-2025-200011', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2020-08-01'), -- seeded-surgery-implant-03
  ('01930000-0000-7b0c-86fb-3d460a50a817', 'GODIGIT', 'SYN-ASG-2025-200012', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2018-01-01'), -- seeded-surgery-implant-04
  ('01930000-0000-7cd4-ae2a-8f6bc603023c', 'GODIGIT', 'SYN-ASG-2025-200013', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2018-06-01'), -- seeded-surgery-implant-05
  ('01930000-0000-75e9-aaaa-61a0887c13c7', 'GODIGIT', 'SYN-ASG-2025-200015', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2020-04-01'), -- seeded-surgery-implant-07
  ('01930000-0000-7e6c-b908-5b5bb0f4a9bc', 'GODIGIT', 'SYN-ASG-2025-200051', 'arogya-sanjeevani', 'GODHLIP24179V022324', 'individual', DATE '2020-04-01') -- seeded-surgery-implant-09
ON CONFLICT (id) DO NOTHING;

INSERT INTO policy_periods (id, policy_id, starts_on, ends_on, sum_insured_paise, cumulative_bonus_paise)
VALUES
  ('01930000-0000-7b16-b275-ead27ab992c3', '01930000-0000-77af-9536-f6dcbc4d4d22', DATE '2025-04-01', DATE '2026-03-31', 10000000, 0), -- golden-02-room-cap-two-percent-binds
  ('01930000-0000-73f4-bc74-5f82f51eddc4', '01930000-0000-7861-ae02-232117006d87', DATE '2025-04-01', DATE '2026-03-31', 50000000, 0), -- golden-07-cover-exceeded
  ('01930000-0000-7573-8e83-e5678b2f4ab4', '01930000-0000-7d7a-b801-566964a913be', DATE '2025-04-01', DATE '2026-03-31', 50000000, 0), -- golden-10-co-payment-rounds-once
  ('01930000-0000-79c6-b0a7-74dfa89201c9', '01930000-0000-7adc-90f2-84a53a912b0e', DATE '2025-04-01', DATE '2026-03-31', 50000000, 0), -- golden-11-room-just-under-cap
  ('01930000-0000-7b5b-a6aa-30d45b188f17', '01930000-0000-7e61-9a9f-30e670f0a724', DATE '2025-04-01', DATE '2026-03-31', 50000000, 0), -- golden-12-lump-sum-room-line
  ('01930000-0000-7af0-b5e9-f65ad566f31b', '01930000-0000-7a5b-b369-1dc89dc601b4', DATE '2025-04-01', DATE '2026-03-31', 50000000, 0), -- golden-13-more-days-billed-than-segment
  ('01930000-0000-76ef-88be-03d67e9244c4', '01930000-0000-7d5d-a377-861cb6c72b7f', DATE '2025-04-01', DATE '2026-03-31', 30000000, 0), -- golden-15-no-room-charge
  ('01930000-0000-70df-a49e-4bf0ef34b1a0', '01930000-0000-70be-b119-c4b85df5e7d3', DATE '2025-04-01', DATE '2026-03-31', 20000000, 0), -- golden-16-undated-line
  ('01930000-0000-7037-b43f-b2f43bed9a64', '01930000-0000-7609-ac52-b1a607f7403f', DATE '2025-04-01', DATE '2026-03-31', 30000000, 0), -- golden-20-annexure-list-iv
  ('01930000-0000-79fb-a07b-dceb1b0216a1', '01930000-0000-7ca1-b6fe-76a655a65fac', DATE '2025-04-01', DATE '2026-03-31', 50000000, 0), -- golden-21-annexure-list-v
  ('01930000-0000-7ea0-bd62-5dfe30909d84', '01930000-0000-7808-a429-fd7010c17ad9', DATE '2025-04-01', DATE '2026-03-31', 50000000, 0), -- golden-22-more-days-billed-per-day-ratio
  ('01930000-0000-7d7b-b84c-95675d9a67e2', '01930000-0000-7119-93d5-d4413b42ffc9', DATE '2025-04-01', DATE '2026-03-31', 10000000, 0), -- golden-32-package-cataract
  ('01930000-0000-76a9-8122-96005929d706', '01930000-0000-7579-98e2-45810d9926fc', DATE '2025-04-01', DATE '2026-03-31', 30000000, 0), -- golden-35-listed-24-months-first-day-after
  ('01930000-0000-7b2f-8487-bb7cc20c9a1a', '01930000-0000-71a2-81f3-91d4d8642fa8', DATE '2025-04-01', DATE '2026-03-31', 30000000, 0), -- golden-37-listed-36-months-first-day-after
  ('01930000-0000-7215-b8bb-9764e6be5c82', '01930000-0000-7a56-8358-d1f509770397', DATE '2025-04-01', DATE '2026-03-31', 30000000, 0), -- golden-38-pre-existing-last-day-inside
  ('01930000-0000-7afa-a6f5-d5750d96aba0', '01930000-0000-7027-9a60-a3346d8ba81d', DATE '2025-05-01', DATE '2026-04-30', 30000000, 0), -- golden-40-first-30-days-day-30
  ('01930000-0000-7803-ad76-175cda8ce235', '01930000-0000-792d-8171-ca30a6ba85a0', DATE '2025-05-01', DATE '2026-04-30', 30000000, 0), -- golden-43-accident-in-first-30-days
  ('01930000-0000-7e3c-a6d5-bb87a846a702', '01930000-0000-7ab8-9037-875242f6c643', DATE '2025-04-01', DATE '2026-03-31', 30000000, 0), -- golden-44-second-year-no-30-day-wait
  ('01930000-0000-714a-b7e6-d81a101299ff', '01930000-0000-7d73-a0f9-78f1733070ff', DATE '2026-03-01', DATE '2027-02-28', 30000000, 0), -- golden-46-29-february-inception-first-day-after
  ('01930000-0000-7b37-83bd-69923a2bd089', '01930000-0000-716a-8140-5bec1f07e6e6', DATE '2025-04-01', DATE '2026-03-31', 30000000, 0), -- golden-47-listed-and-pre-existing
  ('01930000-0000-7a7d-8222-45eec18ef39f', '01930000-0000-7d17-a7cc-0554dc55bb5d', DATE '2025-06-01', DATE '2026-05-31', 30000000, 0), -- golden-49-onset-before-cover-not-pre-existing
  ('01930000-0000-71de-a9c3-e4cc036be273', '01930000-0000-72eb-9887-d423ec5dabe4', DATE '2025-04-01', DATE '2026-03-31', 10000000, 0), -- golden-52-ambulance-tied-to-cataract
  ('01930000-0000-7911-9f6e-334f26824996', '01930000-0000-75ce-a4a6-8e49cad28abf', DATE '2025-03-01', DATE '2026-02-28', 50000000, 0), -- seeded-accident-ambulance-02
  ('01930000-0000-76d8-9a61-bab60765a7ff', '01930000-0000-78a1-a3de-6cca8f53a008', DATE '2025-01-01', DATE '2025-12-31', 50000000, 0), -- seeded-accident-ambulance-04
  ('01930000-0000-7965-85d0-c24f8656bbd4', '01930000-0000-77e1-ab85-d43d4cf624c2', DATE '2025-04-01', DATE '2026-03-31', 50000000, 0), -- seeded-accident-ambulance-07
  ('01930000-0000-71d0-82e5-32253edf4953', '01930000-0000-775a-b6ef-4bb6b0400e2c', DATE '2025-09-01', DATE '2026-08-31', 30000000, 0), -- seeded-accident-ambulance-08
  ('01930000-0000-7143-abdf-0eb3cc801181', '01930000-0000-74df-adae-644a82cd9730', DATE '2025-03-01', DATE '2026-02-28', 50000000, 0), -- seeded-accident-ambulance-10
  ('01930000-0000-76d1-ae2b-306748c80533', '01930000-0000-7b70-b503-b4d2a6b25a98', DATE '2025-02-01', DATE '2026-01-31', 100000000, 10000000), -- seeded-cataract-day-care-01
  ('01930000-0000-770a-8347-01703afc53e9', '01930000-0000-7175-b534-2858dba92971', DATE '2025-07-01', DATE '2026-06-30', 30000000, 3000000), -- seeded-cataract-day-care-02
  ('01930000-0000-70ca-85b7-c0697f78744a', '01930000-0000-7b64-9cf4-43be3a216f87', DATE '2025-12-01', DATE '2026-11-30', 50000000, 0), -- seeded-cataract-day-care-03
  ('01930000-0000-770d-9712-ad20e9323427', '01930000-0000-75aa-ae0c-aba753f474cc', DATE '2025-10-01', DATE '2026-09-30', 100000000, 0), -- seeded-cataract-day-care-05
  ('01930000-0000-724d-adc0-e1823e994ee0', '01930000-0000-7b65-be8b-7e4e7441ccbd', DATE '2025-08-01', DATE '2026-07-31', 50000000, 0), -- seeded-cataract-day-care-07
  ('01930000-0000-7d69-b7f8-f12cdab73d9c', '01930000-0000-79de-8fb4-d9ac42dc6a6a', DATE '2025-02-01', DATE '2026-01-31', 50000000, 0), -- seeded-cataract-day-care-09
  ('01930000-0000-7a6d-bc13-b3b1abf1d948', '01930000-0000-7ce3-9493-a1fe4c8a94e6', DATE '2025-04-01', DATE '2026-03-31', 50000000, 0), -- seeded-icu-step-down-03
  ('01930000-0000-76dc-b8d9-decdeab6782c', '01930000-0000-7ef9-b5c1-7b9953e43dec', DATE '2025-09-01', DATE '2026-08-31', 100000000, 10000000), -- seeded-icu-step-down-04
  ('01930000-0000-7a2c-8ab9-fe03fd33608d', '01930000-0000-7a3c-bcad-390dce547254', DATE '2025-02-01', DATE '2026-01-31', 30000000, 0), -- seeded-icu-step-down-05
  ('01930000-0000-78a9-b65e-3eaecd2f5509', '01930000-0000-7ac1-80a3-c2e6b20d275f', DATE '2025-07-01', DATE '2026-06-30', 50000000, 0), -- seeded-icu-step-down-06
  ('01930000-0000-78da-9ca4-d690643ae54b', '01930000-0000-7fd1-ab82-1d58c80909d7', DATE '2025-12-01', DATE '2026-11-30', 50000000, 5000000), -- seeded-icu-step-down-07
  ('01930000-0000-784a-a86e-4a7e52ce9021', '01930000-0000-7904-8364-ae1176e8e0aa', DATE '2025-12-01', DATE '2026-11-30', 50000000, 5000000), -- seeded-icu-step-down-09
  ('01930000-0000-72a9-8549-15c232eee2ce', '01930000-0000-798d-ab88-bb994ed4584f', DATE '2025-07-01', DATE '2026-06-30', 50000000, 0), -- seeded-long-pharmacy-02
  ('01930000-0000-77b1-b8ff-a3a38d9ce729', '01930000-0000-7912-921f-f0ba2633c709', DATE '2025-05-01', DATE '2026-04-30', 50000000, 0), -- seeded-long-pharmacy-04
  ('01930000-0000-7c4d-94f6-2e03db0ac8b9', '01930000-0000-7063-b1cf-f6ef65b1f324', DATE '2025-03-01', DATE '2026-02-28', 50000000, 0), -- seeded-long-pharmacy-06
  ('01930000-0000-726c-b1d9-a3a19daa26cb', '01930000-0000-71aa-9e62-23eaa1a93bd0', DATE '2025-08-01', DATE '2026-07-31', 100000000, 0), -- seeded-long-pharmacy-07
  ('01930000-0000-7856-9a64-620d8c4290b4', '01930000-0000-70a9-b7c4-e63121e3bfb7', DATE '2025-08-01', DATE '2026-07-31', 30000000, 0), -- seeded-long-pharmacy-09
  ('01930000-0000-7e7c-abc0-609f02717024', '01930000-0000-73e1-adf5-cc4ee77f7e0e', DATE '2025-06-01', DATE '2026-05-31', 50000000, 0), -- seeded-medical-01
  ('01930000-0000-78d5-ba17-fd16d6f7090c', '01930000-0000-7e82-bcef-ef42988b20b9', DATE '2025-11-01', DATE '2026-10-31', 100000000, 0), -- seeded-medical-02
  ('01930000-0000-71e7-a031-c375c257b12c', '01930000-0000-727c-9219-023ee897f23c', DATE '2025-04-01', DATE '2026-03-31', 50000000, 0), -- seeded-medical-03
  ('01930000-0000-7f3d-acf3-6b558d524eb0', '01930000-0000-7063-8b69-9dc556d975cc', DATE '2025-02-01', DATE '2026-01-31', 100000000, 0), -- seeded-medical-05
  ('01930000-0000-753a-a3cc-19565e30c4c5', '01930000-0000-7af1-828d-579c28d2a8b5', DATE '2025-07-01', DATE '2026-06-30', 100000000, 10000000), -- seeded-medical-06
  ('01930000-0000-748d-866c-5eae00731fd7', '01930000-0000-79f1-93d2-4d37babcda2b', DATE '2025-12-01', DATE '2026-11-30', 50000000, 5000000), -- seeded-medical-07
  ('01930000-0000-77ce-ad9a-b8f2c1ac29eb', '01930000-0000-76cb-8922-45a5fed55e35', DATE '2025-06-01', DATE '2026-05-31', 50000000, 5000000), -- seeded-medical-09
  ('01930000-0000-7321-ae0e-c3933a39f4b3', '01930000-0000-754c-9127-3c0de388623f', DATE '2025-10-01', DATE '2026-09-30', 50000000, 5000000), -- seeded-surgery-implant-01
  ('01930000-0000-7c48-bb5d-e5b4cb429645', '01930000-0000-7567-bf30-98f7af759891', DATE '2025-08-01', DATE '2026-07-31', 50000000, 0), -- seeded-surgery-implant-03
  ('01930000-0000-7c16-ac3a-5d521a63b182', '01930000-0000-7b0c-86fb-3d460a50a817', DATE '2025-01-01', DATE '2025-12-31', 100000000, 0), -- seeded-surgery-implant-04
  ('01930000-0000-7e44-9a52-5337c312f3b3', '01930000-0000-7cd4-ae2a-8f6bc603023c', DATE '2025-06-01', DATE '2026-05-31', 50000000, 0), -- seeded-surgery-implant-05
  ('01930000-0000-7d49-ad0d-5a79581c206b', '01930000-0000-75e9-aaaa-61a0887c13c7', DATE '2025-04-01', DATE '2026-03-31', 50000000, 0), -- seeded-surgery-implant-07
  ('01930000-0000-7f3a-b1ca-541e66abefa1', '01930000-0000-7e6c-b908-5b5bb0f4a9bc', DATE '2025-04-01', DATE '2026-03-31', 30000000, 3000000) -- seeded-surgery-implant-09
ON CONFLICT (id) DO NOTHING;

INSERT INTO members (id, policy_id, member_code, full_name, date_of_birth, relationship, covered_since)
VALUES
  ('01930000-0000-7481-b304-400babe31ed0', '01930000-0000-77af-9536-f6dcbc4d4d22', 'SYNM000502', 'Arjun Mehrotra', DATE '1990-09-01', 'self', DATE '2023-04-01'), -- golden-02-room-cap-two-percent-binds (date of birth derived from the age)
  ('01930000-0000-7489-8fdd-a6b25e25872d', '01930000-0000-7861-ae02-232117006d87', 'SYNM000507', 'Nisha Varkey', DATE '1956-01-12', 'self', DATE '2023-04-01'), -- golden-07-cover-exceeded (date of birth derived from the age)
  ('01930000-0000-783a-aa6a-37e8c5853f5f', '01930000-0000-7d7a-b801-566964a913be', 'SYNM000510', 'Harish Nambiar', DATE '1983-03-02', 'self', DATE '2023-04-01'), -- golden-10-co-payment-rounds-once (date of birth derived from the age)
  ('01930000-0000-7199-8f5d-d3590967178d', '01930000-0000-7adc-90f2-84a53a912b0e', 'SYNM000511', 'Lalitha Venugopal', DATE '1975-10-13', 'self', DATE '2023-04-01'), -- golden-11-room-just-under-cap (date of birth derived from the age)
  ('01930000-0000-75b4-b733-eebd2861afa6', '01930000-0000-7e61-9a9f-30e670f0a724', 'SYNM000512', 'Vikram Sodhi', DATE '1968-11-17', 'self', DATE '2023-04-01'), -- golden-12-lump-sum-room-line (date of birth derived from the age)
  ('01930000-0000-706d-8dad-6b574e54d31b', '01930000-0000-7a5b-b369-1dc89dc601b4', 'SYNM000513', 'Meera Pillai', DATE '1961-12-08', 'self', DATE '2023-04-01'), -- golden-13-more-days-billed-than-segment (date of birth derived from the age)
  ('01930000-0000-77a3-825d-91b4ff593ad3', '01930000-0000-7d5d-a377-861cb6c72b7f', 'SYNM000515', 'Aarti Deshmane', DATE '1995-09-15', 'self', DATE '2023-04-01'), -- golden-15-no-room-charge (date of birth derived from the age)
  ('01930000-0000-7674-a0ec-affeecbd2830', '01930000-0000-70be-b119-c4b85df5e7d3', 'SYNM000516', 'Sanjay Kulkarni', DATE '1989-02-09', 'self', DATE '2023-04-01'), -- golden-16-undated-line (date of birth derived from the age)
  ('01930000-0000-7fdd-839a-bd2e41a2f60f', '01930000-0000-7609-ac52-b1a607f7403f', 'SYNM000520', 'Deepak Choudhury', DATE '1960-08-25', 'self', DATE '2023-04-01'), -- golden-20-annexure-list-iv (date of birth derived from the age)
  ('01930000-0000-7cd9-b248-634e486077fb', '01930000-0000-7ca1-b6fe-76a655a65fac', 'SYNM000521', 'Farida Sheikh', DATE '1954-03-09', 'self', DATE '2023-04-01'), -- golden-21-annexure-list-v (date of birth derived from the age)
  ('01930000-0000-7f69-a1f3-227d00702d1f', '01930000-0000-7808-a429-fd7010c17ad9', 'SYNM000522', 'Harish Nambiar', DATE '1995-01-05', 'self', DATE '2023-04-01'), -- golden-22-more-days-billed-per-day-ratio (date of birth derived from the age)
  ('01930000-0000-704d-ab42-4a3d61e52025', '01930000-0000-7119-93d5-d4413b42ffc9', 'SYNM000532', 'Deepak Choudhury', DATE '1973-01-12', 'self', DATE '2022-04-01'), -- golden-32-package-cataract (date of birth derived from the age)
  ('01930000-0000-7b1e-967a-e6e1984c6975', '01930000-0000-7579-98e2-45810d9926fc', 'SYNM000535', 'Lalitha Venugopal', DATE '1951-07-15', 'self', DATE '2023-07-15'), -- golden-35-listed-24-months-first-day-after (date of birth derived from the age)
  ('01930000-0000-71f2-ad6a-44c7dd64dc44', '01930000-0000-71a2-81f3-91d4d8642fa8', 'SYNM000537', 'Meera Pillai', DATE '1985-09-10', 'self', DATE '2022-09-10'), -- golden-37-listed-36-months-first-day-after (date of birth derived from the age)
  ('01930000-0000-71df-b0cd-dc129f1074bf', '01930000-0000-7a56-8358-d1f509770397', 'SYNM000538', 'Arjun Mehrotra', DATE '1978-11-19', 'self', DATE '2022-11-20'), -- golden-38-pre-existing-last-day-inside (date of birth derived from the age)
  ('01930000-0000-7bbd-9483-363584bb2278', '01930000-0000-7027-9a60-a3346d8ba81d', 'SYNM000540', 'Sanjay Kulkarni', DATE '1964-05-30', 'self', DATE '2025-05-01'), -- golden-40-first-30-days-day-30 (date of birth derived from the age)
  ('01930000-0000-7be1-9296-ed76f15202bf', '01930000-0000-792d-8171-ca30a6ba85a0', 'SYNM000543', 'Nisha Varkey', DATE '1991-05-10', 'self', DATE '2025-05-01'), -- golden-43-accident-in-first-30-days (date of birth derived from the age)
  ('01930000-0000-793e-b719-8d0d349a2361', '01930000-0000-7ab8-9037-875242f6c643', 'SYNM000544', 'Deepak Choudhury', DATE '1984-04-08', 'self', DATE '2024-04-01'), -- golden-44-second-year-no-30-day-wait (date of birth derived from the age)
  ('01930000-0000-7d46-b2cc-eb714d0bc1da', '01930000-0000-7d73-a0f9-78f1733070ff', 'SYNM000546', 'Harish Nambiar', DATE '1971-03-01', 'self', DATE '2024-02-29'), -- golden-46-29-february-inception-first-day-after (date of birth derived from the age)
  ('01930000-0000-72b0-bcdf-171bc53e4c6d', '01930000-0000-716a-8140-5bec1f07e6e6', 'SYNM000547', 'Lalitha Venugopal', DATE '1963-10-06', 'self', DATE '2023-06-01'), -- golden-47-listed-and-pre-existing (date of birth derived from the age)
  ('01930000-0000-76d1-9da5-dfff359d7b53', '01930000-0000-7d17-a7cc-0554dc55bb5d', 'SYNM000549', 'Meera Pillai', DATE '1997-09-15', 'self', DATE '2025-06-01'), -- golden-49-onset-before-cover-not-pre-existing (date of birth derived from the age)
  ('01930000-0000-767e-99bc-78f68e455934', '01930000-0000-72eb-9887-d423ec5dabe4', 'SYNM000552', 'Sanjay Kulkarni', DATE '1976-09-22', 'self', DATE '2022-04-01'), -- golden-52-ambulance-tied-to-cataract (date of birth derived from the age)
  ('01930000-0000-769a-92ee-6809524611de', '01930000-0000-75ce-a4a6-8e49cad28abf', 'SYNM600034', 'Farhan Lobo', DATE '1974-01-27', 'self', DATE '2021-03-01'), -- seeded-accident-ambulance-02
  ('01930000-0000-79bb-be11-17e36d086401', '01930000-0000-78a1-a3de-6cca8f53a008', 'SYNM600036', 'Gopal Mistry', DATE '1963-01-21', 'self', DATE '2021-01-01'), -- seeded-accident-ambulance-04
  ('01930000-0000-750f-8fab-f3f11c3a40b0', '01930000-0000-77e1-ab85-d43d4cf624c2', 'SYNM600039', 'Ishita Acharya', DATE '1956-02-15', 'self', DATE '2025-04-01'), -- seeded-accident-ambulance-07
  ('01930000-0000-785b-926d-94cef2754f03', '01930000-0000-775a-b6ef-4bb6b0400e2c', 'SYNM600040', 'Irfan Acharya', DATE '1958-10-02', 'self', DATE '2019-09-01'), -- seeded-accident-ambulance-08
  ('01930000-0000-73d5-a538-1ac9d00a2508', '01930000-0000-74df-adae-644a82cd9730', 'SYNM600058', 'Farhan Chatterjee', DATE '2001-03-08', 'self', DATE '2019-03-01'), -- seeded-accident-ambulance-10
  ('01930000-0000-77af-aebd-36d0ac7be601', '01930000-0000-7b70-b503-b4d2a6b25a98', 'SYNM600017', 'Jyoti Kamath', DATE '1965-02-18', 'self', DATE '2020-02-01'), -- seeded-cataract-day-care-01
  ('01930000-0000-7440-b212-f6936e1ed96f', '01930000-0000-7175-b534-2858dba92971', 'SYNM600018', 'Jatin Kamath', DATE '1954-04-16', 'self', DATE '2021-07-01'), -- seeded-cataract-day-care-02
  ('01930000-0000-79a2-aa70-6d0b86f76254', '01930000-0000-7b64-9cf4-43be3a216f87', 'SYNM600019', 'Kiran Lobo', DATE '1946-05-24', 'self', DATE '2021-12-01'), -- seeded-cataract-day-care-03
  ('01930000-0000-732d-963c-5a495b47c716', '01930000-0000-75aa-ae0c-aba753f474cc', 'SYNM600021', 'Lata Mistry', DATE '1956-04-21', 'self', DATE '2019-10-01'), -- seeded-cataract-day-care-05
  ('01930000-0000-7352-860c-02905d9c7cd4', '01930000-0000-7b65-be8b-7e4e7441ccbd', 'SYNM600023', 'Madhavi Nair', DATE '1964-09-09', 'self', DATE '2019-08-01'), -- seeded-cataract-day-care-07
  ('01930000-0000-79b9-ab67-22f45e40db45', '01930000-0000-79de-8fb4-d9ac42dc6a6a', 'SYNM600053', 'Chitra Acharya', DATE '1962-05-15', 'self', DATE '2018-02-01'), -- seeded-cataract-day-care-09
  ('01930000-0000-730d-9eb4-3cd89990c76c', '01930000-0000-7ce3-9493-a1fe4c8a94e6', 'SYNM600027', 'Bhavana Iyengar', DATE '1974-11-25', 'self', DATE '2021-04-01'), -- seeded-icu-step-down-03
  ('01930000-0000-707c-a20d-14aecb75a1a2', '01930000-0000-7ef9-b5c1-7b9953e43dec', 'SYNM600028', 'Bharat Iyengar', DATE '1977-03-13', 'self', DATE '2018-09-01'), -- seeded-icu-step-down-04
  ('01930000-0000-7ede-ac39-dfe443231bbf', '01930000-0000-7a3c-bcad-390dce547254', 'SYNM600029', 'Chitra Jadhav', DATE '1991-10-02', 'self', DATE '2019-02-01'), -- seeded-icu-step-down-05
  ('01930000-0000-7b80-a3a8-dab420c55a56', '01930000-0000-7ac1-80a3-c2e6b20d275f', 'SYNM600030', 'Chetan Jadhav', DATE '1985-08-21', 'self', DATE '2019-07-01'), -- seeded-icu-step-down-06
  ('01930000-0000-73f2-8d77-ef2ababcfd8e', '01930000-0000-7fd1-ab82-1d58c80909d7', 'SYNM600031', 'Deepika Kamath', DATE '1989-03-24', 'self', DATE '2019-12-01'), -- seeded-icu-step-down-07
  ('01930000-0000-7ddc-ad07-1e7478843a39', '01930000-0000-7904-8364-ae1176e8e0aa', 'SYNM600055', 'Deepika Bhosale', DATE '1974-04-26', 'self', DATE '2020-12-01'), -- seeded-icu-step-down-09
  ('01930000-0000-7a35-be66-ddcf857330fc', '01930000-0000-798d-ab88-bb994ed4584f', 'SYNM600042', 'Jatin Bhosale', DATE '1998-01-04', 'self', DATE '2019-07-01'), -- seeded-long-pharmacy-02
  ('01930000-0000-7029-9919-98ed7fc9aa91', '01930000-0000-7912-921f-f0ba2633c709', 'SYNM600044', 'Kunal Chatterjee', DATE '1996-05-17', 'self', DATE '2018-05-01'), -- seeded-long-pharmacy-04
  ('01930000-0000-7812-9610-91c184f287db', '01930000-0000-7063-b1cf-f6ef65b1f324', 'SYNM600046', 'Mohan Dsouza', DATE '1982-04-06', 'self', DATE '2020-03-01'), -- seeded-long-pharmacy-06
  ('01930000-0000-755e-b292-7d9a94cc035e', '01930000-0000-71aa-9e62-23eaa1a93bd0', 'SYNM600047', 'Madhavi Gill', DATE '1977-02-02', 'self', DATE '2021-08-01'), -- seeded-long-pharmacy-07
  ('01930000-0000-729a-b2ba-9e8a860c875b', '01930000-0000-70a9-b7c4-e63121e3bfb7', 'SYNM600059', 'Gauri Dsouza', DATE '1995-01-22', 'self', DATE '2018-08-01'), -- seeded-long-pharmacy-09
  ('01930000-0000-7e23-a7f7-72a8748674a6', '01930000-0000-73e1-adf5-cc4ee77f7e0e', 'SYNM600001', 'Asha Acharya', DATE '1957-05-22', 'self', DATE '2021-06-01'), -- seeded-medical-01
  ('01930000-0000-76b4-93c0-7343d81401bd', '01930000-0000-7e82-bcef-ef42988b20b9', 'SYNM600002', 'Anil Acharya', DATE '1996-01-24', 'self', DATE '2018-11-01'), -- seeded-medical-02
  ('01930000-0000-7cc6-8d48-9b63ce075377', '01930000-0000-727c-9219-023ee897f23c', 'SYNM600003', 'Bhavana Bhosale', DATE '1963-09-08', 'self', DATE '2019-04-01'), -- seeded-medical-03
  ('01930000-0000-7691-894f-ca25bd4831ac', '01930000-0000-7063-8b69-9dc556d975cc', 'SYNM600005', 'Chitra Chatterjee', DATE '1983-02-28', 'self', DATE '2020-02-01'), -- seeded-medical-05
  ('01930000-0000-703b-8c44-285eb767e147', '01930000-0000-7af1-828d-579c28d2a8b5', 'SYNM600006', 'Chetan Chatterjee', DATE '1962-04-05', 'self', DATE '2019-07-01'), -- seeded-medical-06
  ('01930000-0000-7f1a-9a54-1ec8d3cba275', '01930000-0000-79f1-93d2-4d37babcda2b', 'SYNM600007', 'Deepika Dsouza', DATE '1999-06-13', 'self', DATE '2018-12-01'), -- seeded-medical-07
  ('01930000-0000-76df-9337-3fe40283294e', '01930000-0000-76cb-8922-45a5fed55e35', 'SYNM600049', 'Asha Mistry', DATE '1961-01-18', 'self', DATE '2020-06-01'), -- seeded-medical-09
  ('01930000-0000-71f2-8b4e-94887e81644e', '01930000-0000-754c-9127-3c0de388623f', 'SYNM600009', 'Farzana Gill', DATE '1962-02-21', 'self', DATE '2019-10-01'), -- seeded-surgery-implant-01
  ('01930000-0000-7ec1-89d9-3a98759a6850', '01930000-0000-7567-bf30-98f7af759891', 'SYNM600011', 'Gauri Hegde', DATE '1963-06-23', 'self', DATE '2020-08-01'), -- seeded-surgery-implant-03
  ('01930000-0000-79a2-8766-ec3bfc7d3503', '01930000-0000-7b0c-86fb-3d460a50a817', 'SYNM600012', 'Gopal Hegde', DATE '1965-04-21', 'self', DATE '2018-01-01'), -- seeded-surgery-implant-04
  ('01930000-0000-7dd8-8394-23b1f025861e', '01930000-0000-7cd4-ae2a-8f6bc603023c', 'SYNM600013', 'Hema Iyengar', DATE '1961-07-20', 'self', DATE '2018-06-01'), -- seeded-surgery-implant-05
  ('01930000-0000-7057-b297-12d4a9019db0', '01930000-0000-75e9-aaaa-61a0887c13c7', 'SYNM600015', 'Ishita Jadhav', DATE '1960-01-10', 'self', DATE '2020-04-01'), -- seeded-surgery-implant-07
  ('01930000-0000-78b9-a77e-51ad0ae975b8', '01930000-0000-7e6c-b908-5b5bb0f4a9bc', 'SYNM600051', 'Bhavana Nair', DATE '1957-02-07', 'self', DATE '2020-04-01') -- seeded-surgery-implant-09
ON CONFLICT (id) DO NOTHING;

INSERT INTO ledger_entries (id, policy_id, policy_period_id, member_id, source, kind, amount_paise)
VALUES
  ('01930000-0000-7b37-9b32-4d3fe07bd0fa', '01930000-0000-7861-ae02-232117006d87', '01930000-0000-73f4-bc74-5f82f51eddc4', '01930000-0000-7489-8fdd-a6b25e25872d', 'opening', 'paid', 40000000) -- golden-07-cover-exceeded
ON CONFLICT (id) DO NOTHING;

INSERT INTO hospitals (id, registration, name, differential_billing)
VALUES
  ('01930000-0000-7d04-8a40-d802adc4c4ab', 'SYN-HR-0002', 'Ravikund Multispeciality Hospital', 'yes'), -- golden-02-room-cap-two-percent-binds
  ('01930000-0000-783f-b320-0a4db51c28ea', 'SYN-HR-0007', 'Tarangpur City Hospital', 'yes'), -- golden-07-cover-exceeded
  ('01930000-0000-7c8b-9194-5ea6d233303e', 'SYN-HR-0010', 'Ravikund Multispeciality Hospital', 'yes'), -- golden-10-co-payment-rounds-once
  ('01930000-0000-72ba-acf4-ac71320efa74', 'SYN-HR-0011', 'Tarangpur City Hospital', 'yes'), -- golden-11-room-just-under-cap
  ('01930000-0000-7715-89f3-41318d0889df', 'SYN-HR-0012', 'Sundervan Care Centre', 'yes'), -- golden-12-lump-sum-room-line
  ('01930000-0000-7b91-a9f4-2c64d034caa9', 'SYN-HR-0013', 'Amberpur General Hospital', 'yes'), -- golden-13-more-days-billed-than-segment
  ('01930000-0000-7219-92d2-153ddb7f1793', 'SYN-HR-0015', 'Tarangpur City Hospital', 'yes'), -- golden-15-no-room-charge
  ('01930000-0000-7354-a735-3431e526042a', 'SYN-HR-0016', 'Sundervan Care Centre', 'yes'), -- golden-16-undated-line
  ('01930000-0000-7abe-9257-36c3ffd733c0', 'SYN-HR-0020', 'Sundervan Care Centre', 'yes'), -- golden-20-annexure-list-iv
  ('01930000-0000-7bd8-894f-78477e22a2ca', 'SYN-HR-0021', 'Amberpur General Hospital', 'yes'), -- golden-21-annexure-list-v
  ('01930000-0000-754a-a981-7e482797d1b9', 'SYN-HR-0022', 'Ravikund Multispeciality Hospital', 'yes'), -- golden-22-more-days-billed-per-day-ratio
  ('01930000-0000-7197-ad58-1acb5ff3b631', 'SYN-HR-0032', 'Drishtipur Eye Hospital', 'no'), -- golden-32-package-cataract
  ('01930000-0000-7f1b-86cf-aa12b4221190', 'SYN-HR-0035', 'Tarangpur City Hospital', 'yes'), -- golden-35-listed-24-months-first-day-after
  ('01930000-0000-7e0a-a2d8-a215f4ffdf66', 'SYN-HR-0037', 'Amberpur General Hospital', 'yes'), -- golden-37-listed-36-months-first-day-after
  ('01930000-0000-792e-9725-6d4779409340', 'SYN-HR-0038', 'Ravikund Multispeciality Hospital', 'yes'), -- golden-38-pre-existing-last-day-inside
  ('01930000-0000-7d9e-89fe-4ec0f061ce24', 'SYN-HR-0040', 'Sundervan Care Centre', 'yes'), -- golden-40-first-30-days-day-30
  ('01930000-0000-71fd-9194-c41819662d0a', 'SYN-HR-0043', 'Tarangpur City Hospital', 'yes'), -- golden-43-accident-in-first-30-days
  ('01930000-0000-7f71-a294-4ad52276e0f0', 'SYN-HR-0044', 'Sundervan Care Centre', 'yes'), -- golden-44-second-year-no-30-day-wait
  ('01930000-0000-7740-a347-22c2dbb08970', 'SYN-HR-0046', 'Ravikund Multispeciality Hospital', 'yes'), -- golden-46-29-february-inception-first-day-after
  ('01930000-0000-7e9e-ac87-3370a37a923f', 'SYN-HR-0047', 'Tarangpur City Hospital', 'yes'), -- golden-47-listed-and-pre-existing
  ('01930000-0000-7e77-9375-2639471d5e6f', 'SYN-HR-0049', 'Amberpur General Hospital', 'yes'), -- golden-49-onset-before-cover-not-pre-existing
  ('01930000-0000-76b3-a478-45980dcfc8fe', 'SYN-HR-0052', 'Drishtipur Eye Hospital', 'no'), -- golden-52-ambulance-tied-to-cataract
  ('01930000-0000-70fc-a8ed-b68d41f2642e', 'SYN-HR-2034', 'Pallavigram City Hospital', 'yes'), -- seeded-accident-ambulance-02
  ('01930000-0000-70b5-8670-620c09bb8e2c', 'SYN-HR-2036', 'Amberpur General Hospital', 'yes'), -- seeded-accident-ambulance-04
  ('01930000-0000-7b27-9cde-af32c1ae0063', 'SYN-HR-2039', 'Kesarvan Heart and General Hospital', 'yes'), -- seeded-accident-ambulance-07
  ('01930000-0000-71c6-90cc-aaba5774dddf', 'SYN-HR-2040', 'Nayakhet Multispeciality Hospital', 'yes'), -- seeded-accident-ambulance-08
  ('01930000-0000-7311-bc32-79675a5ea73d', 'SYN-HR-2058', 'Pallavigram City Hospital', 'yes'), -- seeded-accident-ambulance-10
  ('01930000-0000-781d-a127-8c513e8dc0f6', 'SYN-HR-2017', 'Drishtipur Eye Hospital', 'yes'), -- seeded-cataract-day-care-01
  ('01930000-0000-7bc7-a91a-a8b051148aa5', 'SYN-HR-2018', 'Nayanpur Eye Care Centre', 'no'), -- seeded-cataract-day-care-02
  ('01930000-0000-771d-bbbf-4e98f44909e1', 'SYN-HR-2019', 'Chandmora Eye Institute', 'yes'), -- seeded-cataract-day-care-03
  ('01930000-0000-7991-92c6-648d386eb5a4', 'SYN-HR-2021', 'Nayanpur Eye Care Centre', 'no'), -- seeded-cataract-day-care-05
  ('01930000-0000-7365-a526-84004265f78d', 'SYN-HR-2023', 'Drishtipur Eye Hospital', 'yes'), -- seeded-cataract-day-care-07
  ('01930000-0000-7972-b4a9-f9f016fde592', 'SYN-HR-2053', 'Chandmora Eye Institute', 'yes'), -- seeded-cataract-day-care-09
  ('01930000-0000-7c0e-8bed-d903a66e16a6', 'SYN-HR-2027', 'Sitarkund Care Hospital', 'yes'), -- seeded-icu-step-down-03
  ('01930000-0000-799b-9c27-ad887386f556', 'SYN-HR-2028', 'Amberpur General Hospital', 'yes'), -- seeded-icu-step-down-04
  ('01930000-0000-70bc-b7f8-ddc4fe132ed5', 'SYN-HR-2029', 'Ravikund Multispeciality Hospital', 'yes'), -- seeded-icu-step-down-05
  ('01930000-0000-7441-b0a4-f5220f2d4f65', 'SYN-HR-2030', 'Tarangpur City Hospital', 'yes'), -- seeded-icu-step-down-06
  ('01930000-0000-7918-b5c9-cec3055cca13', 'SYN-HR-2031', 'Kesarvan Heart and General Hospital', 'yes'), -- seeded-icu-step-down-07
  ('01930000-0000-7758-8ea2-dbc4b1a53373', 'SYN-HR-2055', 'Kesarvan Heart and General Hospital', 'yes'), -- seeded-icu-step-down-09
  ('01930000-0000-7fb0-a21f-8e39f117e43c', 'SYN-HR-2042', 'Pallavigram City Hospital', 'yes'), -- seeded-long-pharmacy-02
  ('01930000-0000-7f68-b63a-1c324e808350', 'SYN-HR-2044', 'Amberpur General Hospital', 'yes'), -- seeded-long-pharmacy-04
  ('01930000-0000-7836-98a9-bf34ba964af0', 'SYN-HR-2046', 'Tarangpur City Hospital', 'yes'), -- seeded-long-pharmacy-06
  ('01930000-0000-772d-af65-498c9e3f0deb', 'SYN-HR-2047', 'Kesarvan Heart and General Hospital', 'yes'), -- seeded-long-pharmacy-07
  ('01930000-0000-7aa9-990f-3bf98bb356ed', 'SYN-HR-2059', 'Sitarkund Care Hospital', 'yes'), -- seeded-long-pharmacy-09
  ('01930000-0000-7401-9f3f-560b456572a3', 'SYN-HR-2001', 'Chandmora Medical Centre', 'yes'), -- seeded-medical-01
  ('01930000-0000-756f-86e8-92b4c9b9c275', 'SYN-HR-2002', 'Pallavigram City Hospital', 'no'), -- seeded-medical-02
  ('01930000-0000-7f7a-8beb-0e5c2ea616c8', 'SYN-HR-2003', 'Sitarkund Care Hospital', 'no'), -- seeded-medical-03
  ('01930000-0000-768c-b3bb-8f05807c57c8', 'SYN-HR-2005', 'Ravikund Multispeciality Hospital', 'yes'), -- seeded-medical-05
  ('01930000-0000-7133-b52f-3c74059249ac', 'SYN-HR-2006', 'Tarangpur City Hospital', 'yes'), -- seeded-medical-06
  ('01930000-0000-7b21-b83e-da57295689f4', 'SYN-HR-2007', 'Kesarvan Heart and General Hospital', 'yes'), -- seeded-medical-07
  ('01930000-0000-73d3-8e5e-4609329327f3', 'SYN-HR-2049', 'Chandmora Medical Centre', 'yes'), -- seeded-medical-09
  ('01930000-0000-7d1e-a1f2-71503f8789af', 'SYN-HR-2009', 'Chandmora Medical Centre', 'yes'), -- seeded-surgery-implant-01
  ('01930000-0000-7758-aef1-aef9d044d157', 'SYN-HR-2011', 'Sitarkund Care Hospital', 'yes'), -- seeded-surgery-implant-03
  ('01930000-0000-7ccd-8483-5b351591b9a0', 'SYN-HR-2012', 'Amberpur General Hospital', 'yes'), -- seeded-surgery-implant-04
  ('01930000-0000-744a-9648-8ff4e951df20', 'SYN-HR-2013', 'Ravikund Multispeciality Hospital', 'yes'), -- seeded-surgery-implant-05
  ('01930000-0000-7799-b1cb-945d05698537', 'SYN-HR-2015', 'Kesarvan Heart and General Hospital', 'no'), -- seeded-surgery-implant-07
  ('01930000-0000-7a39-a280-1432ac07005f', 'SYN-HR-2051', 'Sitarkund Care Hospital', 'no') -- seeded-surgery-implant-09
ON CONFLICT (id) DO NOTHING;

COMMIT;
