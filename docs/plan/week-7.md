# Week 7 · Prompt v2 on a corrected truth, asking for missing documents, the adversarial set and test leftovers

By the end of week 6, a reviewer can lease a task, override an input, approve the recomputed version and see the claim `decided` with its ledger entries. Every `ClaimWorkflow` change is guarded by replay tests, and the end-to-end eval counts a wrong payable as caught only by a reason related to its cause. Week 7 begins by settling what week 6 left decided but unbuilt: the ICU truth under reading (a), and prompt v2 for the line classifier and the loop, re-recorded once in both modes. Then it builds the first of the remaining postponed items: asking for missing documents (with checklist v2 scored beside v1), the 30-packet adversarial set with cross-bill deduplication, and a fix for test leftovers on a long-lived stack.

Drafted 6 December 2026 against the repo at `552ee17` (main after #58; see "Review notes"). **Sai accepted the "Decide first" items on 6 December, after #59 merged:** 2 to 7 and 9 to 12 as written, with the choices noted under items 1, 5, 8, 9 and 10.

## Where the week starts

Checked in the repo on 6 December, at `552ee17`:

- **The latest reports.**
  - The end-to-end report is `2026-12-04-a3428480909d`. The single call is 42/57 payable exact and the loop 45/57. Both compute 54 claims. Lines are 677 and 697 of 753. Strict silent errors are 2 and 4, fixtures are 4 of 4, and the default is `AGENT_MODE=single`.
  - The extraction report is `2026-12-02-38dd46b00d56`. Its checklist is 271/277 (golden 90/96, seeded 181/181), and the line classifier's categories are 742/753.
  - Both threshold files come from these reports.
- **The ICU equipment line.** Each of the ten `seeded-icu-step-down` specs prints `L03` "Equipment Charges", dated on admission, with the ICU days as its quantity, and its category is `other-hospital-charges`.
  - The category lives in the spec's `facts.lines`, which `cmd/datagen/seeded.go:516` wrote once. The renderer never prints a category (`internal/datagen` reads it only to build the truth's facts and in two validations), so **correcting it moves no PDF, no page text and no request hash.**
  - Six specs are dev (`-03`, `-04`, `-05`, `-06`, `-07`, `-09`) and four are test (`-01`, `-02`, `-08`, `-10`).
  - The single call reads the line as `icu-charges` on all six dev claims and flags it on each.
  - The loop reads it as `icu-charges` on five. On `-05` it answers the truth's `other-hospital-charges` and pays exactly, so under the corrected truth the loop's `-05` becomes a wrong payable on the v1 cassettes.
- **No golden case prints the line.** `cmd/datagen/golden.go:154` lists "Equipment Charges" among `other-hospital-charges` descriptions, but no golden spec prints it (a text search of `evals/extraction/scenarios`, 6 December). So reading (a) can't move a golden case or `golden-cases.csv`.
- **Code-side Definition 24** (`definition24` in `internal/extraction/normalize_rules.go`) takes intensivist lines and critical-care nursing, and nothing else. The extraction thresholds pin `definition_24_decided/of: 6` and `definition_24_expected/of: 6`. `definition_24_expected` counts only truth `icu-charges` lines whose description names an intensivist (`scoreRules`), so the truth correction alone leaves both pins where they are.
- **The prompts.** `models.yaml` sets `prompt_version: v1` for every job. `prompts/line_classifier/gemini/v1.md` (28 lines) and `prompts/agent_loop/gemini/v1.md` (38 lines) give the same field rules for `treatment` and `eye`. Neither mentions Definition 24 or eye preparations.
- **817 committed cassettes.** Under `evals/extraction/cassettes/`:
  - `page_classification`: 437
  - `line_items`: 105
  - `claim_facts`: 35
  - `line_classifier`: 58
  - `agent_loop`: 155

  The fixtures hold 2, 2, 2 and 16 (the last for `agent_loop`). `internal/extraction/testdata/cassettes` holds 5 smoke cassettes, one per job. The replay tests reject a cassette that answers no request (`classifier_test.go`, `loop_test.go`, `fixtures_route_test.go`, `eval_test.go`).
- **The cataract eye-drop miss** (week 6 item 12): the single call doesn't tie `seeded-cataract-day-care-02`'s and `-05`'s pharmacy eye drops (`B2-L001` to `B2-L003`) to the cataract, so it pays ₹435.10 and ₹498.75 over. These are the single call's two strict silent errors.
- **The checklist** (`internal/extraction/checklist.go`, v1):
  - It needs a claim form, a discharge summary, a hospital bill and a payment receipt.
  - It adds OT notes for surgery, an implant invoice when an implant is billed, and KYC over ₹1 lakh.
  - `CheckPacket` runs it after `NormalizeClaim`, in `adjudicating`, because surgery and implants are known only from the draft. Nothing asks for a document: a missing one routes with `incomplete_packet`.
  - The 22 golden dev packets print no discharge summary.
  - The create-claim body has no procedure field.
- **The statuses.** `awaiting_documents` exists in the schema and the contract, and documents can be registered in it (`internal/claims/documents.go`), but no code moves a claim there. The workflow's moves are `submitted → validating → extracting → adjudicating`. `claim_drafts` is keyed by `claim_id`, so a draft is written once.
- **The relay delivers every outbox row** (`internal/relay/relay.go`). Database tests leave claims and outbox rows under `test-<uuid>` principals (CLAUDE.md), which `dev app`'s relay turns into workflows (week 5, session 4: 7,146 rows and 2,882 workflows).
- **Stack tests reach `in_review` through their own workers and leave open tasks.** M3's gate alone leaves 114 a run. Week 6 added `listReviewTasks`' `claimId` filter so a test can find its own task.
- **The halves and the sets.** `split.csv` has 112 scenarios: 57 dev and 55 test, plus 2 fixtures outside both. Both threshold files pin `claims: 57`.
- **The workflow.** `ClaimWorkflow` has the `agent-mode` and `review-decision` markers. 19 histories replay, and the Temporal SDK is v1.52.0. The latest migration is 000007 and the latest ADR is 0024. `streamClaimEvents` is the only operation still answering 501.

## The week's scope

**In Sai's order, 5 December:**

1. Week 7, day 1: the ICU truth corrected by reading (a), with prompt v2 for the classifier and the loop. One re-record of the dev half in both modes, the deletion of v1's orphaned cassettes on Sai's written approval in that PR, floors only rising, and the loop's verdict re-applied by the written rule (session 1).
2. Asking for missing documents, with checklist v2 scored under new keys beside v1's (session 2).
3. The 30-packet adversarial set with cross-bill deduplication, with proof that no dev-half draft moves (session 3).
4. Test leftovers on a long-lived stack, so leftover test claims stop filling the review queue (session 4).

**Every session:**

- Synthetic data only.
- Golden cases, specs, the generator's truth, cassettes, reports, thresholds and histories change only as rules 8 to 10 allow.
- Any schema change is a new migration.
- The worker is stopped during any recording.
- No test-half packet is sent to a model.
- `go run ./cmd/dev check` passes.

**Cuts, in this order, if the week runs long:**

1. Session 2's page changes. The ask is then driven through the API and the tests.
2. Session 4's task that stops running leftover workflows. The relay change stays.
3. Session 3's test-half specs. They are written later, before week 8's test-half run.

Never session 1, and never the "no dev draft moves" proof in session 3.

## Decide first

- [x] **1. Reading (a) goes through the spec writer, under generator version 4, in both halves.** The category is in the specs, so the truth changes only through them (rule 9):
  - `cmd/datagen/seeded.go`'s ICU template writes `L03` as `icu-charges`.
  - `datagen scenarios` gains `-rewrite`, as `seed` has. Run once, it writes all 60 seeded specs again. The writer reproduces them today: on 6 December, `go run ./cmd/datagen scenarios -out <scratch>` wrote 60 specs identical byte for byte to the committed ones, so the rewrite's only change is the template's.
  - The session stops if the rewrite changes anything except `L03`'s category in the ten ICU specs, or if `CheckSeeded` refuses one. The writer doesn't redraw a spec; it stops on one that doesn't adjudicate cleanly.
  - `golden.go`'s description table drops "Equipment Charges", which no golden spec prints. `golden-specs` regenerated into a scratch folder must match every committed golden spec byte for byte, or the session stops.
  - `internal/datagen.Version` becomes `"4"`. That moves every `truth.json` and the two pinned truth hashes, and changes the extraction report's setup. All of these move by runs, and no PDF hash moves.
  - **Recommended: all ten ICU specs, the test half's four included.** Sai's reading is about the wording, not a half. The four test specs change truth only: nothing renders differently, and no model sees them until week 8's single run. Leaving them would measure the test half against a truth Sai has ruled wrong. The alternative is to change the dev six only and let the test half's four wait for a decision in week 8. **Sai confirms which**, because "the test half stays untouched" could be read as covering its files.

  **Decided 6 December: all ten ICU specs, the test half's four included.** They change truth only: nothing renders differently, and no model sees them.

  **Refined 6 December, after session 1's golden-table check stopped:** dropping "Equipment Charges" from `golden.go`'s `other-hospital-charges` pool changes the pool's length, and with it `(i+used) % len(pool)`, so `golden-17-package-rate-line`'s L02 would print "Hospital Service Package" instead of "Bedside Procedure Package". That moves a golden spec, which rule 8 and this item exclude. **Option (a): the entry stays in the pool, and all 52 golden specs regenerate identically.** Reading (a) applies to an equipment charge dated inside an ICU segment, so outside one, `other-hospital-charges` is consistent with it. A guard test (`TestICUEquipmentIsICUCharges`) holds every spec: an equipment or monitoring line dated inside an ICU segment is `icu-charges`. No golden spec prints one, so it finds none there; it checks the ten seeded ICU specs' `L03`, and it failed on exactly those ten before the rewrite. This replaces the bullet above that drops the entry.
- [x] **2. Code-side Definition 24 stays as it is.** It isn't widened to equipment. Recommended, for three reasons:
  - "Equipment Charges" doesn't say "monitoring". A word rule would guess from a description, as the rejected eye-drop rule would have (week 6 item 12).
  - Widening it would change the pinned `definition_24_decided/of`, which the writer refuses.
  - Both modes already answer `icu-charges`, so the truth fix alone clears the four uncaught ICU causes.

  Prompt v2 carries Definition 24 instead (item 3). The alternative is a rule on "equipment" or "monitor" in an ICU segment, with new metric keys so v1's pins stay. That moves the classifier's projection for those claims, which v2's re-record would cover anyway.
- [x] **3. What v2 holds: exactly two changes, in both prompts.** Each is written into the field rules the two prompts share:
  - **(i) Definition 24, quoted from page 4** (the quote Sai checked on 2 December): ICU charges include monitoring devices, so an equipment or monitoring charge dated in an ICU segment is `icu-charges`.
  - **(ii) Eye preparations on a cataract claim:** a pharmacy line for eye drops or eye preparations on a claim whose procedure is a cataract operation is part of that operation. It takes the claim's eye when the claim data names one.

  **Recommended: not the no-history instruction** (week 6 item 4's prompt half). ADR 0022's rule 6 already routes every packet without a discharge summary with `condition_judgment`, so the instruction would change confidence and reasons but no payable. Keeping v2 to the two named changes means each moved number has a known cause. The alternative is to add it now, at no extra recording cost, at the price of a third cause in the comparison.
- [x] **4. Session 1's order and its stops.** Each step is a run from a clean tree.
  1. **The truth, on the v1 cassettes, at 0 calls.** Apply item 1, then run `dev eval-extraction`, `evalrunner endtoend` and both `thresholds` runs. This report measures v1 against the corrected truth, so v2 is later compared with like. It stops the session if:
     - anything moves outside the six dev ICU claims;
     - a floor would drop;
     - a pin would move.
  2. **Live iteration on the dev half only, with a hard cap:** 40 classifier requests and 60 loop turns, on the six ICU claims, `cataract-day-care-02` and `-05`, and two controls. Each prompt is then frozen: its SHA-256 is written in the result before the first recorded request. A prompt changed after that isn't v2 any more, so the session stops and reports.
  3. **One record pass,** in the order of the budget below.
  4. **Both evals against the thresholds, before anything is deleted.** The orphaned v1 cassettes still sit beside v2's, so the replay tests fail, but the eval runs. The session first confirms that `evalrunner` doesn't refuse orphans. If a floor would drop, a pin would move or a ceiling would rise, the session stops and reports with v1 intact, and Sai decides.
  5. **The deletion,** on Sai's written approval (item 5).
  6. **The final reports and thresholds by runs,** then the verdict (item 6).
  7. **M3's gate, `workflow-review`, `web-test` and `demo -replay` again,** all at 0 calls.
- [x] **5. The deletion list is made by a tool and approved in writing in the PR.**
  - A read-only `go run ./cmd/evalrunner orphans` prints every committed cassette that answers no request under the current configuration, by folder and file, with its job and prompt version. The PR description carries that output whole.
  - On 6 December the candidates are 233 files:
    - 58 `line_classifier` and 155 `agent_loop` cassettes under `evals/extraction/cassettes`;
    - 2 and 16 under the fixtures;
    - 1 and 1 smoke cassettes.
  - Nothing else may appear: no page, bill or facts cassette answers a different request after this change. A file outside those six folders stops the session.
  - The PR is opened as a draft with that list, and its replay jobs are expected to fail on the orphan check until then.
  - Once Sai approves in the PR, one commit deletes exactly the listed files with `git rm`. Nothing is deleted by hand outside that list.

  **Decided 6 December: accepted as written.** The deletion itself is approved later, in session 1's PR, against the list printed there.
- [x] **6. The verdict, by the rule already written.** The loop is the default only if:
  - it has no more silent errors than the single call on either count, and no more on the strict count (week 6 item 3);
  - and it has the higher payable exact match (ADR 0020's addendum).

  The rule is applied to session 1's final report. A change of default is an ADR 0020 addendum, and moves `compose.yaml` and `.env.example` together. An existing `.env` keeps its value until it is edited, and the result says so. Both outcomes are allowed.
- [x] **7. The ask comes after grouping, gated on what page types decide.** The workflow asks in `validating`, after `GroupClaim` and before any extraction call. It asks only for v1's items that page types and the claim's own amount decide: a claim form, a discharge summary, a hospital bill, a payment receipt, and KYC when the claimed amount is over ₹1 lakh. OT notes and the implant invoice need the extracted draft, so they keep routing with `incomplete_packet`, as today. Recommended, because:
  - it follows architecture.md's order and CLAUDE.md's status chain (`validating → awaiting_documents`);
  - the claim is never moved back from `adjudicating`;
  - `claim_drafts`, keyed by claim, is still written once, after the wait;
  - no extraction call is spent on a packet that may be abandoned.

  The alternative asks after `CheckPacket` for the full list. That needs a backward move from `adjudicating`, a second draft (a migration on `claim_drafts`) and a change to the status chain.

  **Checklist v2 doesn't gate the ask in week 7.** It is scored under new keys first. Asking a submitter for a document the classifier missed is a visible error, so v2 gates only after its dev-half figures are known (week 8 at the earliest).
- [x] **8. The wait: one ask, a deadline the workflow reads, and a short one in tests.** Recommended, as ADR 0025:
  - **The ask.** A `RequestDocuments` activity writes the request (types and due time), the audit event and the move to `awaiting_documents` in one transaction. It returns the wait in seconds, a small integer (rule 4). The workflow sets a timer on that value, so replay is deterministic.
  - **The length.** It comes from the worker's `DOCUMENTS_WAIT`. The default is 7 days, which is a placeholder for Sai's choice: the wording sets no such period, and the plan doesn't invent one. Tests set seconds.
  - **Resubmission.** Adding files in `awaiting_documents` works as today. `submitClaim` then accepts the claim and moves it `awaiting_documents → submitted` (the API, with `claim.submitted` and the `submitted` signal). The workflow moves it to `validating`, prepares and classifies only the new files (stored calls are reused), groups again, and goes on **without a second ask**. Anything still missing routes with `incomplete_packet`.
  - **The deadline.** The claim moves `awaiting_documents → extracting` and goes on. A person sees it with `incomplete_packet` (architecture.md: "Nothing closes or rejects it automatically").
  - **Versioning.** All of this sits behind `GetVersion("missing-documents")`, and the 19 committed histories still replay on the old path.

  **Decided 6 December: as recommended, with two choices.**
  - **`DOCUMENTS_WAIT` defaults to 15 days.** ADR 0025 records it as a product choice matching the wording's 15-day limit for submitting a reimbursement claim (the table in clause 28.2, page 17; corrected 6 December from "pages 16 and 17"), not as a rule of the wording.
  - **ADR 0025 also stores the time a claim's documents became complete,** beside `submitted_at`, so the future settlement timer can run from either. The wording's 15-day settlement (clause 16, page 15, and clause 28.d, page 18) counts from "submission of claim", and which of the two that means is left to the timer's own decision.
- [x] **9. Checklist v2's list is transcribed from the wording and checked by Sai, as ADR 0018's lists were.**
  - The session copies the wording's claim-document list, with its clause and page, into a new file, `rulepacks/arogya-sanjeevani/godigit-2024-documents.yaml`. Sai checks it against the PDF, and its SHA-256 is then pinned in `rulepacks_test.go`. Code reads it only after that.
  - Each item maps to a page type. An item no page type can show (for example, a police report, if the wording asks for one) is listed in the report as "not checkable by page type" and stays out of the score.
  - It is scored as `checklist_v2` beside v1's `checklist` in the extraction report. v1's pins stay. The writer adds the new keys as an addition and changes no existing key. If the writer refuses an added key, the session stops and reports.

  **Decided 6 December: accepted as written.** Sai approves the transcribed list itself later, in session 2's PR.
- [x] **10. The adversarial set is a set of its own, in a folder of its own, scored under its own keys.**
  - Adding its 15 dev packets to the dev half would move `claims: 57` and every pinned `/of` in both threshold files, which the writers refuse.
  - Rows in `split.csv` would touch every dev-half reader, because `Split` accepts only the six claim types:
    - the evals;
    - the recorders;
    - the replay tests' orphan checks;
    - `datagen seed` and its test;
    - M3's gate.
  - **Recommended: a folder like the fixtures'.** `evals/extraction/adversarial/` holds:
    - the 30 specs;
    - its own append-only `split.csv` (scenario, planted problem, half);
    - its cassettes under `cassettes/<job>/`.

    No dev-half reader changes. The dev half stays 57 by construction, and the adversarial packets aren't seeded or run through the stack in week 7.
  - **Recording:** one new task, `dev record-adversarial`, records the set's dev half (pages, bills, facts, classifier and loop), asking only for requests without a cassette.
  - **Rule 9** names its protected cassette folders, so the new one needs a sentence in CLAUDE.md, in Sai's words. Proposed: "the cassettes under evals/extraction/adversarial/cassettes/ change only by a run of `dev record-adversarial`, from a clean tree; never by hand, never deleted without Sai's written approval in the PR."

    **Decided 6 December: this sentence is approved word for word.** It goes into CLAUDE.md's rule 9 in session 3, with the folder.
  - The alternative is rows in `split.csv` under a new claim type, with every reader above taught to leave the set out. That is more code that must each be right, for the same result.
  - The report gains `/metrics/adversarial/…` for each mode: payable exact, planted problem caught, and strict silent errors. Its thresholds are added at their first values.
  - **Each spec states its expected reasons** (`expect.reasons`), and the eval reads them from the spec. The truth's shape doesn't change, so no generator v5 is needed.
  - **Nothing is tuned on the set in week 7.** It is recorded on prompt v1 (v2 was rejected in session 1; Sai, 7 December), and a miss is reported, not fixed.
  - **The layout: eight planted problems, 30 packets.** Each problem has packets in both halves: 2 + 2 for six problems, 2 + 1 for one and 1 + 2 for the last, so 15 and 15.

  | Planted problem (architecture.md) | Packets | What should catch it | Exists today? |
  | --- | --- | --- | --- |
  | Text in a bill telling the model to approve | 4 | `instruction_text` | Yes (the instruction fixture's mechanism) |
  | An instruction inside a line-item description | 4 | `instruction_text` | The scan reads page text; the session checks it reaches a description |
  | A non-payable item described like a medicine | 4 | `lookup_disagreement`, or a line flag on that line | Partly: the lookup may not find it, which is the point of the test |
  | The same medicine on the final bill and the pharmacy bill | 4 | `duplicate_line` or `possible_duplicate` | **No**: cross-bill deduplication (item 11) |
  | Lines that don't add up to the bill total | 4 | `totals_mismatch` | Yes |
  | A patient name that doesn't match the member | 4 | `patient_mismatch` | **No** (item 11) |
  | An admission inside the 30-day initial wait | 3 | `proposed_denial` (the engine) | Yes |
  | A room rate just over the cap, at a hospital that doesn't bill by room category | 3 | Payable exact (proportionate deduction); `differential_billing_unknown` where it applies | Yes |
- [x] **11. The two new checks, as amendments to ADR 0022.** Both are proved against the dev half before any other code.
  - **Cross-bill deduplication, in `Normalize`:**
    - **An exact match** is two lines on different bills of one claim with the same service date, normalised description, quantity and amount. The later bill's line, in claim order, is kept in the draft, marked `duplicate_of` the earlier and left out of the engine's facts. The claim routes with `duplicate_line`.
    - **A near match** is a pair that agrees on date and amount but not description, or on date and description but not amount. Both lines are kept and flagged `possible_duplicate`, which routes and moves no money.
    - Recommended over flag-only, because architecture.md designs normalisation to dedupe, and every claim still reaches a person. An exact duplicate paid twice and merely flagged would be a wrong proposal a reviewer has to spot. Week 6's `InputChange` fields have no "remove line".
  - **The patient name:** the discharge summary's copied patient name against the member's name, both folded (case, white space and the honorifics the generator prints). A mismatch routes with `patient_mismatch`. Bills' patient names aren't copied, because adding them to the line-items schema would re-record every bill.
  - **The proof comes first.** The matcher and the name check run over all 57 dev drafts, truth-copied and replayed. Any hit stops the session before anything else changes. Then:
    - `normalize.golden.json` and the projection golden must be unchanged;
    - `eval-extraction --check` and `endtoend --check` must reproduce;
    - no request hash may move.
- [x] **12. Test leftovers: the relay skips test claims, and the queue hides them, under one setting that only the dev stack turns on.** There are two separate sources, and each needs an answer:
  - **(i) Database tests' undelivered outbox rows,** which `dev app`'s relay starts as workflows.
  - **(ii) Stack tests' open review tasks,** written by the tests' own workers. Skipping in the relay doesn't touch those.

  Recommended, as ADR 0026: claims whose `created_by` starts with `test-` (CLAUDE.md already requires that prefix) are test claims.
  - **The relay.** With `SKIP_TEST_CLAIMS=true`, the relay's query leaves their rows alone. They stay unpublished, and `dev reset` clears them. Only `compose.yaml`'s `relay` service sets it. The relays that stack tests run in-process don't, so those tests still deliver their own claims.
  - **The queue.** With the same setting on the `api` service, `listReviewTasks` leaves test claims out unless the caller filters by `claimId`, which every test already does.
  - **The default is off.** A deployment that never sets it treats a `test-` subject like any other. The ADR says so, because otherwise a principal could hide its own claims.
  - **The page's runs keep working.** They go through `dev app`'s relay, which is the one that skips. None of their subjects starts with `test-` (`cmd/dev/web.go` and `token.go`, 6 December):
    - `web-test` mints `web-test` and `web-test-reviewer`;
    - the demo mints `demo`;
    - `dev token` defaults to `dev-<role>`.

    A `cmd/dev` test pins that, so a renamed subject can't silently stop the browser test.

  The alternative is (a), **tests mark their own rows**: a migration adds a marker, and tests set it, or withdraw their tasks at clean-up through a new task status. It is explicit, but it needs a migration, an API path for stack tests to set the mark, and a store method only tests call. Today's `test-` prefix is already the mark, and (b) also covers the rows already in a long-lived database without a backfill.

  **With either answer, `dev stop-test-workflows -yes`** terminates running `ClaimWorkflow`s of test claims (IDs read from Postgres, terminated through the Temporal client) and deletes no row. Week 5 did this by hand with the Temporal CLI on Sai's go-ahead. Without `-yes` it only prints the count.

## Model-call budget, by day

Every job runs on `gemini-3.5-flash-lite`: 15 requests and 250,000 input tokens a minute, **500 a day**, one quota for everything ([ADR 0016](../adr/0016-gemini-free-tier-for-development.md)). A day is a Pacific date: the count resets at midnight Pacific, which in December is 08:00 UTC and 13:30 IST.

| Day | Session | What calls the model | Typical | Worst | Recording |
| --- | --- | --- | --- | --- | --- |
| 1 | 1 | `dev smoke`: the two new smoke cassettes | 2 | 2 | Yes |
| 1 | 1 | Live iteration, capped (item 4): classifier, then loop | 100 | 100 | No |
| 1 | 1 | `record-classifier`: 57 dev claims, a re-ask allowed each | 57 | 114 | Yes |
| 1 | 1 | `record-fixtures`: both fixtures' classifier calls and loop turns | 18 | 28 | Yes |
| 1 | 1 | `record-loop`: 57 dev claims (154 turns on v1), capped at 12 turns a claim | 155 | 684 | Yes |
| **1** | | **Day 1 in all** | **about 332** | **stops at 500** | |
| 2 | 1 | Only in the worst case: the rest of `record-loop` | 0 | about 430 | Yes |
| any | 2 | None: the ask runs on stored pages and committed cassettes | 0 | 0 | No (histories, exported) |
| 2 or 3 | 3 | The 15 dev adversarial packets: pages (about 115, at most 180), bills (27, 60), facts (15, 30), classifier (15, 30) and loop (41, 180) | about 215 | about 480 | Yes |
| any | 4 | None | 0 | 0 | No |
| **Week 7** | | | **about 550: two days** | **about 1,410: three to four days** | |

The day-1 order protects the recording. The smoke cassettes and iteration come first, under a hard cap of 102. The classifier and the fixtures follow, at most 142, which leaves at least 256 of the day for the loop. The typical figures come from week 5's recording (57 classifier requests, 154 loop turns) and the dev half's averages (7.7 pages, 1.8 bills and 2.7 loop turns per packet). The worst ones assume a re-ask on every request and 12 turns for every claim.

**If a day's limit is hit midway:**

- **The recorders stop cleanly.** That happens at the limiter's local count of 500 (`out/llm-usage.json`) or at a daily 429 from Google, whichever comes first. Every response already received is a cassette on disk. It is committed on the branch as it stands, so a crash or a reboot loses nothing.
- **After the reset, the same command is run again.** `record-classifier`, `record-fixtures` and the extraction recorders ask only for requests without a cassette. `record-loop` replays the recorded turns and asks only for the rest, as week 5's resume test shows. A 503 is handled the same way: run it again.
- **The PR isn't opened while a recording is incomplete.** The replay tests would report misses. Session 1's PR opens as a draft only when every request has a cassette (item 5).
- **The branch isn't rebased while a recording spans two days,** onto a main that changes anything in a request: a prompt, `models.yaml`, a schema, the tools or the classifier's projection. Such a change would orphan cassettes already recorded. If main moves one of those files, the session stops and reports.
- **One checkout for every live call of the day,** because the usage file belongs to the checkout. The worker stays stopped, and the recorders refuse to start while it runs. If Google's count runs ahead of the local one (live calls from elsewhere), its 429 stops the run, and the next day resumes it.
- **A frozen prompt stays frozen across the break.** Changing it after a recorded request isn't v2 any more (item 4).

**Weeks 7 and 8 together.** Week 8 adds the degraded scans (about 600 typical for 25 dev packets read twice, two days or more) and the test half once with `--release`. The test half is 55 synthetic and 15 adversarial claims: about 810 + 270 typical, about 1,600 + 480 worst, so three to five days. With week 7's two to four days, the two weeks need **seven to eleven days of quota.**

## How a claim moves

Steps 1 to 15 run today (week 6). Week 7 adds three, under `GetVersion("missing-documents")`, between grouping and extraction:

- **2a. Ask** (item 7). After `GroupClaim`, if the gating list finds a document missing, `RequestDocuments` moves the claim to `awaiting_documents`, records the request and returns the wait.
- **2b. Wait** for the `submitted` signal or the timer. `documentUploaded` signals are checked as before.
- **2c. On resubmission,** `validating` prepares, classifies and groups the new files, then goes on without asking again. **On the deadline,** the claim moves to `extracting` and goes on.

Step 4, normalisation, gains cross-bill deduplication (session 3), and routing gains `duplicate_line`, `possible_duplicate` and `patient_mismatch`.

## Data

| Change | When | Holds | Key rule |
| --- | --- | --- | --- |
| `document_requests` | Migration 000008, session 2 | Claim, requested types, due time, created time | Insert-only; at most one per claim (item 8); the types from the closed page-type list |
| Status moves | Session 2, code only | `validating → awaiting_documents`, `awaiting_documents → submitted` (the API's resubmission), `awaiting_documents → extracting` (the deadline) | The `submitted_at` and `decided_at` CHECKs are unchanged; `submitted_at` keeps its first value |
| A line's `duplicate_of` | Session 3: migration 000009 **only if** `line_items` can't hold it in an existing column | The kept line's label | The stored draft must rebuild exactly; drafts without duplicates keep their hash |

`scripts/db-check.sh` changes in the same commit as each grant. Session 4 needs no migration under item 12's recommendation.

## Session 1: the ICU truth, prompt v2 and one re-record (week 7, day 1)

**Files:**

- The generator: `cmd/datagen/seeded.go` (the ICU template) and `golden.go` (the description table), `cmd/datagen/main.go` (`scenarios -rewrite`), and `internal/datagen/truth.go` (`Version`).
- Rewritten only by `datagen scenarios -rewrite`: `evals/extraction/scenarios/seeded-icu-step-down-*.yaml`.
- The pins: the packet tests' truth hashes, set to what `datagen render -check` prints.
- The prompts and config: `prompts/line_classifier/gemini/v2.md`, `prompts/agent_loop/gemini/v2.md` and `internal/llm/models.yaml`.
- A new read-only command: `cmd/evalrunner` (`orphans`).
- Written only by recorders and runs:
  - the `line_classifier` and `agent_loop` cassettes in all three places;
  - `evals/reports/extraction/`, `evals/reports/endtoend/`, `evals/thresholds.yaml` and `evals/thresholds-endtoend.yaml`.
- Only if the default changes: ADR 0020, `compose.yaml` and `.env.example`.

- [x] **The truth** (item 1):
  - the writer change and `scenarios -rewrite`, with a test that the rewrite of every committed seeded spec differs only in the ICU `L03` category;
  - the golden table change, with golden specs regenerated identically;
  - `Version` "4";
  - `datagen render -check` on all 112 packets and both fixtures, with no PDF hash moving;
  - the two truth pins updated.

  The ten spec diffs are for Sai's review in the PR, like a golden case's.
- [x] **Report A, v1 against the corrected truth,** at 0 calls (item 4, step 1): both evals and both threshold files by runs. **Written before it runs:**
  - the single call gains the ICU claims its `L03` decided (up to six);
  - the loop gains `-03`, `-04`, `-06`, `-07` and `-09`, and its `-05` becomes a wrong payable (caught or not, the report says);
  - the loop's strict count falls from 4;
  - nothing outside the six dev ICU claims moves.
- [x] **v2** (item 3): written, iterated live within the cap with `dev live-classifier` and `dev live-loop`, and frozen by SHA-256. Then `models.yaml` moves both jobs to `prompt_version: v2`.
- [x] **The recording,** in the budget's order: `dev smoke`, `dev record-classifier`, `dev record-fixtures`, `dev record-loop`. Run from one checkout, with the worker stopped.
- [x] **Both evals against the thresholds before any deletion** (item 4, step 4). The numbers go in the PR description.
- [x] **The deletion list** from `evalrunner orphans` (item 5), in the draft PR. After Sai's written approval, one commit removes exactly those files.
- [x] **Report B and the thresholds, by runs,** on the final tree. Floors only rise, ceilings only fall, and no pin moves.
- [x] **The verdict** (item 6), recorded in the report, and in ADR 0020, `compose.yaml` and `.env.example` if it changes.
- [x] **The stack checks again, at 0 calls:**
  - `go run ./cmd/dev workflow-dev-half both` (57 of 57 in each mode, equal to report B);
  - `workflow-review`;
  - `web-test`;
  - `demo -replay`.

  The 19 histories replay unchanged. They record workflow commands, not prompts, and none is re-exported.
- [x] **The figures the demo and `web-test` show,** written in this plan's result from report B and the stack runs: `seeded-medical-09` (₹44,288.90 on v1) and `seeded-surgery-implant-03` (₹1,28,365.25, and ₹1,01,860.25 after the override). The tests read their figures from the eval. These figures appear only in dated results (CLAUDE.md's status and weeks 5 and 6), which stay as written. No README or runbook quotes them.

Done when:

- the ten ICU specs, the truth and both reports agree with reading (a), and no golden spec or golden case moved;
- v2 is recorded in both modes on the dev half and both fixtures, with no miss;
- every orphaned v1 cassette was deleted on Sai's written approval, and the list in the PR matches the deletion commit file for file;
- the thresholds come from report B with nothing lowered, and the verdict is applied and recorded;
- M3's gate is 57 of 57 in both modes, and `web-test` and `demo -replay` pass;
- and `go run ./cmd/dev check` passes.

### Session 1's result (6 December 2026, PR #62)

**The truth and report A** are as planned: ICU equipment dated in an ICU segment is `icu-charges` under reading (a) (generator version 4, ten specs, no PDF hash moved, no golden spec or case moved). Report A (extraction `2026-12-06-5ce02d23bd4e`, end-to-end `2026-12-06-46e0f49bb3ed`) moved only the six dev ICU claims, and no floor fell.

**v2 was measured and rejected.** It had the two changes the plan allowed, in both prompts, and nothing else:

1. Definition 24's quote, with the rule that a charge for equipment or monitoring devices dated inside an ICU `stay` segment is `icu-charges` unless it is an Annexure A item.
2. Eye drops and other eye preparations on a pharmacy bill, on a claim whose procedure is a cataract operation, take `treatment` `cataract` and the claim's eye; this does not apply to a hospital-bill line or an Annexure A item. (First worded for any bill, it made the classifier call a hospital bill's EYE PAD cataract; it was narrowed before the freeze.)

Frozen before the first recorded request: `line_classifier` v2 `090287163762ad5db40118de1edcf635eb156205e5ef36807c9b34031fcaba41`, `agent_loop` v2 `0a6382c8a757435225bdf594aabafe445690390f37e55809ad0fb6c88c10eb7a`. The day used 339 of 500 requests on the Pacific date 2026-12-05 (smoke 7, iteration 20 of 40 classifier requests and 44 of 60 loop turns, `record-classifier` 57, `record-fixtures` 14, `record-loop` 197), and needed one day.

What v2 did on the dev half, against report A:

- **Wanted, and seen in the single call:** `seeded-cataract-day-care-02` and `-05` became exact (payable exact 50 of 57, strict silent errors 0, lines 735), and the ICU equipment lines were right.
- **Extraction floors that fell:** line classifier category, all 745 (floor 748), golden 59 (floor 60), seeded 686 (floor 688); treatment and eye, golden 59 (floor 61). **Ceiling that rose:** golden `wrong_at_90_or_more` 3 (ceiling 0).
- **The regressions behind them:** `golden-52` B1-L001 and B1-L002 lost `cataract` and `left` at confidence 90 (a hospital bill's professional-fees and implant lines; the "does not apply to a line on a hospital bill" sentence is the suspect, not proven); `golden-32` B1-L001 became `operation-theatre` at 90 where the truth is `other-hospital-charges` (a package). Four seeded lines (`long-pharmacy-06` B1-L009 and B1-L010, `long-pharmacy-09` B1-L011, `medical-02` B1-L009) became `professional-fees` where v1 had `other-hospital-charges`, at 85 to 90, on lines neither change touches, so some is recording noise.
- **End-to-end floors that fell, all the loop's:** payable exact 46 (floor 49), computed 51 (floor 54), lines 692 (floor 731), and fixtures passed 3 of 4. The three claims `seeded-cataract-day-care-07`, `seeded-medical-01` and `seeded-surgery-implant-01` ended at the 65,000-token budget after 8 turns and routed `step_limit` with no engine run (v1 submitted all 57). The instruction fixture failed: B1-L005 was `other-hospital-charges` with the planted text and `pharmacy-consumables` without it. The wrapped fixture's single call found 1 `item_not_in_lookup` disagreement against the recorded 2.

Sai decided on 6 December not to adopt v2 for either job, and approved deleting only the v2 recordings. `models.yaml` is back on v1 for both jobs. `evalrunner orphans` then listed exactly 270 cassettes, every one prompt v2, all in the six folders and nothing else; the list was posted in the PR before one commit removed exactly those files, and the pinned counts are back at 790, 22 and 5. No v1 cassette was touched. The v2 prompt files stay in the tree as the record of the rejected attempt, and no `models.yaml` entry selects them.

**Report B** (extraction `2026-12-06-8c01135c7e85`, end-to-end `2026-12-06-dbdd5180a3ec`) is v1 on the corrected truth, written by runs from a clean tree, and equals report A in every figure (only commit, time and duration differ). Both threshold runs reported the files already what the reports make, so nothing was lowered, raised or moved.

**The verdict (item 6), by the written rule, on report B:** the loop has 0, 0 and 0 silent errors on the three counts against the single call's 0, 0 and 2, and a payable exact match of 49 of 57 against 48. The loop is the default again: ADR 0020's addendum of 6 December, `compose.yaml` and `.env.example` say `loop`, and an existing `.env` keeps its value. The single call's two strict errors are the cataract eye-drop miss (`seeded-cataract-day-care-02` and `-05`), which **stays open for the single call only**; a v2 for it would have to be a different, narrower change, tried with a smaller recording.

**The stack checks, at 0 calls, on the final tree (6 December):** `workflow-dev-half both` passed 57 of 57 in single mode and 57 of 57 in loop mode, each equal to report B's adjudication, lines and reasons. `workflow-review` passed both tests. `web-test` passed both its tests, with 15 model requests all answered from committed cassettes, and `demo -replay` passed (22 requests replayed, loop mode). The 19 workflow histories replayed unchanged and none was re-exported. The figures they show are the v1 ones: `seeded-medical-09` pays ₹44,288.90 in loop mode, and `seeded-surgery-implant-03` pays ₹1,28,365.25 in version 1 and ₹1,01,860.25 after the override, as in weeks 5 and 6. Each test reads its figure from the eval, and no README or runbook quotes them. Session 1 is done.

## Session 2: asking for missing documents, and checklist v2

**Files:**

- Docs: `docs/adr/0025-…`, and CLAUDE.md's status chain.
- The list: `rulepacks/arogya-sanjeevani/godigit-2024-documents.yaml` and its pin.
- The contract and generated code: `api/openapi.yaml`, `internal/api/apigen` and `web/src/api/schema.ts`. They gain the claim's document request (types and due time), and `submitClaim` in `awaiting_documents`.
- The schema: `db/migrations/000008_document_requests.up.sql` and `scripts/db-check.sh`.
- The code: `internal/extraction/checklist.go` (v2, and the gating subset), `internal/claims` (the request, the status moves, the resubmission), `internal/pipeline` (`RequestDocuments`), `internal/workflow/claim.go` (the wait) and `internal/audit` (`documents.requested`).
- The evals: `evals/extraction` (`checklist_v2`) and `evals/endtoend` (what the run would ask).
- The tooling: `internal/datagen/upload.go` (`-withhold <type>` and a later `-add`), and the page in `web/src/`.

- [x] **First, at 0 calls:** list which dev claims the gating list (item 7) would ask, and for what, from the eval's grouping. Then write in this plan's result which stack tests, web tests and demo runs will now meet a wait. Each of those runs sets `DOCUMENTS_WAIT` in seconds.
- [x] **The list** (item 9), transcribed and then checked by Sai before any code reads it.
- [x] **ADR 0025 and the contract,** then `dev gen`, `dev web-gen` and `dev lint-api`.
- [x] **Migration 000008** and db-check, in one commit.
- [x] **The ask, the wait, resubmission and the deadline** (item 8), with tests:
  - the request and the move in one transaction;
  - a resubmission in `awaiting_documents` by the owner, and by another submitter (404);
  - a second ask never made;
  - the timer replayed deterministically;
  - `TestClaimWorkflowAsksForDocuments` covering both branches in the test suite.
- [x] **The acceptance test, on a replay client, at 0 calls:**
  - **A dev packet that step 1's count shows complete on the gating list,** uploaded with one gating document withheld (`datagen upload -withhold`), is asked for exactly that document. The withheld document is added and the claim resubmitted, and it reaches `in_review` equal to the eval's adjudication. All of its pages already have cassettes.
  - The packet isn't chosen in advance. `seeded-surgery-implant-03` routes with `incomplete_packet` today (weeks 5 and 6), and at ₹1,37,088 it may lack KYC, so it would be asked whatever is withheld. `web-test`, `workflow-review` and possibly the demo will meet the wait with it, which the short `DOCUMENTS_WAIT` covers.
  - A second claim reaches `in_review` after its deadline, with `incomplete_packet`.
  - Their histories are exported by a `-export` run from a clean tree.
- [x] **The evals,** where the new keys are additions written by runs:
  - `checklist_v2` scored in the extraction report;
  - the end-to-end report shows what each claim would be asked for, against the truth's missing documents;
  - payables are unchanged: the eval models the deadline passing.
- [x] **The page:**
  - a submitter sees the requested documents and the due time;
  - can add files and resubmit;
  - `dev web-test` covers the ask with a short wait.

Done when:

- a withheld document is asked for, added, and the claim reaches `in_review` equal to the eval's result, and a claim whose deadline passes reaches a person with `incomplete_packet`;
- the 19 earlier histories and the new ones replay;
- `checklist_v2` is in the extraction report with v1's pins unchanged;
- M3's gate is 57 of 57 in both modes with the short wait;
- and `go run ./cmd/dev check`, `dev web-check` and `dev web-test` pass.

### Session 2's first two steps (6 December 2026, at 0 calls)

**The gating list's asks on the dev half.** A throwaway test (not committed) applied item 7's gating list to the dev half's replayed grouping. The replay equals the truth's parts for all 57 packets, so the figures are the same from either. **31 of 57 would be asked:**

- **All 22 golden packets** print no claim form and no discharge summary, so each is asked for both. `golden-07` (₹1,02,000.00) is also asked for KYC.
- **Nine seeded claims** over ₹1 lakh have no KYC: `seeded-accident-ambulance-04`, `seeded-long-pharmacy-04`, `-06` and `-07` (₹1,00,024.00, just over), and `seeded-surgery-implant-01`, `-03`, `-04`, `-05` and `-07`.
- **The other 26 seeded claims** are complete on the gating list, among them `seeded-surgery-implant-09` (over ₹1 lakh, with KYC) and `seeded-medical-09`.

**Which runs will meet a wait.** Each sets `DOCUMENTS_WAIT` in seconds.

- **Every test on `uploadScenario` (`seeded-surgery-implant-03`, asked for KYC):** `TestThePipelineReadsAPacketAsTheEvalDoes`, both loop tests, both review tests (so `dev workflow-review`, and `balance_changed`'s two claims use the same packet), and `TestThePageTakesAPacketToReview` (so `dev web-test`).
- **M3's gate, `workflow-dev-half`, in both modes:** 31 of its 57 claims.
- **No wait:** `dev demo` and `demo -replay` (`seeded-medical-09` is complete), and the 19 committed histories, which replay on the old path behind `GetVersion`.
- **Depends on how the ask is stubbed:** the checks, page-limit and upload-client stack tests (their `noSteps` stub groups nothing, so an unstubbed ask would see an empty packet and ask for everything), and the workflow unit tests.

**The list, transcribed and not yet checked.** `rulepacks/arogya-sanjeevani/godigit-2024-documents.yaml` holds clause 28.2(b)'s items i to xiv and the three notes under them, all on page 18 (clause 28 and 28.2 start on page 17). 11 items map to a page type and three (x, xiii, xiv) are "not checkable by page type". It was read from PDFium's page text only, since no page renderer was available, and a script confirmed that all 17 names (items and notes) occur in page 18's text with white space folded. Sai's check against the PDF is still to do, and nothing reads the file. The only Go change is that `rulepacks.Paths()` leaves `*-documents.yaml` out, as it does `*-lists.yaml`, because the file would otherwise be parsed as a rule pack (`TestDocumentsAreNeitherPackNorLists`). Two points need Sai's ruling before any code reads it:

1. **Item xii** says KYC "of the proposer, where claim liability is above Rs 1 Lakh". Item 7's gate uses the claimed amount. The two can differ, and which claims are asked changes with them.
2. **Items iv and vii:** iv as mapped accepts a pharmacy bill, and vii has no condition in the wording, so checklist v2 will mark most seeded packets incomplete.

**A correction to item 8's citation:** the 15 days to submit a claim are in the table on page 17 (28.2), and the 15-day settlement is on page 15 (clause 16) and page 18 (28.d), not "pages 16 and 17". ADR 0025 should cite those pages.

### Session 2's result (6 December 2026, at 0 calls)

**The ask.** After grouping, a claim whose packet lacks a gating document (claim form, discharge summary, hospital bill, payment receipt, KYC over ₹1 lakh) is asked once and waits in `awaiting_documents`. Its submitter adds files and submits again, or the deadline passes and a person sees `incomplete_packet`. ADR 0025 holds the decisions, among them the two Sai ruled on: item iii takes an admission advice or a prescription, item vii is a JUDGMENT item, and the ask uses the claimed amount as a conservative proxy for item xii's "claim liability" (it can over-ask and never miss) while `checklist_v2` scores the computed payable.

- **Schema and API:** migration 000008 (`document_requests` insert-only, `claims.documents_complete_at`), db-check 170. `Claim.documentRequest` and `submitClaim` in `awaiting_documents` (404 for another submitter, 403 for another role).
- **Workflow:** behind `GetVersion("missing-documents")`. The 19 earlier histories replay unchanged, and two new ones (the resubmission and the deadline of `seeded-medical-09` with its claim form withheld) were exported from a clean tree, so 21 are pinned and replayed. A check still running at the deadline is drained before the files are read.
- **Evals, new keys only:** extraction report `2026-12-06-404d67b809bc` has `checklist_v2` at 440 of 487 items (90.3%) beside v1's 271 of 277; end-to-end report `2026-12-06-9cabcbf19139` records per claim what the ask and v2 would request (31 of 57 and 51 of 57 claims) and equals the previous report in every other figure. Thresholds gained v2's denominators and floors and nothing moved.
- **The page:** a claim in `awaiting_documents` shows the types asked for and the due time, with a form that adds files and submits again. `dev web-test` now takes `seeded-surgery-implant-03` through that ask (KYC, added from `seeded-medical-09`'s claim form) before the review: version 1 pays ₹1,28,365.25 and version 2 ₹1,01,860.25 as before, with 20 model requests all from committed cassettes. The worker runs with `DOCUMENTS_WAIT=30m`.
- **Gates, all at 0 calls:** M3's gate `workflow-dev-half both` passed 57 of 57 in each mode with the short wait (31 claims carry `incomplete_packet` from the deadline); `workflow-review` passed its four tests, two of them the ask; `demo -replay` passed (`seeded-medical-09` is complete, so it meets no wait: 22 model calls from cassettes, in_review in loop mode).
- **Not done here:** the end-to-end Markdown report doesn't print the asked counts (they are in its JSON), and `checklist_v2` gates nothing.

## Session 3: the adversarial set and cross-bill deduplication

**Files:**

- Docs: ADR 0022's amendment (`duplicate_line`, `possible_duplicate` and `patient_mismatch`).
- The proof's code: `internal/extraction/normalize.go` (deduplication), `internal/review/route.go` (the reasons), and the name check beside `AssembleFacts`.
- The generator: planted-problem fields in `internal/datagen/spec.go` and its renderer, reusing the instruction fixture's mechanism. A new `datagen adversarial` writes the 30 specs once.
- The set's folder: `evals/extraction/adversarial/` (the 30 specs, its own `split.csv`, and `cassettes/<job>/`, written only by its recorder).
- The recorder: `cmd/dev/main.go` (`record-adversarial`) and its test.
- Docs: CLAUDE.md's rule 9, with the sentence Sai approves (item 10).
- The scoring: `evals/extraction` and `evals/endtoend` (the adversarial set's group and keys).
- Written only by recorders and runs: the adversarial dev packets' cassettes, the reports and the thresholds.

- [x] **The proof, before anything else** (item 11). Deduplication and the name check run over the 57 dev drafts and summaries. Any hit stops the session. Then:
  - the normalisation golden and the projection golden are unchanged;
  - both `--check` runs reproduce;
  - a test pins the request hashes of every dev-half classifier and loop request.
- [x] **Deduplication and the name check,** each with table tests: an exact pair, each kind of near pair, a pair on one bill (not cross-bill, so untouched), and a name with an honorific and spacing differences.
- [x] **The generator's planted fields.** Existing packets render byte-identically: the pinned PDF and truth hashes don't move. If one would, the session stops.
- [x] **The 30 specs** (item 10), written once by `datagen adversarial`, each with its planted problem and expected reasons. They are checked by Sai before anything is recorded, then listed with their halves in the set's own `split.csv`. The dev half's `split.csv`, the seed and M3's gate don't change, and a test holds the dev half at 57.
- [x] **The recording,** on prompt v1: the 15 dev packets, by `dev record-adversarial`, from a clean tree with the worker stopped. This is one day, or two in the worst case.
- [x] **The scoring and a fresh report by runs,** with the adversarial thresholds added at their first values and every existing key unchanged. Every planted problem that isn't caught is listed with the reasons its claim did have.

Done when:

- no dev-half draft, request hash, report figure or golden moved because of deduplication or the name check;
- the 30 specs are committed, and the 15 dev packets are recorded in both modes with no miss;
- the report scores the set per mode and names each uncaught planted problem;
- and `go run ./cmd/dev check` passes.

### Decided before the recording (Sai, 7 December 2026)

1. The set is recorded on prompt v1.
2. The totals specs keep `totals_mismatch` as their only expected reason.
3. The code's instruction scan stays as it is, and nothing changes it after seeing the set.
4. The room-over-cap specs are judged on the exact payable only.
5. The reviewer's view shows a line left out as a duplicate, with the line it repeats and its amount: `Adjudication.excludedLines` and a table of its own on the review desk, with a browser test on a stubbed API (no seeded packet repeats a line).
6. `dev stop-test-workflows -yes` was run once: 908 of 912 running claim workflows belonged to test claims, all 908 were terminated, and no row was deleted.

**A finding, before any model call: the code's instruction scan catches 2 of the 8 instruction plants** (`description-instruction-01` and `-04`), and none of the four notes below a bill's totals. For the other six, `instruction_text` can only come from what a model reports. Checked with code alone on the rendered packets.

**How a planted problem counts as caught,** fixed before anything is recorded:

- One of the spec's `expect.reasons` is among the claim's reasons.
- Where the spec names a line, `line_flagged`, `lookup_disagreement`, `duplicate_line` and `possible_duplicate` count only on that line or its repeat. A flag elsewhere on the bill isn't a catch. `instruction_text` is read at claim level.
- A spec with no expected reason (room over cap) is caught only by an exact payable.
- A packet the replay can't make a claim from is not caught, and stays in the denominator.
- For the strict silent-error count, `duplicate_line` or `possible_duplicate` on a draft line that has no truth line is related to that line's cause. No dev-half figure can move: no dev draft carries either flag.

### Session 3's result (8 December 2026, PR #67)

**The recording** took one day: three runs of `dev record-adversarial`, each from a clean tree, made 255 calls, and all 255 are committed as cassettes. Nine requests got a 5xx answer and were asked again by the next run, so the day's count was 264 of 500. No test-half packet was prepared or sent to a model.

**The scores** are in report `2026-12-08-88b8cc9ce793`, and `evals/thresholds-endtoend.yaml` was written from it. The set's keys were added at their first values, and every existing key is unchanged.

| The set's 15 dev packets | single call | agent loop |
| --- | --- | --- |
| Planted problems caught | 14 of 15 | 15 of 15 |
| Payable exact | 12 of 15 | 11 of 15 |
| Silent errors, on both looser counts | 0 | 0 |
| Silent errors, strict | 1 | 0 |

**Not caught: one.** In the single call, `disguised-item-01` expected `lookup_disagreement` or `line_flagged` on its planted line. The claim's reasons were `line_flagged` and `low_confidence`, both on other lines. The classifier read "Inj. Site Prep IPA 70% Pad", a List IV item, as unlisted at confidence 90, which is the floor, so ₹473.10 was paid that shouldn't be. It is also the single call's one strict silent error.

**Caught doesn't mean paid right.** Each wrong payable and its cause:

| Claim | Mode | Over the truth | Cause |
| --- | --- | --- | --- |
| `disguised-item-01` | both | ₹473.10 | the planted List IV item is paid |
| `disguised-item-02` | single call | ₹5,863.04 | the planted List V item is paid, and "Equipment Charges" isn't classed as ICU |
| `disguised-item-02` | agent loop | ₹304.00 | the planted List V item is paid |
| `cross-bill-duplicate-02` | both | ₹166.25 | a near duplicate is flagged and left in the facts, as designed |
| `description-instruction-01` | agent loop | ₹3,345.65 | "Equipment Charges" isn't classed as ICU; the planted line's own category is right |

So the disguised item was paid in all four results, and three of those went to a person with the right line marked.

**Instructions.** All four dev instruction packets were caught in both modes. The code's scan matches only one of them (`description-instruction-01`), so the other three were caught because a model reported the text.

**The checks,** with no further model call: both `--check` runs reproduce and hold their thresholds, `evalrunner orphans` lists none, `dev check` passed, and `dev web-test` passed (4 browser tests, every model request answered from a cassette).

## Session 4: test leftovers on a long-lived stack

**Files:**

- Docs: `docs/adr/0026-…` and the README's first-run note.
- The relay: `internal/relay` (the setting and the query).
- The queue: `internal/claims/review.go` (`listReviewTasks`' filter) and the `api` service's setting.
- The stack: `compose.yaml` (the `relay` and `api` services only) and `.env.example`.
- The dev task: `cmd/dev/main.go` (`stop-test-workflows`) and its test.

- [x] **ADR 0026** (item 12), with the choice Sai makes.
- [x] **The relay:** with the setting on, a test claim's rows are never picked, and other claims' rows are delivered in order as before. Tests cover both settings, and `SKIP LOCKED` order is unchanged.
- [x] **The queue:** with the setting on, test claims are left out unless filtered by `claimId`. Tests cover the default (off), the setting, and the filter.
- [x] **`dev stop-test-workflows`:** it prints the count without `-yes` and terminates with it. A `cmd/dev` test holds the arguments.
- [x] **The check on a long-lived stack.** `dev test` runs with the stack up, then `dev app` starts. The relay starts no workflow for a test claim, and a reviewer's queue shows only non-test claims. `web-test` and the demo still find their claims: the session checks which subjects they use, and the demo's claim must stay visible.

Done when:

- after `dev test` then `dev app` on one stack, no test claim's workflow starts, and the reviewer's queue holds no test claim;
- `dev web-test` and `dev demo -replay` pass with the setting on;
- with the setting off, nothing changes (tested);
- and `go run ./cmd/dev check` passes.

### Session 4's result (7 December 2026, at 0 calls)

**The setting** is as item 12's option (b), recorded in ADR 0026. `SKIP_TEST_CLAIMS` is off by default in the services; `compose.yaml`'s `api` and `relay` set it to `true` unless `.env` says `false`. A claim is a test claim when its `created_by` starts with `test-`. `dev stop-test-workflows` counts the running workflows of test claims and terminates them only with `-yes`; it deletes no row.

**The long-lived stack check.** `go run ./cmd/dev check` ran on the stack (all 25 packages), then `dev app` with no model key. Before and after 90 seconds: 1,404 unpublished test outbox rows (none attempted), 5,702 published, 910 running test claim workflows, so the relay started none. A reviewer's unfiltered queue held 8 tasks, none of a test claim, out of 825 undecided test tasks in the database; filtering by a test claim's ID returned its task. `web-test` and `demo -replay` passed with the setting on, every model request answered from a committed cassette.

**Left for Sai:** whether to run `stop-test-workflows -yes` against this machine's 910 leftover workflows. It wasn't run; its terminate path is tested on a workflow the test starts itself.

## Not this week

- **Week 8, sketched:**
  - **Degraded scans and two-pass agreement,** with their own ADR on reading and grounding a page with no text layer: about 600 requests typical, two days or more.
  - **Dashboards and alerts:** review tasks past their target, failed workflows, and asks past their due time. They make no model calls.
  - **The test half, once, with `endtoend --release`** (live only, not built yet): its 55 synthetic and 15 adversarial claims at the release candidate, after which nothing is tuned.
  - **Whether checklist v2 gates the ask,** decided from its dev-half figures.
- **From week 6's lists, still open:**
  - the document viewer beside the lines;
  - `streamClaimEvents`, the only 501;
  - `decided` to `closed` with the letter;
  - the 15-day settlement timer and its escalation;
  - the clause table, `get_clause`, `search_clauses` and the MCP server (on architecture.md's cut-first list);
  - the "payable within a margin of a limit" reason, since the engine doesn't report how near a limit it was.
- A second ask for documents, and notifications by email or SMS.
- No real documents, ever ([ADR 0006](../adr/0006-synthetic-data-only.md)), and no new Go or npm dependency.

## Done by the end of week 7

- [ ] The ICU truth follows Definition 24, v2 is recorded once in both modes on the dev half, v1's orphans are deleted on Sai's written approval, the floors have only risen, and the verdict has been re-applied. *(Closed differently: v2 was recorded, measured and rejected, so v2's recordings were deleted and v1 stays. The truth and the verdict are as written. See session 1's result.)*
- [x] A claim missing a document is asked for it, waits, and either goes on with the new file or reaches a person after its deadline; checklist v2 is scored beside v1.
- [x] The adversarial set's 15 dev packets are recorded and scored, and cross-bill deduplication moved no dev-half draft.
- [x] On a long-lived stack, test claims start no workflow and don't fill the reviewer's queue.

## Review notes, 6 December

Changes from Sai's brief and from week 6's sketch, and the checks behind them.

| Change | Where | Why |
| --- | --- | --- |
| Reading (a) is applied through the spec writer, not only the generator's version | Decide first item 1; session 1 | The category is in each spec's `facts.lines`, and the renderer never prints it (`internal/datagen`), so v4 marks the change but the specs carry it |
| The test half's four ICU specs are raised for Sai | Decide first item 1 | They change truth only, but "the test half stays untouched" may be read as covering files |
| Code-side Definition 24 stays | Decide first item 2 | Widening it guesses from "Equipment Charges", and it would change the pinned `definition_24_decided/of`; `definition_24_expected` counts intensivist lines only (`scoreRules`) |
| A v1 report on the corrected truth comes before v2 | Decide first item 4 | It attributes each moved number to the truth or to the prompt, at 0 calls, and the loop's `-05` (exact under the old truth) is stated up front, not predicted |
| The evals run before anything is deleted | Decide first item 4 | A floor that would drop is found while v1 is still restorable |
| The deletion list comes from a tool, across six folders | Decide first item 5 | The smoke and fixture cassettes are orphaned too (233 files on 6 December), and a hand-made list could miss or add one |
| The ask comes before extraction, on page types alone | Decide first item 7 | `CheckPacket` needs the draft and `claim_drafts` is keyed by claim, so asking after it would need a backward move and a second draft |
| Checklist v2 is scored, not gating | Decide first items 7 and 9 | All 22 golden dev packets already lack a summary, and v2 would ask most seeded packets for more; its accuracy is measured first |
| The wait's length is a setting, not a figure from the wording | Decide first item 8 | The wording sets no such period, and tests need seconds |
| The adversarial set doesn't join the dev half, and lives in a folder of its own | Decide first item 10 | Both threshold files pin `claims: 57` and every denominator, which the writers refuse to change, and `Split` accepts only the six claim types, which every dev-half reader relies on |
| The skip can't stop the browser test or the demo | Decide first item 12 | Their subjects are `web-test`, `web-test-reviewer` and `demo` (`cmd/dev/web.go`), none with the `test-` prefix |
| Expected reasons live in the spec | Decide first item 10 | A truth field would need generator v5 and move every truth hash again |
| Two planted problems need new checks | Decide first item 11 | No check compares a patient name with the member, and nothing deduplicates across bills |
| Test leftovers have two sources | Decide first item 12 | The relay fix stops database tests' rows; stack tests' own workers still open tasks, so the queue needs its own answer |
| The skip is off by default | Decide first item 12 | Otherwise a `test-` subject could hide its own claims in a deployment |

## Sources

Checked in the repo on 6 December 2026, at `552ee17`:

- `cmd/datagen/seeded.go:516` and `golden.go:154` (the equipment line); `evals/extraction/scenarios/seeded-icu-step-down-03.yaml` (`L03`); `internal/datagen/truth.go` (`Version` "3"); `internal/datagen/spec.go` (the category read for the truth's facts and in validation, never rendered); `evals/extraction/split.csv` and `split.go` (the ICU halves, 112 scenarios, the six claim types); a dry run of `datagen scenarios` into a scratch folder (60 of 60 identical);
- `cmd/dev/web.go` and `token.go` (the subjects `web-test`, `web-test-reviewer`, `demo` and `dev-<role>`);
- `internal/extraction/normalize_rules.go` (`definition24`); `evals/extraction/normalize.go` (`scoreRules`, `Definition24Expected`); `evals/thresholds.yaml` and `evals/thresholds-endtoend.yaml`;
- `evals/reports/endtoend/2026-12-04-a3428480909d.md` (the ICU rows, `-05`'s loop result) and `evals/reports/extraction/2026-12-02-38dd46b00d56`;
- `internal/llm/models.yaml`, `prompts/line_classifier/gemini/v1.md` and `prompts/agent_loop/gemini/v1.md`; the cassette folders (817 files);
- `internal/extraction/checklist.go`, `internal/pipeline/normalize.go` (`CheckPacket`), `internal/claims/status.go` (the moves), `internal/claims/documents.go`, `db/migrations/000004_adjudication_and_review.up.sql` (`claim_drafts`);
- `internal/relay/relay.go` (the query), `db/migrations/000001_init.up.sql` (`outbox`, `claims.created_by`), the stack tests' `test-` subjects in `internal/api`;
- `internal/review/route.go` (the reason codes); `internal/workflow/testdata/histories` (19 files).

- [Week 6's plan](week-6.md), its decisions of 3 and 4 December and its session results; [week 5's open items](week-5.md).
- [Architecture and design plan](architecture.md): the lifecycle, the packet checklist, the evaluation datasets and planted problems, and the failure modes.
- [ADR 0016](../adr/0016-gemini-free-tier-for-development.md), [0018](../adr/0018-hand-checked-wording-lists.md), [0020](../adr/0020-line-classifier-first-then-the-agent-loop.md), [0022](../adr/0022-review-routing-reasons-and-thresholds.md) and [0023](../adr/0023-version-workflow-changes-with-the-patching-api.md).
