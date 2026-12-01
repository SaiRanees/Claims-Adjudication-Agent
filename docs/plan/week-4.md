# Week 4 · Demo, part 1: claim facts, the extraction steps in the workflow, and M2's baseline

The plan changed on 29 November: instead of architecture.md's weeks 4 to 8 in milestone order, weeks 4 and 5 build a working end-to-end demo, and the rest follows it. By the end of week 4, a submitted claim's workflow prepares, classifies and extracts its packet and normalises the lines, storing every result in Postgres; the discharge-summary facts job is recorded; the dev half shows every page type; and M2's baseline is set in `evals/thresholds.yaml` and gated in CI. Week 5 adds the line classifier, the engine, review routing, one upload-and-status page and the end-to-end eval, and records the demo.

Drafted 29 November and reviewed against the repo (see "Review notes" at the end). Sai accepted the plan as written on 30 November: every "Decide first" item is ticked and ADRs 0017 to 0020 are accepted. ADR 0021 stays proposed until Sai approves its npm packages, before week 5's session 4.

## The demo's scope

Sai's list, 29 November, with the changes this plan proposes.

**Kept, as Sai listed:** the discharge-summary facts job; prepare, classify and extract as idempotent activities in the claim workflow, with migration 000003 (`document_pages`, `document_parts`, `extractions`); normalising extracted lines into the engine's categories, including intensivist and critical-care nursing as `icu-charges` (Definition 24) and the ambulance ties ([ADR 0012](../adr/0012-road-ambulance-limit-before-treatment-limits.md)); the agent step that classifies lines with clause IDs and confidence and calls the engine; review routing on low confidence, red flags or instruction-like text; and one upload-and-status page.

**Moved into the demo, because without each one it can't run or can't be trusted:**

- **Seeding the scenarios' policies and members, and `datagen upload`.** A claim needs a seeded member, and the engine needs that member's cover. Neither the seed nor a client exists for the packets today.
- **Hand-checked transcriptions of the wording's lists:** Annexure A in full, Excl02's listed conditions and C.I.6's modern treatments. The code-side item lookup is the guard against the model marking a non-payable item payable (architecture.md, "Failure modes"). It needs the whole list; the generator's short table is test data.
- **The end-to-end eval:** payable exact match, silent errors and the share sent to review on the dev half. Without it, the demo shows a number nobody has checked, and architecture.md never cuts the evals.
- **Reading the result:** `GET /v1/claims/{id}/adjudication` and one `review_tasks` row per claim. The status page needs something to show, and routing needs somewhere to land.
- **Row grounding** (an amount must sit on its description's printed line). ADR 0015 promised it for week 4. It needs no model calls, and it's the one check that catches two amounts swapped on a page, which otherwise pass grounding and the totals check and become a silent wrong payable.

**Changed:** matching a diagnosis to a listed condition, and judging a pre-existing disease, leave the facts job for the agent (see Decide first). The facts job copies what the discharge summary prints, as ADR 0015 requires.

**Postponed until after the demo, in Sai's order, with three additions:**

1. Degraded scans and two-pass agreement. Until then, a page without a text layer can't be grounded and sends the claim to review. The M2 baseline covers clean packets only, so M2's gate is met only for clean packets until these land.
2. Asking for missing documents, with the full checklist (see Decide first). Until then, an incomplete packet goes to review.
3. The full review UI with corrections, the decision endpoint and the ledger written at finalize.
4. Dashboards and alerts.
5. The 30-packet adversarial set, with cross-bill deduplication, since only those packets bill one item twice. One fixture page with planted instruction-like text is pulled forward as a test, so that route is exercised now (week 5, session 2).
6. Added: workflow versioning with replay tests on recorded histories, before any claim has to survive a deploy. Until then, dev workflows are terminated whenever `ClaimWorkflow` changes, as in week 3.
7. Added: the clause table, `get_clause` and `search_clauses`, and the MCP server. The demo's clause IDs are the rule pack's, checked in code.
8. Added: the live events endpoint. The page polls `GET /v1/claims/{id}`.

The order of the postponed list is right as Sai gave it: degraded scans first, because they're what turns M2's clean-packet baseline into the real gate.

## Decide first

- [x] **Every demo claim stops at a person.** Auto-finalizing stays off (architecture.md), so every claim ends in `in_review` with a proposed adjudication and a `review_tasks` row, never `decided`. Routing therefore decides the *reasons* a claim carries, and a clean claim carries none. A **silent error** is a payable that differs from the truth's with no reason on the claim. The end-to-end eval reports payable exact match on every packet. It counts silent errors twice: once with every reason, and once ignoring the incomplete-packet reason. That reason is on every packet over ₹1 lakh without KYC and on all 22 dev packets without a discharge summary, so on its own it would excuse any wrong payable among them. Both counts have a target of zero.
- [x] **Requests name content, never rows** ([ADR 0017](../adr/0017-extraction-activities-in-the-claim-workflow.md)). No database ID, timestamp or row order reaches a model request. A page or range is named by its file's SHA-256, its page numbers and its derivation version (ADR 0014), and a line by a label assigned in claim order (`B1-L007`). IDs are mapped outside the request. Without this, the workflow's request hashes never match the eval's, so the committed cassettes can't test the workflow, and a retried activity that re-inserts rows hashes differently and calls again. Session 7's done-when proves it on one packet.
- [x] **The facts job copies; conditions are judged later.** Recommended: `claim_facts.v1` copies, as printed, the diagnosis, procedure, accident answer, onset date, admission and discharge dates, the stay's rows, the surgery date, the hospital's registration number and the history paragraph (capped at 500 characters, the cut recorded). It doesn't match the diagnosis to Excl02 or judge a pre-existing disease. Three reasons:
  - Matching is a judgment, not a copy (ADR 0015).
  - A list in the schema would make every correction to the transcription re-record the facts job.
  - Architecture.md already makes the match the model's call with a reviewer's confirmation, through `check_waiting_period`. So week 5's classifier proposes the listed condition and the pre-existing judgment with a confidence, code matches the diagnosis against the transcribed list beside it, and either proposal on its own is a routing reason.
- [x] **Facts no page prints come from reference data** ([ADR 0019](../adr/0019-reference-data-for-facts-no-page-prints.md)). Checked in the repo:
  - Nothing in a packet prints whether the hospital bills by room category: 88 specs say yes, 11 no and 1 unknown. Recommended: a seeded `hospitals` register keyed by the registration number every hospital page prints (`Regd. No. SYN-HR-0038`), which the facts job copies. A hospital not in the register is `unknown`, which the engine flags.
  - Cover comes from the policy tables. Those hold one continuous-cover date and a cumulative bonus, which 16 specs use, but no use from earlier claims, which 5 golden specs have, and one spec has two tranches. So the seed covers only the scenarios whose cover the tables can hold, and lists the rest as skipped until the ledger arrives. `seeded-surgery-implant-03` (one tranche, no earlier use) can be seeded, and session 2's new specs must be too.
  - The end-to-end eval runs in process with the truth's cover and register entry as inputs. They're reference data, not something extraction produces.
  - A packet can also lack facts entirely: 22 of the 51 dev packets have no discharge summary, so their condition facts and stay rows aren't printed anywhere. Those packets fail the checklist and go to review, but that reason doesn't excuse a wrong payable (see the first item). Session 1 lists, per packet, which truth facts the packet prints, so none is scored against a value it never shows.
- [x] **The wording's lists are transcribed once and checked by hand** ([ADR 0018](../adr/0018-hand-checked-wording-lists.md)). Annexure A's five lists, Excl02's listed conditions and C.I.6's modern treatments go in one file beside the rule pack, with stable IDs (`list-ii/27`). The file is unpublished until Sai checks it against the wording, then pinned by SHA-256 like the pack; a correction after that is a new version. The week 5 classifier's request carries these IDs, so Sai's check has to finish before week 5's session 1 records anything. It isn't on any week 4 recording's path.
- [x] **Activities per file and per part** (ADR 0017). Prepare and classify run once per file and extract once per part, with each page's or range's result committed as it lands, so a retry resumes. A claim's files can hold 50 × 500 pages, and one activity per page would outgrow Temporal's history limit; per file, a claim's history stays at about a hundred activities whatever its page count. Submit separately refuses a packet over 300 pages in all, with a new `409` code, because of quota, not history: one 300-page claim already takes 60% of a day's 500 classifications, which recording also draws on. Model calls run on their own task queue, `claims-model`, with Temporal's per-queue rate limit and a concurrency cap.
- [x] **The checklist keeps session 6's required documents for the demo.** Admission advice, investigation reports, prescriptions and bank details get templates and are recognised and scored, but they aren't required yet. If they were, all 100 existing packets would become incomplete, the checklist metric would move for reasons that aren't errors, and every demo claim would route to review for that alone. The full list from the wording becomes required with asking for missing documents, as checklist v2.
- [x] **Twelve new packets, appended.** Two seeded scenarios per claim type, each with an admission advice, an investigation report, a prescription, bank details, a KYC form and one `other` page. The split rule alternates within each claim type, starting with the half the type has fewer of. With two new per type, one lands in each half, whatever the hashes, so the dev half gets six and sees every page type. Session 2 runs the append on a scratch copy and counts the dev half's packets per page type before writing `split.csv`. The first 100 entries stay pinned.
- [x] **The gate can't be bypassed by a worse report.** Today `TestEvalReplay` and CI read the expected misses from the latest report, so a fresh report that scores fewer bills with more misses passes `--check`. `evals/thresholds.yaml` therefore:
  - pins every denominator on the dev half (packets, pages, parts, checklist items, bills, lines and facts fields);
  - holds each metric to a floor;
  - allows zero cassette misses and zero silent errors for the worker's jobs (compare variants are exempt);
  - and CLAUDE.md's rule 9 gains thresholds: "Never lower a threshold or a pinned denominator to make a check pass; stop and report." Session 8's done-when includes a deliberately worse report that the gate rejects.
- [x] **Record each new job early, and in dependency order.** A downstream job's request carries upstream output, so a change upstream invalidates everything below it. The order is: the facts job (session 1); the new packets (session 2); then, once the normaliser freezes in session 4, the classifier (week 5, session 1, which may run any day after session 4). The normaliser's canonical output is pinned by a golden file so a change shows as a diff before any cassette misses. The classification prompt doesn't change this week: changing it re-records about 440 pages, most of a day's quota. See "Recording plan".
- [x] **One quota, one count.** Free-tier limits are per project, and every flash-lite job, prompt iteration and the demo's live run draws on the same 500 a day. Recommended: the dev tool's `record-*`, `smoke` and live eval tasks refuse to start while the app profile's worker is running, and the worker keeps its day count in the same git-ignored `out/llm-usage.json`, bind-mounted, so the host and the worker never count the same day separately.
- [x] **Tools and turns don't move existing hashes** ([ADR 0020](../adr/0020-line-classifier-first-then-the-agent-loop.md), built in week 5). `RequestSummary` encodes no field with `omitempty` today. The loop's tool declarations and earlier turns are added as new fields with `omitempty`, and `HashVersion` stays 1. Then the pinned request hash and all 433 committed cassettes still match, which a test proves before anything is recorded.
- [x] **No new Go dependency this week.** The web page's dependencies are listed in [ADR 0021](../adr/0021-web-app-built-in-a-pinned-node-container.md) (proposed) for approval before week 5's session 4. Everything builds and runs in a pinned Node image through `cmd/dev`, so Node is never installed on the host ([ADR 0007](../adr/0007-go-task-runner.md)).

## Recording plan

Every model job is on `gemini-3.5-flash-lite` (500 requests a day, 15 a minute and 250,000 input tokens a minute on the free tier, [ADR 0016](../adr/0016-gemini-free-tier-for-development.md)), so the day's 500 is shared. Record runs only for requests without a cassette, so any recording stopped by a limit, a 429 or a 503 resumes the next day where it stopped. The test half is never recorded.

| Job | When | Dev-half requests, first pass | Headroom for re-asks | Days at 500 a day |
| --- | --- | --- | --- | --- |
| `claim_facts` (new) | Week 4, session 1 (29 parts); session 2 (6 more) | 35 | up to 35 | under 1 |
| `page_classification`, new packets | Week 4, session 2 | about 96 (6 packets of about 16 pages) | failures rerun | under 1 |
| `line_items`, new packets | Week 4, session 2 | about 10 | up to 10 | under 1 |
| `line_classifier` (new, single call) | Week 5, session 1, any day after week 4's session 4 | 57 (one per claim) | up to 57 | under 1 |
| Agent loop (new) | Week 5, session 6 | about 285 (57 claims, about 5 turns each); at most 684 at 12 turns | none: a turn that fails ends the run | 1, at worst 2 |
| `line_items` compare on `gemini-4-hydrogen` | Any day, optional | 2 bills left | | 1, at 20 a day |
| Live prompt iteration, per new job | Before each recording | 20 to 40 | | same day |
| The demo's live run | Week 5, session 7 | about 20 per claim | | same day |

- **Week 4 in all:** about 150, or 230 with re-asks. That fits in one day; it falls in sessions 1 and 2.
- **Week 5 in all:** about 400, or 800 with re-asks: two days, with the loop on a day of its own.
- **If everything had to be re-recorded,** for example after a change to the classification prompt or the derivation version: about 440 classifications, 95 bills, 35 facts, 57 classifier calls and 285 turns, about 910 requests, which is two days at the limit.

Tokens: a classification or facts request is under 5,000 input tokens. A classifier request carries the rule pack's summary, the lists' IDs and a claim's lines, about 8,000 to 12,000 tokens. A loop turn resends the conversation, growing to about 20,000 to 30,000 tokens by turn six, so at 250,000 a minute the loop is held by tokens (about 8 to 12 turns a minute) before requests. The limiter must count a request's estimated tokens before sending it; week 5's session 6 checks that it does.

## How a packet moves

Steps 1 to 5 already run (week 3). Week 4 adds steps 6 to 9 to the workflow; week 5 adds 10 to 12.

1. **Create the claim** for a seeded member.
2. **Register** each file.
3. **Complete** each upload.
4. **Check** each file.
5. **Submit**, now refused above 300 pages (session 5).
6. **Prepare** (`validating`). One activity per accepted file splits it, reads each page's text and spans, and fingerprints it, committing `document_pages`.
7. **Classify and group.** One activity per file, on `claims-model`, classifies each page that has no stored result and commits each answer as an `extractions` row with its `model_calls` row. Then code groups pages into `document_parts`.
8. **Extract** (`extracting`). One activity per bill part runs line items and their checks, and one per discharge-summary part runs claim facts. Each commits `extractions` rows.
9. **Normalise** (`adjudicating`). Code turns the stored extractions and the register entry into draft engine facts: lines with IDs, dates, quantities, unit prices and amounts, segments, the discount and differential billing, with the code-side lookups beside them. It's a pure function of stored rows; week 5 stores its result as `line_items`. Only now is the packet checked against the checklist, because two of its conditions need extracted facts: surgery (a procedure copied by the facts job) and an implant billed (the normaliser's candidate, or an implant invoice among the parts). The missing document types are recorded as codes in an audit event. Week 4's workflow ends here, with the claim `adjudicating`.
10. **Classify lines** (week 5). The classifier, or later the loop, proposes each line's category, item-list match, treatment tie, clause IDs and confidence, plus the claim's listed condition and pre-existing judgment.
11. **Compute** (week 5). The engine runs on the validated classification and the member's cover.
12. **Route** (week 5). Code collects the reasons, writes the `review_tasks` row, and moves the claim to `in_review`.

## Data

| Change | When | Holds | Key rule |
| --- | --- | --- | --- |
| `document_pages` | Migration 000003, session 5 | Per page of an accepted file: page number, fingerprint, whether it has a text layer, its text and spans, and the page it repeats | Unique (file, page); insert only |
| `document_parts` | 000003 | A type and a page range within one file, from grouping | Ranges in one file don't overlap (an exclusion constraint); insert only |
| `extractions` | 000003 | One model answer per file and page or range: job, schema version, request hash, its `model_calls` row, the decoded output and each check's result | Unique (claim, job, request hash); insert only, so a re-ask or re-extraction adds a row |
| `hospitals` | 000003 | The register: registration number, name, differential billing | Unique registration; the app can only read it |
| `model_calls` (exists) | First writes, session 6 | One row per model request a step makes, with the response in the object store | A `started` row older than its attempt's timeout is taken over by the next attempt, with `attempts` raised under an optimistic check |
| `line_items`, `adjudications`, `adjustments`, `review_tasks` | Migration 000004, week 5 | The normalised lines, the engine's versioned results and the review task | Architecture.md's rules |

Page text and copied fields are document content. They live in Postgres and never in logs, traces, audit events or Temporal. The app role gets `SELECT` and `INSERT` on the new tables and no `UPDATE`, and `scripts/db-check.sh` changes in the same commit.

## Session 1: the claim-facts job, recorded

- [x] Before writing the schema, list for every packet which truth facts it prints: the diagnosis, the procedure, accident, onset, the stay, a pre-existing history and a listed condition. A truth fact that no page prints is reported as "not printed" and never scored. The report carries the counts.
- [x] `claim_facts.v1` ([ADR 0015](../adr/0015-model-copies-printed-values-code-converts.md)): every property required and nullable where a value can be missing, every value as printed.
  - The document's number, the patient's name and the hospital's registration number.
  - The admission, discharge, onset and surgery dates.
  - The diagnosis, the procedure and the treating doctor.
  - The accident answer, as printed.
  - The stay's rows, each a label as printed with its from and to dates.
  - The history paragraph, at most 500 characters.
  - The list for instruction-like text: at most three snippets of 200 characters.
- [x] The request sends the discharge-summary part's pages as one merged PDF, named like a line-items range ([ADR 0014](../adr/0014-record-and-replay-model-calls.md)), with no tools. Prompt `prompts/claim_facts/gemini/v1.md`, on `gemini-3.5-flash-lite` with thinking `minimal`, in models.yaml.
- [x] Code converts, with table tests:
  - Dates go through `ParseDate`.
  - The accident answer maps "Yes" and "No", in any case; anything else is flagged.
  - Stay labels map to segment kinds through a table (`Ward` to `room`, `ICU` to `icu`); an unknown label is flagged.
  - Text is NFC-normalised and capped, with the cut recorded.
- [x] Code checks:
  - Each copied string must appear in its page's text.
  - Each stay row's label and dates must sit on one text line.
  - The rows must tile admission to discharge, as the engine's segments do.
  - A schema failure gets one re-ask carrying the validation error.
- [x] The eval scores each field against what the truth's discharge summary prints, field by field, as n of N, for golden, seeded and all packets. (Registration and history were scored against the scenario spec at first, because the truth didn't record them; generator version 3 records them in session 2, and every field is now scored against the truth.)
- [x] Iterate on the prompt live with five dev packets, then record the dev half's 29 discharge summaries (`go run ./cmd/dev record-facts`).

Done when the replay of the facts job on the dev half has no misses, every printed field is scored as n of N in a fresh report written by a run of the eval, a fixture whose copied diagnosis isn't on its page fails grounding, a stay that leaves a day uncovered is flagged, and `go run ./cmd/dev check` passes.

Session 1 result, 30 November: 29 of 29 dev-half discharge summaries recorded on `gemini-3.5-flash-lite` (none re-asked): 347 of 347 printed fields exact, 0 invented, 0 silent errors, 420 of 420 copied strings grounded, and a replay with no facts misses. The first five read live scored 65 of 65, so the prompt didn't change. A smoke cassette covers the schema against Google's API. Where the plan didn't match the code:

- **The registration number and the history paragraph weren't in the truth.** `truth.json` recorded neither (the generator printed the header's `Regd. No.` and the history paragraph without keeping them), so the eval scored those two against the scenario spec the packet was drawn from, and the report labelled them "spec only". Sai chose to record them in generator version 3 (session 2, below): the discharge summary's truth now holds `hospital_registration` and a wrapped `history`, the two truth pins moved and no PDF did, and the report of 30 November (`0f31fa3`) scores every field against the truth with the same 347 of 347.
- **Grounding is per part, not per page.** The schema has no page for a value, so a copied string must appear in the text of any page of its part.

## Session 2: the generator, version 3: the missing page types and twelve packets

- [x] Templates for an admission advice, an investigation report, a prescription, bank details, a KYC form and one `other` page (a hospital's visitor information sheet). The rules are week 3's:
  - Everything is invented, and every page carries the footer.
  - The bank is a "Synthetic Test Bank", and account and branch codes use a `SYN-` format, never a real bank's design or code format.
  - The KYC form comes from the invented registry, in no government document's design or number format ([ADR 0006](../adr/0006-synthetic-data-only.md)).
  - Truth's `other_documents` records every value printed, and the generator's version becomes 3.
- [x] `datagen scenarios` writes twelve new seeded specs once, `-09` and `-10` of each claim type, each with all six new pages. Each must parse, render and adjudicate under the same rules as the first 48. Each also needs a cover the policy tables can hold (one tranche, no earlier use), so every new dev packet can be seeded and uploaded for the demo. Run the split's append on a scratch copy first, and count the dev half's packets per page type. Then append to `split.csv`.
- [x] The first 100 packets don't move. The generator's version isn't printed on any page, so their bytes, and so their cassettes, stay the same. The pinned SHA-256s of `golden-01-worked-example` and `seeded-surgery-implant-03` prove it.
- [x] Record the six new dev packets: their pages, bills and discharge summaries, about 110 requests. If the session runs long, the recording moves to the start of session 3; never the self-check or the split.

Done when:

- all 112 packets render byte-identically in two processes and pass the self-check and their engine test;
- the two pinned packet hashes and the split's first 100 entries are unchanged, and the twelve new entries are one dev and one test per claim type;
- a test requires every page type, `other` included, in at least one dev packet;
- the replay has no misses, and a fresh report says the dev half shows every page type, with the first 100 packets' numbers unchanged;
- and `go run ./cmd/dev check` passes.

Session 2 result, 30 November: generator version 3 records the registration number and the history paragraph in the truth (only the two pinned `truth.json` hashes moved; every PDF hash is the one version 2 gave), and the facts report scores every field against the truth. The six templates (admission advice, investigation report, prescription, bank details, KYC form, and a hospital's visitor information sheet as `other`) are in `internal/datagen/supporting.go`, with their own tests. `datagen scenarios` wrote `seeded-<type>-09` and `-10` for each claim type (112 packets in all); the split's twelve new entries are `-09` dev and `-10` test for medical, surgery-implant, cataract-day-care, icu-step-down and long-pharmacy, and `-10` dev and `-09` test for accident-ambulance. The dev half is 57 packets; its six new ones show every page type (the report's matrix has 6 `other` pages). Recorded on `gemini-3.5-flash-lite` within the day's free tier, nothing of the test half touched: 96 page classifications, 13 bills and 6 discharge summaries. The report `2026-11-30-ca166b15509a` scores 437 of 437 pages, 326 of 326 parts, 277 of 277 checklist items, 753 of 753 lines and 419 of 419 fields, all exact, so the first 51 packets' numbers are what report `0f31fa3` had. Where the plan didn't match the code, or a choice was mine:

- **Conditions repeat.** Each claim type has 8 conditions (cataract has 4), so `-09` and `-10` reuse conditions 1 and 2 of their type, with different people, dates, prices, hospitals and documents.
- **The new specs draw from their own random source** (seeded with the ID and `/v3`), and `seededSeq` numbers them 49 to 60, so the first 48 specs, which are never rewritten, would still be reproduced by the builder.
- **Counts in tests moved with the set** (57 dev and 55 test scenarios, 97 dev bills, 35 summaries, 112 packets, 60 seeded specs); no checked figure or expected value was changed.
- **Hydrogen's last 2 comparison bills** are still unrecorded, as at the end of week 3.

## Session 3: the wording's lists, transcribed

- [x] Transcribe these from the 25-page Go Digit wording the pack cites (SHA-256 `70ec4e51…a75b`) into `rulepacks/arogya-sanjeevani/godigit-2024-lists.yaml`, each entry with its list, number, name as printed and page:
  - Annexure A's Lists I to V in full;
  - Excl02's listed conditions, with their 24- or 36-month groups;
  - C.I.6's modern treatments.

  The file is parsed strictly and embedded by `rulepacks`.
- [x] The parser requires each list's numbers to run from 1 without a gap, so a skipped item fails. A test checks that the generator's short Annexure table agrees with the file, name and page, and that every listed line in the dev half's truth resolves to an entry.
- [x] Code lookups in `internal/policy`, deterministic and table-tested: an item's description against Annexure A, and a diagnosis or procedure against Excl02 and C.I.6. Each folds case, punctuation and spacing, and returns candidates with the rule that matched. They are tuned on the dev half only, and their hits and misses on the dev half's truth are printed by the test.
- [x] The file stays unpublished. Sai checks it against the wording, any time before week 5's session 1; then the SHA-256 is pinned in `rulepacks_test.go`, like the pack's. (Checked 30 November; pinned the same day.)

Done when every list parses with contiguous numbering, the cross-check with the generator's table passes, every listed line in the dev half's truth resolves, the lookup tests pass, and `go run ./cmd/dev check` passes.

Session 3 result, 30 November: all of it held except the fourth box, which was Sai's (see the last bullet). `godigit-2024-lists.yaml` has 211 entries: Annexure A List I 68 (pages 20 and 21), II 38 (21 and 22), III 23 (22), IV 18 (23, heading on 22), V 31 (23 and 24); Excl02's 24-month group 19 and 36-month group 2 (page 9, headings on 8 and 9); C.I.6's 12 (page 7). Each entry has its number, `name` and `note` as printed, and page. The file was copied from the 25-page wording, downloaded from the pack's URL and checked to have SHA-256 `70ec4e51…a75b`, with every page read as rendered. A throwaway test, not committed, checked all 211 entries against PDFium's page text (the entry's number, name and note in order on its cited page, with nothing between neighbours), and failed on a planted typo and a deleted row. It only catches slips against that text, so Sai's read is still the check, above all for the name and note split and the commented exceptions. Where the plan didn't match the code, or a choice was mine:

- **No scrambled item.** ADR 0018 and the generator's table say the text layer separates numbers from names in Lists III to V. PDFium's plain page text didn't: every item came with its number, and agreed with the render, so no entry carries a scramble comment.
- **`name` and `note`.** The generator's names leave out the bracketed note, so an entry has both, and `Printed()` is the line as printed. The split follows the type (upright is name, italic is note), and each odd entry commented in the file: `list-i/48` (no closing bracket), `list-iii/22` (the note starts mid-phrase, no brackets), `list-iii/23` and `list-iv/8` (upright notes), `list-iv/2` (a note with no brackets), `list-v/23` (AHD, where List V has no italics and the generator's table fixes the name), and the names that keep an upright bracket (`list-i/9`, `25`, `35`, `45`, `list-ii/1`, `35`, `list-iii/2`).
- **IDs.** Annexure A's are `list-i` to `list-v`, as a line's `item_list` has them; Excl02's are `listed-24-months` and `listed-36-months`, as `Condition.ListedGroup` has them; C.I.6's is `modern-treatment`, as the treatment kind has it. C.I.6 prints letters, so its entries carry `letter` and the parser checks it against the number.
- **`Paths()` leaves `*-lists.yaml` out.** The registry would otherwise parse the transcription as a pack, and `TestPublishedPacks` would ask for a pin. `ListsPaths()` and `ListsFor(uin)` read it instead.
- **Cross-check.** The generator's 27 items agree with the file on name and page, so neither `annexure.go` nor the published pack was touched.
- **The lookups** (`internal/policy`, no model call, no new dependency): `Annexure` by name or, with three or more significant words, by a note's explanation; `Excl02` by name, phrase, spaces-ignored phrase or one distinctive word; `ModernTreatment` by the same without the word rule, which on the dev half fired only on body parts. They return candidates with the rule and the words that matched and decide nothing. On the dev half (`go test ./evals/extraction -run TestDev -v` prints it): all 20 listed lines resolve and are found (19 by printed name, 1 by explanation); 9 of the 10 distinct listed claims are found, the miss being "Gall stones", which no word of the wording's "Calculi in ... Gall Bladder and Bile duct" shares; none of the 41 unlisted claims gets a candidate; no dev procedure is a modern treatment. "Road Ambulance Charges" comes back as AMBULANCE (`list-i/67`), whose note says it is payable, so a caller must read the note. The stop words and rules were chosen with the dev half in view; the test half's truth was never read.
- **Nothing recorded depends on the file**, as ADR 0018 requires.
- **The check and the pin, 30 November.** Sai's check passed on all 211 entries (text, numbering, pages, Excl02 groups, and the name and note split by font). One comment was wrong: `list-iii/23`'s said its upright note was the only one in Lists I to IV, but `list-iv/8`'s is upright too. The comment and the header changed, no entry did, and the file's SHA-256 `2a7183f2…62e4` is pinned in `publishedLists` in `rulepacks_test.go`. `TestPublishedLists` now fails on any change to the file and on any embedded transcription that isn't pinned. A correction from here is a new version in a new file.

## Session 4: normalisation

- [x] `extraction.Normalize`, a pure function, turns a claim's assembled bills, its claim facts and its register entry into draft engine facts:
  - Admission and discharge come from the claim facts, and are checked against the claim's own dates. With no discharge summary (22 dev packets), they come from the claim's own dates.
  - Segments come from the stay's rows. With no stay printed, one segment from admission to discharge is inferred only when every room or ICU line is of one kind, flagged `stay_inferred`. Otherwise the draft is flagged `no_stay`, and week 5's engine doesn't run on it.
  - Each line carries its date, quantity, unit price and amount, and a label in claim order: bills by file and first page, lines by page and printed order.
  - The bill discount comes from the totals, and differential billing from the register.
- [x] Code-side rules, each recorded beside the line with the rule that fired:
  - Definition 24: a line whose description names an intensivist or critical-care nursing, dated in an ICU segment, is `icu-charges`.
  - The Annexure A lookup's candidate.
  - A road-ambulance candidate, and its tie to the claim's treatment (ADR 0012) when the procedure matches cataract or a C.I.6 treatment.

  Category and tie are otherwise left for the classifier. A disagreement later is a routing reason.
- [x] Flags carried forward: an undated line in a stay with more than one segment, a stay that doesn't tile, extraction checks that failed, a page without a text layer, and a hospital missing from the register.
- [x] The canonical encoding of the draft (no maps, lines in label order) is pinned by a golden JSON file. The classifier's requests carry it, so a change shows as a diff here before any cassette misses.
- [x] The eval scores the draft against the truth's engine facts: every field the packet prints, except the categories and ties the classifier decides, plus the Definition 24 categories and the code-decided ties. Inferred segments are scored on their own line.
- [x] The checklist's context comes from the packet, not the truth. `ClaimContextOf(truth)` is replaced in the eval by the context derived above, so the eval and the workflow compute the same checklist. The checklist metric may move from 247/247, and a fresh report records it.

Done when:

- `TestNormalizeOnTruth` passes on every dev-half packet, from bills and facts copied from their truth (like `TestAssembleOnTruth`), on every field the packet prints;
- a packet with no discharge summary gets `stay_inferred` or `no_stay` by the rule above, in a table test;
- the replayed run gives the same draft;
- the intensivist and critical-care nursing lines in `seeded-icu-step-down-03` to `-07` come out `icu-charges`, and `golden-52`'s ambulance line is tied to its cataract;
- the golden JSON matches;
- and `go run ./cmd/dev check` passes.

Session 4 result, 30 November: all of it holds. `extraction.Normalize` (`internal/extraction/normalize.go`, rules in `normalize_rules.go`) is pure and takes the claim's own dates and amount, the extracted bills and facts, the register and the lookups. `TestNormalizeOnTruth` passes on all 57 dev packets from truth-copied bills and facts: 753 of 753 lines exact, 35 of 35 printed stays, 19 of 19 inferred stays, Definition 24 6 of 6 (`seeded-icu-step-down-03` to `-07` and `-09`), Annexure A 20 of 20, `golden-52`'s tie 1 of 1. The replayed run gives the same draft as the truth-copied one on every packet, a golden JSON pins seven drafts, and the report `2026-11-30-620787802d5b` records it all. Pages, parts, lines and facts are the numbers of the report before it. The checklist moved from 277/277 to 271/277: the six items are the OT notes the truth requires of `golden-32`, `-35`, `-43`, `-46`, `-47` and `-52`, which have a procedure in the truth but no discharge summary to copy it from, so the derived context doesn't require them. The implant requirement didn't move. Where the plan didn't match the code, or a choice was mine:

- **`golden-52` has no discharge summary,** so the plan's tie ("when the procedure matches cataract") had no procedure to follow, and it is the only dev packet that ties an ambulance line. With no copied procedure, a bill line that names cataract surgery stands in for the claim's treatment, with the eye the cataract lines name or the ambulance line's own, recorded as `bill-treatment` beside `claim-treatment`. A copied procedure that isn't a cataract wins over the bill. Only a cataract is read this way. The session stopped to ask, proposed this, and went ahead on Sai's word on 30 November.
- **No room or ICU line at all is `no_stay`,** not a guess from nothing (ADR 0019): `golden-15`, `-32` and `-52`. The other 19 packets with no discharge summary infer one room segment. `golden-16`'s truth has two room segments of one kind, so it infers one too, and its undated line carries no flag; the score merges same-kind neighbours.
- **The room and ICU recogniser and the implant words** (`bucketKind`, `implantWords`) were chosen with the dev half in view, as session 3's lookups were. The implant candidate isn't in the plan's list of rules, but ADR 0017's checklist needs it, and it feeds nothing but the checklist.
- **The claim's own dates and amount are inputs,** as the cover is, taken from the truth by the eval (`ClaimInputOf`). The register is the evaluated specs' hospitals, one registration number per scenario, and differential billing is `unknown` and flagged where no registration was copied.
- **The draft holds amounts,** which the engine needs. ADR 0020 says the classifier never sees one, so week 5's request builder projects them out and pins that projection itself.
- **The unlisted lines with an Annexure A candidate** are the 6 road-ambulance lines, whose candidate AMBULANCE (`list-i/67`) says it is payable, as session 3 found.
- **The checklist is scored over every type either side requires,** so a requirement the packet doesn't derive is a miss, and it is scored after normalisation rather than with classification.

## Session 5: migration 000003, the seed and `datagen upload`

- [x] Migration 000003: `document_pages`, `document_parts`, `extractions` and `hospitals` (see Data), with grants and `scripts/db-check.sh` in the same commit.
- [x] Submit refuses a packet over 300 pages in all, under the claim's lock, with `409 too_many_pages`. The contract changes first, then `go run ./cmd/dev gen`.
- [x] `datagen seed` writes `db/seed/scenarios.sql` once: the policy, policy period, member and hospital for each dev-half scenario whose cover the tables can hold. The file lists the skipped ones and why. IDs derive from the scenario's ID, so a second seed changes nothing. `dev seed` loads it after `dev.sql`.
- [x] `datagen upload <scenario>` creates the claim through the API, with an idempotency key derived from the scenario and the dates and amount its claim form prints. It then registers, `PUT`s and completes each file, submits, and prints the claim's ID. It's a client of the public API only.

Done when:

- `migrate` applies 000003 and a second run changes nothing;
- `db-check` passes with the new tables' grants and its new checks;
- `seed` is safe to re-run;
- an acceptance test in CI's Database job uploads `seeded-surgery-implant-03` through `datagen upload`'s code and sees every file accepted and the claim submitted;
- a 301-page packet is refused;
- and `go run ./cmd/dev check` passes.

Session 5 result, 30 November: most of it holds, and two of the done-when lines don't yet. What was checked:

- `migrate` applies 000003 and a second run says "no change". `db-check` passes 67 of 67 (it was 35): the four tables' grants, and 32 new checks, each a rolled-back statement that must succeed or fail with an exact SQLSTATE. `seed` loaded twice leaves 57 policies, periods and members and 56 hospitals both times. ShellCheck is clean on the script.
- `TestSubmitPageLimit` passes against Postgres (300 pages submit in one file or two; 301 in one, two or three files is a 409 `too_many_pages`, with the claim still a draft and no `submitted` signal queued) and `TestA301PagePacketIsRefused` passes with a real 301-page PDF through the worker's check.
- `datagen seed` wrote `db/seed/scenarios.sql`: 56 of the 57 dev scenarios, with their 56 hospitals. `evals/extraction`'s drift test regenerates it from the committed specs and split and fails on any difference. `go run ./cmd/dev eval-extraction --check` still reproduces `620787802d5b`, after the approved deletion of the superseded report `3123994dd163`, which the latest-report choice (by `started_at`) never picked.

What does not hold yet:

- **The upload acceptance test passed.** `TestUploadClientSubmitsASeededPacket` uploads `seeded-surgery-implant-03`, expects 8 accepted files and a submitted claim, and a second upload to find the same claim and send nothing. It first ran in CI on PR #37 (Database job, `TEST_S3_REQUIRED` set, so a skip would have failed it), and it passed again locally on 1 December 2026.
- **`go run ./cmd/dev check` passed locally on 1 December 2026** (Docker Desktop restarted, stack up, so the database, Temporal and S3 tests ran), and every check on PR #37 was green.

Where the plan didn't match the data, or a choice was mine:

- **`golden-07-cover-exceeded` is skipped:** earlier claims used ₹4,00,000 this year, which the tables can't hold. It is the only one of the 57 dev scenarios.
- **`members.member_code` takes capitals and digits only,** so a printed member ID `SYN-M-600011` is seeded as `SYNM600011`. Relaxing the column would be an edit to 000001's design, so the file's header states the rule instead. Week 5's check of the claim form's member ID against the claim's member must apply the same rule.
- **21 members have a date of birth the packet doesn't print** (the golden packets), so it is the date as many years before the admission as the printed age, marked in the file. A seed row for the scenario whose cover starts before that date would be skipped; none is.
- **A `too_many_pages` claim stays stuck as a draft:** accepted files can't be removed, and the contract has no way to withdraw one. The plan only asked for the refusal; a way out belongs with asking for missing documents.
- **Page, part and extraction rows are tied to their claim's own files and model calls** by composite foreign keys, which needed two new unique keys on `documents` and `model_calls` (`(id, claim_id)`). A repeated page's reference to its earlier page is a foreign key, so files must be prepared in claim order, as `documents.Repeats` already assumes.

## Session 6: the workflow, part 1: prepare, classify and group

- [x] After the submission and every check, the workflow moves the claim to `validating`, with an audit event, and runs `PrepareFile` for each accepted file on `claims`. It commits `document_pages` from `documents.Prepare`, and a file already prepared returns at once.
- [x] `ClassifyFile` runs once per file on `claims-model`. It heartbeats, classifies each page with no stored answer through the same function the eval calls, and commits each answer and its `model_calls` row as it lands.
  - A `started` call older than the attempt's timeout is taken over, as in Data.
  - A 429 or 503 is retried with backoff up to a 5-minute interval, for about an hour. After that the claim is `failed`, with an error log for an operator.
- [x] `GroupClaim` writes `document_parts`. Re-running it writes nothing new. The checklist waits for session 7, after normalisation.
- [x] The worker runs a second worker on `claims-model`, with a concurrency cap and Temporal's per-queue activity rate held under 15 a minute. The limiter's day count is bind-mounted from `out/`. The model client is built only in `live` mode, as now.
- [x] The dev tool's `record-*`, `smoke` and live eval tasks refuse to start while the app profile's worker container is running, naming it (see "One quota, one count").
- [x] `ClaimWorkflow` changes, so dev workflows started on the old code are terminated (`go run ./cmd/dev reset` clears them). Versioning waits (see the postponed list).

Done when:

- a Temporal test-suite test covers the order of the activities and a redelivered signal;
- in CI's Database job, an acceptance test drives one dev packet through Postgres, SeaweedFS and Temporal, with activities the test builds on a replay client, and sees the eval's page types and parts stored;
- that test also kills `ClassifyFile` between a call and its commit, and the retry makes no second provider call (the replay client counts calls);
- every classification request hash equals the eval's for that packet;
- and `go run ./cmd/dev check` passes.

Session 6 result, 1 December: all of it holds locally, and `go run ./cmd/dev check` passed (see the last bullet for one test that is sensitive to load). The acceptance test's own place is CI's Database job, with `TEST_S3_REQUIRED` set, which this note was written before. No live model call was made. What was checked:

- **The workflow.** After the submission and every check, `ClaimWorkflow` runs `BeginValidation` (the claim moves to `validating`, with a `claim.status_changed` audit event), `AcceptedFiles` (IDs in claim order), `PrepareFile` for each file one at a time, `ClassifyFile` for every file together on the model queue, and `GroupClaim`. A step that gives up runs `FailClaim`, which moves the claim to `failed` with a reason code in the audit event and logs it for an operator, and the workflow ends with the error. The workflow's unit tests cover the order, a redelivered `submitted` signal (the steps run once), the model queue's name, and four ways to fail (the day's limit, a stall, an error no retry fixes, retries that run out) plus preparation running out of retries.
- **The acceptance test,** `TestThePipelineReadsAPacketAsTheEvalDoes` (`internal/api/pipeline_stack_test.go`), passes against Postgres, SeaweedFS and Temporal. It uploads `seeded-surgery-implant-03` (8 files, 11 pages) through the public API with a new principal, and the worker's own activities run on a replay client over the eval's committed cassettes. It kills `ClassifyFile` once, after the second response is stored and before its answer is committed. It then sees the eval's own result for the packet (`ClassifyPacket` on the same cassettes): all 11 pages stored with the eval's fingerprint, text layer and repeat; the same 11 request hashes; the same page types; the same parts, in the same order; one model call for each page, none repeated, each with `attempts` 1; and the claim `validating` with one audit event, `submitted>validating`. Breaking the reuse of a stored response makes it, and the pipeline's crash test, fail.
- **The steps' own tests** (`internal/pipeline`, 11, on Postgres with PDFium, an in-memory object store and a fake model) cover repeats and idempotent preparation, a crash after the response, a rate limit waited out (2 s, then 4 s), a stall that gives up after its budget and resumes when the provider returns, the day's limit failing at once, an answer that doesn't decode, and refusals. The claims store's methods have 5 tests (`internal/claims/pipeline_test.go`), and the dev tool's refusal has one.
- **The eval is unchanged.** `go run ./cmd/dev eval-extraction --check` reproduces `2026-11-30-620787802d5b`. The eval's `ClassifyPacket` and the activity now share `DecodeClassification` and `FailedClassification` (`internal/extraction/classify.go`), split out of `Classify`.
- **The worker container** builds, starts, polls `claims` and `claims-model`, and its non-root user can write and rename in the mounted `out/`. It made no model call: no claim was waiting, and `out/llm-usage.json`, which the limiter writes at every request, was last written on 30 November. The workflow and dev-tool tests also pass with `-race` on Linux, in the lint image.

Where the plan didn't match the code, or a choice was mine:

- **No migration.** `claims_app` can't update `model_calls.started_at`, so a takeover keeps the first attempt's time and a call counts as stale after the per-call timeout (5 minutes) plus a minute. A second takeover of a call that is still running can pay twice, which `attempts` records, as ADR 0017 accepts. Migration 000004 stays week 5's.
- **The response is made durable before the answer, not with it.** The plan says each answer and its `model_calls` row commit as they land. A crash between a call and a joint commit would leave nothing, so the response object is written first, then the row is marked `succeeded`, then the answer's `extractions` row is committed. A retry that finds the succeeded row reads the stored response and asks nothing. A test-only hook, `Classifier.AfterResponse`, marks that point.
- **A stop or a schema failure is an answer.** The table's constraints don't allow a `failed` row with a response, and a retry would only buy another bad answer. So the row is `succeeded`, the extraction has an empty output and `checks` of `{"decoded": false, "reason": "schema" or "stopped"}`, and grouping reads the page as `other`, as the eval does. Nothing of the model's text goes into `checks`, an error or Temporal.
- **Retries.** `ClassifyFile` waits out a 429, a 503, another attempt's call in flight and its own call timeout inside the activity: 2 seconds, doubling to 5 minutes, until an hour passes with no page finishing (`pipeline.ErrStalled`). A Temporal `ScheduleToClose` of an hour would cut off a long file that is going well. Temporal's own retries (20 tries) are for a worker that died, found by its missing heartbeats; they cover every other step too. A cassette miss, an unsupported request and a file that isn't prepared or accepted are not retried.
- **The day's limit fails the claim at once,** with reason `daily_limit`, since waiting an hour can't reset it. Stalled, permanent and retries-exhausted are the other reason codes.
- **The model queue is the workflow's own queue plus `-model`,** not a literal, so a test's workflow uses a queue of its own and a running `dev app` worker never picks it up. In production it is `claims-model`.
- **`TaskQueueActivitiesPerSecond` (0.2) counts activity starts, not model calls.** The limiter, with its day count in `out/llm-usage.json`, is what holds calls under 15 a minute. The model worker runs two activities at a time.
- **A worker with no key still serves the claims queue.** It logs a warning and doesn't poll the model queue, so a claim waits at classification, with no timeout, until a worker with a key runs. `compose.yaml` passes `GEMINI_API_KEY` from `.env` and mounts `./out` as a directory, because the limiter renames a temporary file over its usage file.
- **What names a page.** `PageID.File` is the document's ID, which no request or hash covers. The request names the page by the file's `pdf_sha256`, which equals the upload's SHA-256 for a PDF. For a photo it names the PDF made from it; no photo has a cassette yet, so that stays open.
- **Claim order is registration order** (`created_at`, then ID), which the acceptance test shows equals the packet's file order, since the parts and repeats match the eval's.
- **Stored page text is made fit for Postgres:** NUL bytes dropped, invalid UTF-8 replaced and 1 MiB at most. The synthetic packets are unchanged by it (the test compares fingerprints, not text).
- **One audit action, `claim.status_changed`,** with `from`, `to` and, for a failure, `reason`, rather than one action per status.
- **A failed claim stays failed.** Nothing re-drives it yet. I didn't run `dev reset`: a dev claim whose workflow started before this change should be abandoned, as the plan says.
- **Two existing tests registered the workflow without the new steps** (`checks_stack_test.go` with only its checker, and the relay's `temporal_test.go` with no checker at all). They now register no-op steps, so the workflow can end after the submission as they expect.
- **`TestCompleteAndSubmitNeverBothCommit` is sensitive to load.** It staggers `submit` by up to 19 ms against `complete`'s object-store read, and fails its own guard ("only one order happened") when `complete` never wins. It failed in two full runs at the default package parallelism (both times with `submit first: 100`), passed alone (26 to 38 `complete first`), passed in the whole `internal/api` package, passed in `go test -p 2 ./...`, and passed in the final `dev check`. I think the load of the other packages slows `complete`'s object-store read past the stagger, but I didn't measure it, and I didn't change the test. This machine has 8 GB and was short of free memory during these runs.

## Session 7: the workflow, part 2: extract and normalise

- [x] The workflow moves the claim to `extracting` and runs `ExtractBill` for each hospital or pharmacy bill part and `ExtractFacts` for each discharge-summary part, on `claims-model`. Each commits `extractions` rows with every check's result, through the same functions the eval calls.
- [x] Then the claim moves to `adjudicating`. `NormalizeClaim` reads the stored rows and the register and returns only a count and the flag codes; the draft itself is recomputed from stored rows wherever it's needed. Then `CheckPacket` runs the checklist with the derived context (session 4) and records the missing types as codes in an audit event (`packet.checked`). Week 4's workflow ends here.
- [x] Failure paths are recorded, never hidden:
  - a bill whose totals fail twice is flagged `totals_mismatch`;
  - a part with no text layer is flagged `ungrounded`;
  - a schema failure after its re-ask marks that part's step failed with the reason, and the claim goes on, carrying it to week 5's routing (architecture.md: a second failure goes to review). Only infrastructure retries that run out make a claim `failed`.

Done when an acceptance test on `seeded-surgery-implant-03`, which holds every week 3 document type:

- sees every request hash the activities made equal the eval's for that packet;
- sees the stored extractions decode equal to the eval's results;
- sees the normalised draft and the checklist's result equal the eval's for that packet;
- sees the claim end `adjudicating` with an audit event for each status;

and `go run ./cmd/dev check` passes.

Session 7 result, 1 December: the acceptance test holds, and so do the three follow-ups from session 6. No live model call was made: everything ran on the committed cassettes. What was checked:

- **The workflow.** After `GroupClaim`, `ClaimWorkflow` runs `BeginExtraction`, `ExtractionParts`, then `ExtractBill` or `ExtractFacts` for every part together on the model queue, `BeginAdjudication`, `NormalizeClaim` and `CheckPacket`, and ends. A step that gives up fails the claim with a reason code, as in session 6, and nothing after it runs. The workflow's unit tests cover the whole order, the queue each step runs on, and four ways extraction fails.
- **The acceptance test,** `TestThePipelineReadsAPacketAsTheEvalDoes`, now takes `seeded-surgery-implant-03` (8 files, 11 pages, 2 bills and 1 discharge summary) to `adjudicating` through the public API, Postgres, SeaweedFS and Temporal. It kills `ClassifyFile` once and `ExtractBill` or `ExtractFacts` once, each after a stored response and before its commit. It sees:
  - every request hash the activities made equal the eval's (11 classifications, 2 line-item requests and 1 facts request), asked once each, with no call taken over (`attempts` 1 on all 14 `model_calls`);
  - every stored extraction row equal to the eval's attempt: its hash, kind, pages and outcome, its answer decoded into the job's own type (equal to the committed cassette's output decoded the same way, for all 3 requests that decoded), and, on the rows that built a result, its stored checks (equal to the eval's checks for that bill or summary). With the stored output blanked and the stored checks dropped, the test fails on all three parts and doesn't hang;
  - the draft recomputed from the stored rows (not the activity's result) equal, byte for byte as JSON, to `NormalizePacket`'s for the same cassettes, with files mapped from IDs to names, the checklist's context equal, and the one `packet.checked` event saying `kyc` is missing (the claim is over ₹1 lakh), as the eval's checklist does;
  - three `claim.status_changed` events, `submitted>validating`, `validating>extracting` and `extracting>adjudicating`.
- **The steps' own tests** (`internal/pipeline/extract_test.go`, 6, on Postgres with PDFium, an in-memory object store and a fake model) cover a request asked once however often the step runs, a crash after a response, a part that fails its schema after the re-ask (two rows, one `extraction.failed` event, the claim goes on, the draft flags `part_not_extracted`), a draft that never asks for a part nothing stored, the checklist event written once, and the status moves.
- **The eval is unchanged.** `ExtractBill` and `ExtractFacts` take a `Caller` interface instead of `*llm.Client`; `dev eval-extraction --check` still reproduces `2026-11-30-620787802d5b`.
- **The race detector** is clean on `internal/workflow` (which now has package variables the heartbeat test writes), `internal/claims` and `internal/extraction`, run on Linux in the lint image, since this machine has no C compiler. The pipeline's own tests need the database and run without `-race` here; CI runs them with it.
- **`go run ./cmd/dev check` passes** (vet, lint with no issues, the API lint and every test, 1 December). A first full run, with the machine saturated, failed two tests that depend on timing or on another package's writes, and this change touches neither: `TestPDFiumDeadline` (a PDF it expects to parse in about a second took 13.8) and the relay's `TestDeliveryContinuesTheTraceThatQueuedTheMessage` (a serialisation failure, SQLSTATE 40001, because its helper hides the shared outbox's whole backlog in a repeatable-read transaction while another package updated a row). Both passed in `dev test -p 2 ./...` and in the next full `dev check`. They are not fixed here.

Follow-ups from session 6:

- **Heartbeats during a stall.** `ClassifyFile` already heartbeated: its wrapper sends them from a goroutine of its own, apart from the wait, and the SDK sends at most one in 60 seconds against the 2-minute timeout. Nothing needed fixing, but nothing proved it either. The test environment measures a heartbeat timeout in wall time, not its mock clock, so a test can't skip the 2 minutes. The interval and timeout are now variables a test shortens, and two tests stall a classification for four times the timeout: with heartbeats it runs once and succeeds; with the interval too long to fire (the negative control) it fails with a heartbeat timeout. `ExtractBill` and `ExtractFacts` run in the same wrapper.
- **The worker without a key** already logs one warning that the model queue isn't polled and claims wait at classification (`cmd/worker/main.go`), so nothing changed.
- **`TestCompleteAndSubmitNeverBothCommit`** no longer hopes for both orders. Each run holds the claim's row in a transaction of its own, queues one request behind it, waits until Postgres reports it blocked (`pg_blocking_pids`), queues the other, and lets go; Postgres wakes row-lock waiters in queue order. 20 runs for each order assert the status codes that order gives and the database invariant, and a run that gets the other order fails. It no longer depends on load.

Where the plan didn't match the code, or a choice was mine:

- **`ungrounded` is the facts check's flag.** A discharge summary's copied string that isn't in its page's text is flagged `ungrounded` (`FlagUngrounded`). A bill page with no text layer is flagged `page_without_text_layer` on the draft and its lines' groundedness checks come out not checked, so I left the names as they are; renaming would move the normalisation golden and the eval report.
- **One row per request, committed when the part finishes.** `extractions` has a model call for each row, so a part is a row for each attempt (the first request, a re-ask, a split range, a re-extraction), each with its outcome and, on the rows that built the result, the whole extraction's checks (`used` and `assembled`). They are committed together at the end of the part, with the failure's audit event, under the claim's lock. A crash before that leaves the responses stored and no rows, and the retry replays them for free.
- **The draft is a replay, not a deserialisation.** `ExtractedBill` and `ExtractedFacts` carry dates tagged `json:"-"`, so a stored copy would lose them. `Pipeline.Draft` runs `jobs.ExtractBill` and `jobs.ExtractFacts` again over a caller that serves only responses already stored and never asks a provider (a miss is `ErrNotStored`). It gives the eval's draft because the function is the same. `NormalizeClaim` and `CheckPacket` each recompute it, which reads each file's PDF and splits it again to rebuild the requests; that is fine for 8 files and is listed in the open items.
- **A part that fails is left out, not an error.** A part that fails its schema after the re-ask, or whose single page runs out of output, is recorded (rows and an `extraction.failed` event with a reason code: `schema`, `stopped`, `max_tokens` or `unsupported`) and its step succeeds. The draft leaves it out and flags `part_not_extracted`, as the eval does with a failed bill. A bill whose totals fail twice keeps its lines, flagged `totals_mismatch`. Only an infrastructure error that runs out of retries fails the claim.
- **Inputs the plan left to me.** The claim's dates and amount come from its row (equal to the truth's for this packet, which the draft's equality shows); the register is the whole `hospitals` table, since `Normalize` matches registrations without regard to case or spacing; the wording's lookups come from the claim's policy UIN.
- **One client, one limiter.** The worker builds one live client and gives it to both the classifier and the extractor, so the free tier's 15 requests a minute are counted once.
- **Audit.** Two new actions, `extraction.failed` (file, pages, job, reason code) and `packet.checked` (the missing types as codes and their count). Both are written once: under the claim's lock, after a look for an event already there, since the chain is append-only. No migration; `db-check` is unchanged.
- **No test-half packet, no `--release`.** Nothing here touches the test half.

## Session 8: row grounding and M2's baseline

- [x] Row grounding: each line's amount and unit price must sit on the same text line as its description, read from PDFium's spans. Each line records the result. A line that's grounded on its page but not on its row is flagged, and the silent-error count tightens to match.
- [x] `evals/thresholds.yaml` holds, for the dev half:
  - each metric's floor, with tolerances set from this session's report;
  - each denominator, pinned;
  - zero cassette misses for the worker's jobs;
  - zero silent errors.

  `--check`, `TestEvalReplay` and CI's Extraction eval job fail below a floor, on a denominator that changes, or on any miss, as well as on a difference from the latest report.
- [x] CLAUDE.md's rule 9 gains thresholds, in the words under Decide first.
- [x] The baseline report, from a run on a clean tree, and M2's gate from a fresh clone: `dev check`, `dev golden` and `dev eval-extraction --check`.

Done when:

- a unit test with two amounts swapped on one page fails row grounding;
- a deliberately worse report, a fixture with one bill dropped and one more miss, is rejected by the gate;
- the baseline report is committed with `thresholds.yaml`, and CI reproduces it;
- and `go run ./cmd/dev check` passes from a fresh clone.

Session 8 result, 1 December:

- **Which bill is `B1` (settled, from the open items).** `Normalize` ordered bills and discharge summaries by `Part.File`, a string: the file's name in the eval and its UUIDv7 in the workflow, so the two could disagree on which bill is `B1` and the label (`B1-L007`) reaches week 5's classifier requests. `NormalizeInput` now has `Files`, the claim's files as parts name them, in claim order; bills and summaries sort by their file's place in it, then by first page. The eval fills it from the packet's files in the order the generator wrote them (`Packet.FileNames`), and the workflow from `AcceptedDocuments`, which is the order registered (`created_at`, then `id`). A caller that leaves a file out gets it after the listed ones, by name. `TestNormalizeClaimOrder` has the same two bills named by names and by UUIDs, each sorting with and against the claim's order, handed over in the opposite order to it: the labels follow `Files` every time. The normalisation golden and the report didn't move.
- **The relay and SQLSTATE 40001 (checked, no change).** `DeliverNext` opens its transaction with `Begin` and no options, so it runs at the role's default isolation, which is `read committed` for `claims_app` (`SHOW default_transaction_isolation`; no migration, role or compose setting changes it). Postgres raises 40001 only at `repeatable read` and above, so the production path can't produce it. The only `RepeatableRead` in the repo is the relay test helper `isolated` (`internal/relay/relay_test.go`), whose snapshot is what saw the shared outbox's row change under it in session 7's saturated run. Were any error to come out of `DeliverNext` (a 40001, a deadlock, a lost connection), `Run` logs it and looks again after `idle`, and the message stays due with its `attempts` untouched, because the error comes before any outcome is recorded. So the relay already retries, on a fixed interval, and I left the code and the tests' timing alone. The flaky test's cause is its helper's isolation level, not the relay.
- **Row grounding.** `Assemble` groups each page's PDFium spans into text rows (`pageRows`: spans sorted by vertical position, a span joins a row when half its height lies within the row's extent, cells read left to right) and records `amount_on_row` and `unit_price_on_row` for every line: pass when some row holds the line's description and, outside the description's own text, a number equal to the value; fail otherwise; not checked when the value isn't printed or the page has no text layer or no spans. A description's digits (`Paracetamol 650 mg`) can't stand in for a 650.00 amount. A failed check flags the line in the draft as `check_amount_on_row` through the existing `check_<name>` flag, so a line grounded on its page but not on its row is flagged with no new plumbing. The eval adds `amounts_on_row`, `unit_prices_on_row` and `amounts_grounded_on_the_page_not_on_the_row`, and a wrong amount counts as a silent error only if it passed page grounding, row grounding and the gross check. On the dev half every amount and every unit price is on its row (753 of 753 each), nothing else moved, and the requests, cassettes and normalisation golden are untouched, since `Assemble` runs after the model. `TestRowGroundingSwappedAmounts` swaps two amounts on one page: both pass page grounding, both fail row grounding, and both draft lines are flagged. Row grounding finds a row by its description as copied, so a description a bill wraps over two printed lines fails and is flagged, which is the careful way to be wrong; the generated bills keep a line on one row.
- **Thresholds (new tool).** `go run ./cmd/evalrunner thresholds` reads the latest dev report, refuses one that ran on a dirty tree, and writes `evals/thresholds.yaml`: every denominator and count scored is **pinned** (a ratio's `of`, packets, pages, bills, summaries), every score's numerator is a **floor**, the counts that mean something went wrong (silent errors, failed answers, bills or summaries not found, schema failures, the lookups' stray candidates, row-only failures, invented values) are **ceilings**, and `max_worker_job_misses` is 0 (a compare variant's misses don't count). There is no slack: the replay is deterministic, so a score reproduces or the recording changed. Keys are the report's own JSON paths. The writer refuses, with no flag to override, anything that lowers a floor, raises a ceiling, changes a pinned value or drops a threshold, and prints why. `dev eval-extraction --check` (CI's gate) now also fails when the replay falls below the file, and when the file isn't what the latest report makes (so it can neither lag an improved report nor be edited down), and a missing file is a failure. `TestEvalReplay` holds the same, and `TestAWorseLatestReportIsRejected` builds the report a lazy fix would commit, the latest one with a bill dropped and one more miss for a worker job: it reproduces itself, so the old comparison with the latest report passes it, and the thresholds reject it (the bills count, the recall denominator and the miss), and the writer won't regenerate the file from it.
- **The baseline.** Run on a clean tree at `bd4b5c9` with `go run ./cmd/evalrunner extraction` (replay, no key): report `2026-12-01-bd4b5c99a3be`. Pages 437/437, parts 326/326, checklist **271/277**, bills 97 with 753/753 lines found and their amounts, unit prices, quantities and dates exact, 97/97 adding up, facts fields 419/419, no invented value and no silent error. The thresholds came from `go run ./cmd/evalrunner thresholds`: 188 pinned, 166 floors, 114 ceilings, 0 worker-job misses. The checklist's floor is 271 on a denominator of 277, so its known gap (the OT notes of six golden packets whose procedure no page prints, from session 4) is in the floor, not rounded up. The report's two misses are `gemini-4-hydrogen`'s, the compare variant. The replay and the thresholds reproduce on Linux (run in the lint image), not only on Windows.
- **The checks.** `go run ./cmd/dev check` on 1 December: vet, golangci-lint (0 issues) and the API lint pass. Its default-parallelism test run failed to link seven test binaries (`internal/api`, `audit`, `claims`, `datagen`, `documents`, `workflow` and `rulepacks`) with "The paging file is too small" and `out of memory` from the Go linker on this 8 GB machine, a resource failure with no test run, as the load-flake note in memory warned; every package that linked passed. `go run ./cmd/dev test -p 2 ./...` then passed in full, with the database, Temporal and SeaweedFS tests, including both acceptance tests. The race detector isn't available here, so CI is the first run with `-race`.

## Open items

Found this week and left open on purpose, each to be settled before the thing it affects.

- **Photo naming.** A request names a page by its file's `pdf_sha256`, which for a PDF upload is the upload's SHA-256. For a photo it is the SHA-256 of the one-page PDF made from it, whose bytes aren't the upload's, so the name depends on how that PDF is built. No photo has a cassette, so nothing depends on it yet. Before the first photo is recorded, either the PDF's derivation must be deterministic and versioned, or the request must name the upload's SHA-256 with a derivation version (ADR 0014). Raised in session 6, left open in session 7.
- **Recomputing the draft.** `NormalizeClaim` and `CheckPacket` each replay every bill and summary, which reads the file from the object store and splits it again to rebuild each request. Measure it on a packet near the 300-page cap before week 5 stores the draft's lines (migration 000004), which would end the replay.

## Not this week

- **Week 5, sketched below:** the line classifier, the engine, routing, migration 000004, `GET /v1/claims/{id}/adjudication`, the page, the end-to-end eval, the loop and the demo.
- **After the demo:** the postponed list above, in its order.
- No real documents, ever ([ADR 0006](../adr/0006-synthetic-data-only.md)), and no model call or metric on the test half without `--release`.

## Done by the end of week 4

- [x] A packet uploaded with `datagen upload` is prepared, classified, grouped, extracted and normalised by its claim's workflow. Every result is in Postgres and every status change is in its audit chain, and the claim ends `adjudicating`.
- [x] The facts job is recorded on the dev half and scored field by field against what each packet prints.
- [x] 112 packets render, and the dev half shows every page type.
- [x] The wording's lists are transcribed, and Sai checked them (30 November).
- [x] M2's baseline for clean packets is in `evals/thresholds.yaml`, CI gates on it, and `go run ./cmd/dev check` passes.

## Week 5, sketched: demo, part 2

1. **The line classifier, recorded.** One call per claim on `gemini-3.5-flash-lite`, the single-call baseline architecture.md requires. It takes the draft facts (descriptions as untrusted, capped data, no amounts or payable) and returns:
   - each line's category, its Annexure A ID or none, its treatment tie, its clause IDs and its confidence;
   - the claim's listed condition, its pre-existing judgment and the accident tie.

   Code rejects an unknown clause or item ID, with one re-ask. It records a disagreement with the code-side lookups. About 57 requests. Needs Sai's check of the lists first.
2. **The engine and routing.** Migration 000004.
   - `rules.Adjudicate` runs on the classified facts and the member's cover.
   - Code collects the reasons: proposed denial, engine flags, failed checks, row or page grounding, a lookup disagreement, confidence below a threshold set on the dev half, instruction-like text from the model or the scan, an incomplete packet, a condition judgment, a step limit, and an amount over a set value.
   - The end-to-end eval in process: payable exact match, silent errors and the share routed, on the dev half.
   - A fixture page with planted instruction text proves that route.
3. **The workflow, part 3.** The classify, adjudicate and route activities; `in_review` with a `review_tasks` row; `GET /v1/claims/{id}/adjudication`.
4. **The page.** First, prove a browser's presigned `PUT` against SeaweedFS (CORS), and the API through the Vite server's proxy. Then: create a claim, upload, submit, and poll for the status and the proposed adjudication with its reasons. It's built and served in a pinned Node container (ADR 0021), with dependencies approved first.
5. **Tools and turns in `internal/llm`** and the Gemini adapter, with function calling and the hash rule of ADR 0020. A pinned-hash test proves the old cassettes still match.
6. **The agent loop, recorded.** Tools: `get_claim_facts`, `lookup_item_list`, `check_waiting_period`, `flag_for_review` and `submit_adjudication`. Each turn is an activity and the conversation is in Postgres. About 285 requests on a day of its own, compared with the single call in the end-to-end report.
7. **The demo.** From a fresh clone: `dev up`, `seed`, `app` and `web`, then a live run on a complete new dev packet, recorded.

If week 5 runs long, cut in this order: the loop (sessions 5 and 6; the demo runs on the single call, which architecture.md keeps as the baseline anyway), then the page's polish (it stays a form and a status line). Never the end-to-end eval, routing or the thresholds.

## Review notes, 29 November

A review of the draft against the repo, the ADRs and the free tier's limits changed these points.

| Change | Where | Why |
| --- | --- | --- |
| Requests name content, never database rows; session 7 compares the workflow's hashes with the eval's | Decide first; session 7; ADR 0017 | UUIDv7 IDs or row order in a request would make every workflow request miss the committed cassettes, and a retry pay again |
| Prepare and classify run per file, and extract per part, with results committed as they land; submit refuses over 300 pages | Decide first; sessions 5 and 6 | 50 files of 500 pages as per-page activities outgrow Temporal's history limit |
| A stale `started` model call is taken over under an optimistic check | Data; session 6 | A timed-out attempt can still be running when the retry starts, and the unique key alone would block the retry forever |
| Listed conditions and pre-existing judgments move from the facts job to the classifier, with a code lookup beside them | Scope; Decide first | They're judgments, not copies (ADR 0015), and a list in the schema would tie the facts cassettes to the transcription |
| Facts are scored against what each packet prints | Session 1 | 22 dev packets have no discharge summary, and none prints a pre-existing status or a listed group |
| Differential billing comes from a hospital register keyed by the printed registration; cover from the policy tables, seeding only the covers they can hold | Decide first; ADR 0019 | No page prints differential billing, and 5 golden specs have earlier use and one has two tranches, which the tables can't hold |
| The checklist runs after normalisation, with its context derived from the packet, and the eval stops reading it from the truth | How a packet moves; sessions 4, 6 and 7 | Surgery and an implant billed come from the facts job and the normaliser, so grouping can't decide them, and the eval's 247/247 used the truth's context |
| Silent errors are counted a second time, ignoring the incomplete-packet reason | Decide first; ADR 0019 | That reason is on every packet without a discharge summary or a needed KYC, and would otherwise excuse any wrong payable among them |
| A packet with no discharge summary takes the claim's dates, and one segment only when the stay is unambiguous (`stay_inferred`), else `no_stay` | Session 4 | 22 dev packets print no stay, so "every field equals the truth" couldn't pass on them |
| The new specs must have seedable covers, and `seeded-surgery-implant-03`'s is checked | Decide first; session 2 | The seed skips covers the tables can't hold, which would break session 5's test and the demo |
| The 300-page cap is about quota, not history | Decide first; ADR 0017 | Per-file activities already bound the history; one 300-page claim takes 60% of a day's classifications |
| Seeding, `datagen upload`, the full lists, the end-to-end eval, the adjudication read and row grounding join the demo | Scope | Without each one, the demo can't run, or shows an unchecked number |
| The gate pins denominators, allows no misses for the worker's jobs, and a worse report must fail | Decide first; session 8 | A fresh report with fewer bills and more misses passes `--check` today |
| The checklist keeps session 6's required set | Decide first | Requiring the new types would make every existing packet incomplete |
| Twelve new packets, two per claim type, each with every new page type, checked on a scratch split first | Decide first; session 2 | The split alternates within each claim type, so one new packet per type could land wholly in test |
| Recording follows dependency order; the normaliser's output is pinned before the classifier records; the classification prompt is frozen | Decide first; Recording plan | Downstream requests carry upstream output, and a classification change costs about 440 requests |
| The worker and host-side recording share one day count and never run together | Decide first | Free limits are per project, and two counters would each think they had 500 |
| Tools and turns are added to the hash with `omitempty` and `HashVersion` 1 | Decide first; ADR 0020 | Otherwise all 433 committed cassettes and the pinned hash miss |
| The page's tooling runs in a pinned Node container through `cmd/dev`, and opens with a CORS proof | Decide first; week 5; ADR 0021 | ADR 0007 allows only Go and Docker on the host, and a browser's presigned `PUT` to SeaweedFS is unproven |
| The wording lists are one session of their own, and Sai's check is off every week 4 recording | Session 3 | Transcription, lookups and row grounding together were more than one sitting |
| Row grounding moves to session 8, before the baseline | Session 8 | It changes metrics, so it goes before the floors are set |
| Definition 24 and the ambulance tie are checked on dev-half packets that have them | Session 4 | `golden-05` and `golden-14` are in the test half; `seeded-icu-step-down-03` to `-07` and `golden-52` are in dev |
| An instruction-text fixture page is pulled forward | Week 5, session 2 | The dev half has no instruction-like text, so the route would never run |
| Week 5 names its cuts: the loop first | Week 5 | Seven sessions hold everything the demo shows; the single call is the baseline either way |
| architecture.md's milestone table now says the demo comes first | architecture.md | The milestones' contents are unchanged, but their order no longer matched the plan |

## Sources

Checked in the repo on 29 November 2026, at `f9415fb`:

- `evals/extraction/split.csv` (51 dev and 49 test; the halves per claim type);
- the scenario specs (which packets have a discharge summary, condition facts, intensivist lines, ambulance ties, several tranches or earlier use);
- `internal/datagen/records.go` and `render.go` (what the discharge summary and hospital header print; the version isn't printed);
- `internal/llm/hash.go` (`RequestSummary` has no `omitempty` fields; `HashVersion` 1);
- `evals/extraction/pipeline.go` (`ClaimContextOf` reads the truth);
- `db/migrations/000001_init.up.sql` (`policy_periods`, `members`, `model_calls`).

- [ADR 0016](../adr/0016-gemini-free-tier-for-development.md) and its addendum: the free tier's limits per model and per project, and the Pacific-time reset.
- [Payload and history size limits (Temporal docs)](https://docs.temporal.io/best-practices/worker).
- [Architecture and design plan](architecture.md): the lifecycle, the agent's jobs and tools, the review triggers and the evaluation strategy this plan follows.
