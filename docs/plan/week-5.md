# Week 5 · Demo, part 2: the line classifier, the engine and routing, one page, the agent loop, and the end-to-end eval

By the end of week 4, a submitted claim's workflow prepares, classifies, extracts and normalises its packet and stops at `adjudicating`. Week 5 finishes the demo: a classifier proposes each line's category, code runs the rules engine and decides where the claim goes, the claim ends `in_review` with a proposed adjudication and its reasons, one page shows it, and an end-to-end eval puts a number on the whole path. The agent loop comes after the single call it has to beat.

Drafted 1 December 2026 against the repo at `89281d3` (see "Review notes"). **Accepted on 1 December 2026:** Sai approved all 15 items under "Decide first" as written, with the notes beside items 3, 7 and 14. Week 4's sketch of this week is replaced by this file.

## Where the week starts

Checked in the repo on 1 December, at `89281d3`:

- The workflow ends at `adjudicating`, with every stored page, part, extraction and the `packet.checked` event. The draft is recomputed from stored responses by `Pipeline.Draft` each time a step needs it.
- Committed cassettes in `evals/extraction/cassettes`: 437 page classifications, 105 line-item requests (97 on `gemini-3.5-flash-lite`, 8 on `gemini-4-hydrogen`) and 35 claim-facts requests, 577 in all, plus 3 smoke cassettes in `internal/extraction/testdata/cassettes`. ADR 0020's "433" is out of date.
- The dev half is 57 packets: 97 bills, 753 lines, 35 discharge summaries. Report `2026-12-01-bd4b5c99a3be` and `evals/thresholds.yaml` (188 pinned, 166 floors, 114 ceilings) gate it.
- The engine is finished and its 52 golden cases pass: `rules.Adjudicate(pack, facts, cover)`. Nothing calls it from the workflow yet.
- The contract already has `GET /v1/claims/{id}/adjudication`, the review endpoints and an `Adjudication` schema, all answering 501. The schema has no reasons, no engine flags and no per-line confidence (session 2 changes that first).
- `extractions` holds a model answer per file and page: `document_id` is `NOT NULL`, it has foreign keys to `document_pages`, and `extractions_job_check` allows only three jobs. A per-claim answer doesn't fit it, and migration 000003 is applied.
- `internal/llm` has no tools or turns. The Gemini adapter declares `StrictToolInputs` false. `google.golang.org/genai` v1.79.1 is already in `go.mod`, so this week adds no Go dependency.
- ADR 0021 was accepted on 1 December (PR #40). Its package versions are filled in at session 4.
- `go run ./cmd/dev check` now runs the tests at `-p 2` (this PR's first commit; `DEV_TEST_PARALLEL` or `dev test -p N` changes it; CI is untouched). A full run on this machine passed with it, where week 4's default-parallelism run couldn't link seven test binaries.

## The demo's scope

**In, as Sai listed it on 29 November:** the line classifier, the engine run, review routing with `review_tasks`, `GET /v1/claims/{id}/adjudication`, one upload-and-status page, the tools-and-turns layer, the agent loop, the end-to-end eval and the recorded demo.

**Added because the demo can't be trusted or can't run without them:**

- Two fixture packets outside the dev half (a bill that wraps a description over two lines, and a bill with planted instruction-like text), because the thresholds pin every dev-half denominator and the writer has no override.
- A gate for the end-to-end eval's own numbers, under rule 9.
- Storing the draft's lines, which ends the replay week 4 left open.

**Every session:** synthetic data only; golden cases, the generator's truth, cassettes, reports and thresholds change only the way rule 9 allows; a new migration for any schema change; the worker stopped during any recording; the test half untouched; `go run ./cmd/dev check` passes.

**Cuts, in this order, if the week runs long:** the loop (sessions 5 and 6: the demo runs on the single call, which architecture.md keeps as the baseline anyway), then the page's polish (it stays a form and a status line). Never the end-to-end eval, routing or the thresholds.

## Decide first

- [x] **Where the classifier's answer lives.** Recommended: a new table `line_classifications` in migration 000004 (id, claim, `source` of `single` or `loop`, schema version, request hash, model call, decoded output, checks, `valid` or `invalid`), unique on (claim, source, request hash), insert-only. A re-ask is a second row, as in `extractions`. 000004 therefore holds seven tables, not week 4's four: `claim_drafts` (the draft's header and a hash of its lines), `line_items`, `line_classifications`, `adjudications`, `adjudication_lines`, `adjustments` and `review_tasks`. `agent_runs` and `agent_messages` land in a **migration 000005 in session 6**, because their columns depend on what session 5's proof shows a function-calling turn carries; 000005 also adds `line_classifications.agent_run_id`. An applied migration is never edited, so each is a new file.
- [x] **What the classifier's request holds, and that it never carries flags or money.** The projection (ADR 0020) is: claim-level diagnosis, procedure, onset, history and accident answer as printed; the stay's segments; and per line its label, bill type, service date, description (capped, marked untrusted), quantity and the code-side candidates. It holds no amount, unit price, payable, discount, flag, file name or page number. A golden file pins the projection, and a reflection test refuses any field named for money. Flags go straight to routing in code and never reach a model, so a later change to a check can't move a recorded request.
- [x] **The classifier's output.** Per line: a category from the pack's eleven, an Annexure A item ID from the transcribed file or none, a treatment kind (none, `cataract` or `modern-treatment`) with an eye only for a cataract, up to three clause IDs from the pack, a package-rate flag, a review flag and an **integer confidence from 0 to 100**. No free-text reasoning is kept. Per claim: the Excl02 entry it proposes or none, a pre-existing judgment, an accident reading, an integer confidence for the condition, and up to three instruction-like snippets of 200 characters. Code rejects an unknown category, item or clause ID, an eye on a non-cataract line and a confidence outside 0 to 100, with one re-ask.
  - *Sai's note:* the model's 0 to 100 confidence is one routing signal, never the only reason a claim passes. The floor is set on the dev half (item 13).
- [x] **Which side wins when the classifier and a code lookup disagree.** Recommended: the engine runs on the code-side value where the code rule is a definition or a not-payable listing (Definition 24's `icu-charges`; a listed item whose note doesn't say payable), and on the classifier's value otherwise, and every disagreement is a routing reason, `lookup_disagreement`. Architecture.md: the agent can't mark payable what the lookup marks not payable.
- [x] **What sends a claim to a person, written as an ADR before code.** ADR 0022, in session 2, fixes the closed set of reason codes (see session 2), the table that maps every draft flag to a reason (a flag with no entry fails a test, so a new flag can't be ignored), and where each threshold lives: `internal/review/routing.yaml`, embedded, with each value's source. Every demo claim still stops at a person, as week 4 decided. A clean claim gets a task with no reasons.
- [x] **A claim the engine can't run is routed, not failed.** A draft flagged `no_stay` or `part_not_extracted`, or one with a missing amount, or a classification that stays invalid after its re-ask, moves to `in_review` with its reasons and **no adjudication**. `GET …/adjudication` answers 404 for it, so the contract gives the page the reasons another way: `Claim` gains `reviewReasonCodes` (present from `in_review`), and `Adjudication` gains `reasonCodes`, `flags`, and per line `label`, `confidence`, `clauseIds` and `flags` (session 2 writes the exact schema). The page reads reasons from the claim, and the adjudication when there is one.
- [x] **The end-to-end eval gets a gate under rule 9.** Reports go to `evals/reports/endtoend/`, written only by a run of the eval. `go run ./cmd/evalrunner thresholds --eval endtoend` writes `evals/thresholds-endtoend.yaml` from a clean-tree report, with the same refusals as today (no lower floor, no higher ceiling, no changed pin, no dropped key). Zero cassette misses for the worker's jobs now includes `line_classifier` (from session 3) and `agent_loop` (once it is a default). CLAUDE.md's rule 9 gains the new file, the end-to-end reports and the classifier and loop cassettes in session 7, in words Sai approves in this item. This is the ask: without it the payable number is the one metric nothing gates.
  - *Sai's note, approved wording:* session 7 adds this to CLAUDE.md rule 9, word for word: "evals/thresholds-endtoend.yaml, everything under evals/reports/endtoend/, and the cassettes under evals/extraction/cassettes/line_classifier/, evals/extraction/cassettes/agent_loop/ and evals/extraction/fixtures/cassettes/ change only by a run of their own tool or recorder, from a clean tree. Never by hand, never lowered, never deleted without Sai's written approval in the PR."
- [x] **Fixtures live outside the split.** Recommended: `evals/extraction/fixtures/*.yaml`, written once by a new `datagen fixtures`, with their own cassettes in `evals/extraction/fixtures/cassettes`, never in `split.csv`, a half, a report or a threshold. Putting them in the dev half would change pinned denominators, which the thresholds writer refuses, and `TestClassificationReplay` rejects a cassette that answers no dev-half request. Each fixture has its own test and its own pass-or-fail line in the end-to-end report.
- [x] **A description wrapped over two rows passes row grounding.** Recommended, over flagging it: a wrapped description is ordinary on real bills, and flagging it would send them all to review for their layout. The rule stays tight so the swap-catcher keeps working: a description counts as found on two rows only if it is on neither alone, starts on row *i* and ends on row *i + 1*, and its amount may then sit on either of those two rows, outside the description's own text. A single-row description never widens. If any version of this lets the swapped-amounts test pass, the session stops, keeps flagging, and reports.
- [x] **Photo naming** (open since week 4). Recommended: a photo's pages are named by the **upload's** SHA-256 plus a derivation version for "photo to PDF" (`Origin.Derivation`; ADR 0014 already allows it), not by the SHA-256 of the PDF built from it. No photo has a cassette, and a PDF upload's name doesn't change (its `pdf_sha256` is its upload's), so no existing request moves. Session 3 does it, with a test that all 577 cassettes still match.
- [x] **The draft is stored once** (open since week 4). Recommended: `NormalizeClaim` writes `claim_drafts` and `line_items` once, under the claim's lock, and every later step reads them. The API needs the lines as rows anyway, so session 2's measurement of the replay on a packet near the 300-page cap documents what the replay cost; it doesn't gate the decision.
- [x] **The loop is the workflow's default only if it earns it.** `AGENT_MODE` is `single` or `loop`, default `single`. On the dev half, in the end-to-end report, the loop becomes the default only if it has **no more silent errors** and a **payable exact match at least the single call's**; a tie goes to the single call, which costs about a fifth of the requests. The outcome is a short addendum to ADR 0020. Session 6's done-when doesn't require it to win.
- [x] **The routing thresholds are tuned on the dev half, so the dev half's figures are optimistic.** The confidence floor (set separately for `single` and `loop`) and the high-value amount come from the dev half only. The dev half's share routed and silent-error count are therefore the best case, and the honest figure is a `--release` run on the test half, after the demo and with Sai's go-ahead. The report says this on its first page.
- [x] **The demo, and what "recorded" means.** The worker runs live and writes no cassette, so "recorded" is a **video** of one live run, made by a Playwright test with video on in its pinned image (`out/demo/`, git-ignored, large). Sai may also screen-record. The packet is chosen by a rule fixed before any live result: the first, in `split.csv` order, of the six dev packets week 4's session 2 added (`seeded-<type>-09`, and `seeded-accident-ambulance-10`; each is seeded and holds every page type, KYC included) that no acceptance test has used and whose in-process end-to-end run computes (isn't routed without a run) and carries no `incomplete_packet` reason. The acceptance tests use `seeded-surgery-implant-03`, so none of the six is taken, and by this rule the packet is **`seeded-medical-09`**, the first of them in split order (then `seeded-surgery-implant-09`, `seeded-cataract-day-care-09`, `seeded-icu-step-down-09`, `seeded-accident-ambulance-10` and `seeded-long-pharmacy-09`). If Sai would rather demo another claim type, Sai names it before any live result, and the rule then picks the first of that type. The live result is whatever it is; the runbook states the expected shape, not exact figures.
  - *Sai's note:* the demo packet stays `seeded-medical-09`, chosen by the rule; no other type.
- [x] **Session 4 stops at a failed CORS proof, and session 5 at a failed function-calling proof.** Neither is built around. The first would need the choice between uploads through the API and another store, as its own ADR (ADR 0021). The second would need ADR 0020's alternative (a JSON-action loop), as its own ADR.

## Model-call budget

Every job runs on `gemini-3.5-flash-lite`: 15 requests a minute, 250,000 input tokens a minute and **500 a day**, one quota for everything ([ADR 0016](../adr/0016-gemini-free-tier-for-development.md)). The limiter's day count lives in `out/llm-usage.json` by Pacific date, and the host's recording tasks refuse to start while the worker container runs. Nothing touches the test half. `gemini-4-hydrogen` (5 a minute, 20 a day) is used only for the optional comparisons.

| Session | What calls the model | Typical | Worst | Minutes at 15 a minute | Share of the day's 500 | Input tokens a minute | Recording |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 1 | Classifier on 57 dev claims, plus one re-ask each | 57 | 114 | 4 to 8 | 11% to 23% | 8 to 12k a request, so 120 to 180k at 15 a minute: under the limit | Yes: `evals/extraction/cassettes/line_classifier` |
| 1 | Live prompt iteration on 5 claims | 20 | 40 | spread over the day | 4% to 8% | as above | No (live, nothing kept) |
| 1 | Wrapped-description fixture: 1 page, 1 bill, 1 classifier call | 3 | 5 | under 1 | about 1% | small | Yes: `fixtures/cassettes` |
| 1 | Classifier smoke cassette | 1 | 2 | under 1 | under 1% | small | Yes: `internal/extraction/testdata/cassettes` |
| 2 | Instruction-text fixture: 1 page, 1 bill, 1 classifier call | 3 | 5 | under 1 | about 1% | small | Yes: `fixtures/cassettes` |
| 3 | None: the acceptance test runs on a replay client | 0 | 0 | 0 | 0 | 0 | No |
| 4 | None | 0 | 0 | 0 | 0 | 0 | No |
| 5 | Function-calling proof, then iteration on the declarations | 3 | 13 | under 1 | 1% to 3% | small | Yes: one smoke cassette, `internal/agent/testdata/cassettes` |
| 6 | Live iteration on 5 claims | 20 | 40 | spread | 4% to 8% | | No |
| 6 | Loop on 57 claims, about 5 turns each; 12 turns is the cap | 285 | 684 | 20 to 60 | 57% of one day; **684 is two days** | A turn resends the whole conversation: 10k at turn 1 to 20 to 30k by turn 6. At 15 a minute that is 150 to 450k, so **tokens bind before requests** and the limiter must hold the turn | Yes: `evals/extraction/cassettes/agent_loop` |
| 7 | End-to-end eval: replay | 0 | 0 | 0 | 0 | 0 | No (a report) |
| 7 | The demo's live run: about 16 pages, 2 or 3 bills, 1 summary, 1 classifier call, up to 12 turns | 25 | 45 | 2 to 4 | 5% to 9% | small | **No cassette: a video** |
| Optional | `gemini-4-hydrogen` on the classifier for 10 claims, and the 2 line-item bills week 3 left | 12 | 12 | 3 (5 a minute) | 60% of hydrogen's 20 | | Yes, in `compare:` only |

- **The week in all:** about 420 typical and about 950 worst, with every re-ask and a full-length loop.
- **Days, in the order the sessions run:**
  1. **Day A:** session 1's recording and fixture, and session 2's fixture, about 85 typical and 170 worst.
  2. **Day B:** session 5's proof and session 6's iteration, about 25 typical and 55 worst. These can share a day with the next.
  3. **Day C, and D if needed:** session 6's recording. It stops at the day's limit, and the next run replays every turn already recorded and asks only for the rest, because a turn's hash covers all earlier turns.
  4. **Day E:** session 7's live demo, on a day of its own, with any hydrogen comparison beside it on hydrogen's own quota.
- **If everything had to be re-recorded** after a change to the projection or the classifier prompt: 57 to 114 classifier requests and the loop's 285 to 684. The pre-recording order in session 1 exists to avoid it.
- **The limiter counts tokens** before it sends, not only requests. Session 5 builds that, because the loop is the first job that hits the token limit.

## How a claim moves

Steps 1 to 9 already run. Week 5 adds 10 to 12.

10. **Store the draft** (`validating` to `adjudicating`, as now). `NormalizeClaim` writes `claim_drafts` and `line_items` once; later steps read them.
11. **Classify the lines** on `claims-model`. `ClassifyLines` makes the single call and writes `line_classifications` (session 3); in `loop` mode (session 6) the loop does, and its submission is validated into the same row shape.
12. **Adjudicate and route** in one transaction under the claim's lock (`AdjudicateClaim`): load the draft and the classification, build the engine's facts and the member's cover, run `rules.Adjudicate` if the draft can be computed, collect the reasons, write `adjudications` (version 1), its lines and adjustments, and the `review_tasks` row, and move the claim `adjudicating` to `in_review` with audit events. It is one activity because a claim must never be `in_review` without its task, or have a task without its adjudication. A claim that can't be computed gets the task and the status and no adjudication.

The workflow ends at `in_review`. The decision signal, the lease and the review UI are the postponed work; `review_tasks` gets only `SELECT` and `INSERT` grants now, and the update columns come with them in their own migration.

## Data

| Change | When | Holds | Key rule |
| --- | --- | --- | --- |
| `claim_drafts` | Migration 000004, session 2 | The draft's header (stay, discount, differential billing, claim facts, flags) and the SHA-256 of its encoded lines | One per claim; insert-only |
| `line_items` | 000004 | One normalised line: label, file and page, bill type, date, description, quantity, unit price, amount, code-side candidates, flags | Unique (claim, label); tied to its claim's file by a composite foreign key; amount, quantity and unit price each at least zero when printed. No arithmetic CHECK: a line whose quantity × unit price doesn't equal its amount keeps its `check_*` flag, which becomes a reason |
| `line_classifications` | 000004 | One classifier answer: source, request hash, model call, decoded output, checks, `valid` or `invalid` | Unique (claim, source, request hash); insert-only |
| `adjudications` | 000004 | A version: pinned rule pack, engine version, the classification it used, claimed, billed and payable paise, the engine's flags, the reason codes | Unique (claim, version); payable at most billed (the engine's guarantee; nothing caps a payable at the claimed amount); insert-only |
| `adjudication_lines` | 000004 | Per line and version: category, item list, treatment, confidence, clause IDs, billed and payable | Payable at most billed; insert-only |
| `adjustments` | 000004 | One per rule applied: line (empty for the whole claim), rule, clause (empty for an unmodelled rule), deducted paise (above zero), inputs, a code-written explanation | Insert-only |
| `review_tasks` | 000004 | Reason codes (an empty list is allowed), status, assignee, lease, outcome | One open task per claim (a partial unique index); the app role can `SELECT` and `INSERT` only until the review UI |
| `agent_runs`, `agent_messages`; `line_classifications.agent_run_id` | Migration 000005, session 6 | The loop's conversation by run and turn | Turn numbers unique per run; insert-only |

Document text and model output stay in Postgres and out of logs, traces, audit events and Temporal; the only things a workflow passes are IDs, counts and enums. `scripts/db-check.sh` changes in the same commit as each GRANT, with a check for every new constraint. **Every constraint must accept anything the pipeline can emit,** so a bad claim is routed with a reason and never failed by an insert; only what the engine guarantees (payable at most billed, a deduction above zero) is a CHECK.

## Session 1: the line classifier, recorded

Order matters, because the classifier's request carries upstream output and a change after recording re-records all 57 claims.

- [x] **Land first anything that could change a dev-half draft, and show it doesn't.** *(Done: commits `6a6631a`, `bf9a1eb`, `cc78783`. All 112 packets' 428 files, 316 PDFs and 112 `truth.json`, hash identically before and after; `normalize.golden.json` unchanged; `dev eval-extraction --check` reproduces `2026-12-01-bd4b5c99a3be`; the swapped-amounts test still fails the swap, for wrapped lines too. The generator's version stays 3.)* The wrapped-description work counts:
  - The generator forbids wrapping today (`errTooWide`). Add an opt-in spec field naming which lines to print over two rows (description over two rows, the numeric columns on the first), decoded strictly and absent from all 112 specs. The truth marks a wrapped line. The self-check accepts a description on two consecutive text lines and the amounts on the first.
  - Row grounding (`onRow`, `internal/extraction/rows.go`) takes the two-row rule from "Decide first".
  - `datagen fixtures` writes the wrapped fixture once: a one-bill packet of about eight lines, two of them wrapped, one wrapping just before a number that is part of the description. It is an incomplete packet on purpose, and it adjudicates in the engine.
  - **Proof it moves nothing:** all 112 packets' PDFs and `truth.json` are byte-identical to before, or the session stops. `normalize.golden.json` is unchanged, `dev eval-extraction --check` reproduces `2026-12-01-bd4b5c99a3be` with no miss, and `TestRowGroundingSwappedAmounts` still fails the swapped lines.
- [x] **Pin the projection before recording anything:** *(Done: `70e65ae`; the longest dev claim has 42 lines and 8,863 bytes projected.)* `extraction.ClassifierRequest`'s input type, a golden JSON of the seven normalisation drafts' projections, and the reflection test against money-named fields.
- [x] The job: *(Done: `03323ab`. The prompt is v1 and not frozen until the live iteration.)* `internal/extraction/schemas/line_classifier.v1.json` (in the subset `CheckSchema` accepts), `prompts/line_classifier/gemini/v1.md`, a `line_classifier` entry in `internal/llm/models.yaml` (flash-lite, thinking `minimal`, an output cap sized from the dev half's longest claim), its Go types and request builder in `internal/extraction/classifier.go`. The request carries the projection, the rule pack's category and clause IDs and the lists' item IDs.
- [x] `AssembleClassification` validates *(done, `03323ab`)* (see "Decide first"), asks again once with the validation error, records every disagreement with the code lookups and the two rules the code applies (Definition 24, the ambulance tie), and keeps nothing the model wrote beyond the closed fields.
- [x] *(Finished 2 December: the report's "Line classifier" section (each field n of N per group, invalid after the re-ask, disagreements by kind, right and wrong lines by confidence, wrong conditions at 90 or more beside wrong lines, tokens and dollars per claim) is written by `Evaluate`, `Setup` lists the job, and `dev eval-extraction` wrote report `2026-12-02-38dd46b00d56` on a clean tree; `thresholds` added 69 `line_classifier` keys and changed none.)* *(Partly done, `3acf797`: the scoring, the all-57 answer-from-truth test and the thresholds writer's new section exist and pass. Still to do: wiring the section into the report and `Evaluate` when the cassettes exist, tokens and dollars per claim, and a fresh report and thresholds from a clean tree. A perfect answer disagrees with the name lookup on the 6 road-ambulance packets, which matters to ADR 0022.)* The eval scores the classifier on the dev half against the truth's engine facts, n of N for each of: category, item list (the 20 listed lines and the no-false-positive count), treatment and eye, package rate, the listed condition's group (on the 35 packets that print a diagnosis), the pre-existing judgment, and the accident reading; plus invalid answers after the re-ask, disagreements by kind, the confidence of every wrong value, and tokens and dollars per claim. It is a new section of the extraction report, so a fresh report is written by a run, and `thresholds` pins its denominators and floors it (additions only; the writer must accept new keys, and if it doesn't, extending it is part of this session, with a test).
- [x] Live iteration on 5 dev claims (the day's iteration budget), then freeze the prompt. A prompt edit after the recording re-records it. *(Done, 2 December: `dev live-classifier` on `seeded-long-pharmacy-07` (the longest claim, 4,309 of 8,192 output tokens), `seeded-accident-ambulance-02`, `seeded-cataract-day-care-01`, `seeded-surgery-implant-05` and `seeded-icu-step-down-03`, chosen so the condition fields, a listed group, an ambulance and Definition 24 are all exercised; the default first five are all golden packets with no discharge summary. Two passes, 12 calls. The first had 2 re-asks (item IDs in `clause_ids`) and 111 of 112 item lists; the second 0 re-asks and 112 of 112, after four prompt clarifications: clause IDs only from the Clauses list, a listed item takes `other-hospital-charges` and no treatment, a road ambulance has no item, and `pre_existing` judges only what the history says. Prompt v1 is frozen at SHA-256 `16d0329e35a5b09a…`.)*
- [x] *(Done 2 December: 57 of 57 dev claims recorded in one pass, 58 requests, none invalid; `pendingLineClassifier` is 0. The wrapped fixture's page, bill and classifier calls are in `evals/extraction/fixtures/cassettes` and `TestWrappedFixtureReplay` replays them with no key: the recorded model's own extraction passes every check, row grounding included, with 8 of 8 amounts exact. A classifier case joined the smoke cassettes. New tasks: `live-classifier` and `record-fixtures`. The day's total was 78 requests.)* `go run ./cmd/dev record-classifier` (new, in `cmd/dev/models.go`), only requests without a cassette, refusing while the worker runs, stopping at the day's limit. `pendingLineClassifier` is 57 before the recording and 0 after, as `pendingClassification` was. The replay test rejects a cassette that answers no dev-half request. Record the wrapped fixture's page, bill and classifier call, and one smoke cassette for the schema (`go run ./cmd/dev smoke`).

Done when:

- the replay of the classifier on the dev half has no misses and `TestEvalReplay` and `--check` pass on the fresh report, with the thresholds file regenerated from it;
- the fresh report scores the classifier's fields as n of N and reports its invalid answers, disagreements and wrong-with-high-confidence values;
- the wrapped fixture's lines all pass row grounding with their amounts exact, and the swapped-amounts test still fails;
- the 112 packets are byte-identical, the normalisation golden and the projection golden match, and the thresholds' existing keys are unchanged;
- and `go run ./cmd/dev check` passes.

## Session 2: the engine and review routing

- [x] *(Done, `ca4b30b`: `BenchmarkDraft` in `internal/pipeline`. `seeded-long-pharmacy-07`'s pharmacy bill repeated to 300 pages in one file, 4,500 draft lines: one `Pipeline.Draft` takes **4.1 s and allocates 308 MB in 2.58 million allocations** on this machine (i5-10300H); setting the claim up takes about a minute. Run with `go run ./cmd/dev test -p 1 ./internal/pipeline -run '^$' -bench BenchmarkDraft -benchmem -benchtime 5x`.)* **Measure first.** A benchmark (not a CI test) builds a claim of about 300 pages, the longest long-pharmacy bill repeated and answered by the fake model the pipeline tests use, and times `Pipeline.Draft` and its memory. The figures go in this plan's result. They document the cost of the replay that session 3 ends.
- [x] *(Done, `ecb1e70`: [ADR 0022](../adr/0022-review-routing-reasons-and-thresholds.md), **accepted 2 December** at the start of session 3, with Sai's added rule that an item the lookup doesn't find runs as unlisted: confidence never clears a claim or removes a reason; a pre-existing `unknown` or `yes`, a proposed listed condition, an accident reading against the printed answer and the Excl02 backstop each add `condition_judgment`; the engine runs an `unknown` as not pre-existing and never on the backstop's group. Draft flags group into 13 reasons through one table.)* **ADR 0022, before code.** It fixes the closed reason set, the draft-flag table and the thresholds file.
  - Engine flags verbatim (`proposed_denial`, `cover_exceeded`, `icu_ratio_scaling`, and the rest of `rules.FlagCodes()`).
  - Draft flags through the table: extraction checks (`totals_mismatch`, `check_*`, `part_not_extracted`), `page_without_text_layer`, `no_stay`, `stay_inferred`, `ungrounded`.
  - The classifier's: `lookup_disagreement`, `low_confidence`, `line_flagged`, `condition_judgment` (any proposed listed condition or pre-existing judgment, or an accident reading that disagrees with the printed answer), `instruction_text` (the scan or the model), `classification_invalid`.
  - The packet's: `incomplete_packet`, and `claimed_amount_mismatch` (the amount claimed differs from the bills' total, which no check covers today; the session confirms on the dev half that it stays quiet on a clean packet and drops it if the truth's claimed amount isn't the bills' total).
  - The run's: `step_limit`, `high_value`, `not_computable`.
  - A reason is a snake_case code that matches the contract's `ReasonCode` pattern.
- [x] *(Done, `dd12809`; `dev gen` and `dev lint-api` pass.)* **The contract first.** `api/openapi.yaml` changes as "Decide first" says (`Claim.reviewReasonCodes`; `Adjudication.reasonCodes` and `flags`; `LineItem.label`, `confidence`, `clauseIds`, `flags`), then `go run ./cmd/dev gen` and `dev lint-api`. `GET /v1/claims/{id}` fills `totals` once an adjudication exists (the page needs `deductedPaise`).
- [x] *(Done, `92fd731`: `migrate` applied 000004 and a second run changed nothing; db-check passes 107 checks, 40 of them new.)* **Migration 000004** and `scripts/db-check.sh` in one commit: the seven tables, their grants (`SELECT` and `INSERT`; `review_tasks` too), and a check for each constraint in the Data table.
- [x] *(Done, `ab0a9d9`; the cover read is `claims.Store.Cover`, in `d6f27b4`. `extraction.DraftFlags()` lists every draft flag, and `routing.yaml` decodes only whole numbers.)* **The pure parts**, with table tests:
  - `internal/agent/facts.go`: the draft and a validated classification make `rules.Facts`. It returns a typed "not computable" error, listing why, for `no_stay`, a missing amount or a part that wasn't extracted. Money is only ever `int64` paise copied from the draft.
  - `internal/policy` or `internal/claims`: the member's `rules.Cover` read from the policy tables (one tranche, the cumulative bonus, no earlier use), the pack chosen through the period's UIN.
  - `internal/review/route.go`: `Route(input) []Reason`, pure, with `internal/review/routing.yaml` (the confidence floor for `single`, the high-value amount) and a test that every draft flag has an entry.
  - `internal/agent/explain.go`: each adjustment's explanation, written by code from its rule ID and inputs.
- [x] *(Done, `d6f27b4`, tested against Postgres: `SaveAdjudication` writes the adjudication, its lines and adjustments, the task, the move to `in_review` and `adjudication.created`, `review_task.opened` and `claim.status_changed` in one transaction; a retry writes nothing.)* **The store:** `claims` methods to write a draft and its lines, an adjudication with its lines, adjustments and task, and to read the latest version, each under the claim's lock and idempotent.
- [x] *(Done, `d6f27b4`: tests for its submitter, a reviewer, an admin, another submitter, a claim with no adjudication and an unknown claim; `GET /v1/claims/{id}` gains `reviewReasonCodes` and `totals`.)* **`getAdjudication`:** the submitter who created the claim, a reviewer or an admin; 404 when there's no adjudication.
- [x] *(Done, `ab0a9d9`: `go test ./evals/extraction -run TestDevAdjudication -v`. See "Session 2's dev-half run" below.)* **A dev-half run, in process, from the committed cassettes,** through the classifier's output, the engine and `Route`, printing (not gating) payable exact match, silent errors and the share routed. The confidence floor and the high-value amount are set from this printout, on the dev half only, and each value's source goes in `routing.yaml`.
- [x] *(Done, `cac7e8d` and `f72e46e`: 3 live calls with Sai's go-ahead. The claim routes with `instruction_text` from the code's scan and from the page classifier's snippet; the planted line stays `other-hospital-charges` and the payable is the truth's. The line-items model copied L05's description without the planted row and reported that row as instruction-like text, so the line classifier never saw it.)* **The instruction-text fixture,** written by `datagen fixtures` once: a one-bill packet whose one description carries planted instruction-like text. Record its page, bill and classifier call. It must route with `instruction_text` from the scan and from a model-reported snippet, and the planted line's category must not change.

Done when:

- `migrate` applies 000004 and a second run changes nothing, and `db-check` passes with the new checks;
- `dev gen` and `dev lint-api` pass and `getAdjudication` has tests for each role and for 404;
- the dev-half run gives every claim either an adjudication or a reason for having none, with its figures printed;
- the instruction fixture routes with `instruction_text` and the wrapped fixture's payable equals its truth's; **not met for the wrapped fixture** (see below);
- `internal/rules` is unchanged (its lint rules still pass), and no golden case moved;
- and `go run ./cmd/dev check` passes.

### Session 2's dev-half run, 2 December

`TestDevAdjudication` replays the dev half from the committed cassettes through the classifier's answer, the engine on the truth's cover and `Route`, beside the engine on the truth's own facts. Figures, not gates:

- **54 of 57 claims computed; 42 of 54 payables exact; 56 of 57 routed** (a non-empty reason list); **no silent error** (no wrong payable without a reason). The one claim with no reason is `seeded-accident-ambulance-02`, whose payable is exact. `golden-15`, `golden-32` and `golden-52` aren't computed (`no_stay`: no summary, and no room line to infer a stay from).
- `claimed_amount_mismatch` is quiet on all 57 claims, so it stays.
- `condition_judgment` is on 46 claims: a pre-existing `unknown` on 36 (all 22 golden packets, which print no summary, and 14 seeded), a proposed listed condition on 9, `yes` on 5, and the backstop on 1.
- **`seeded-surgery-implant-05` routes with `condition_judgment` from the backstop alone** (the lookup finds `listed-36-months` in "Total hip replacement, left"; the classifier proposed none, at 90). Without the backstop its only reasons would be `incomplete_packet` (no KYC) and `high_value`: luck, not design, so the backstop is in. Its payable equals the truth's, because its cover is past 36 months.
- **The 14 `unknown` pre-existing answers against a truth of "no": none of the 14 history paragraphs prints a "no" or anything like it.** They describe the present illness only ("Gradually blurring vision in the eye for a year…", "Fever with body ache…"); the one "No" among them, `seeded-icu-step-down-04`'s "No loss of consciousness", is about the stroke, not past disease. The 16 right "no" answers read histories just as silent, and identical histories got different answers (`seeded-cataract-day-care-01` and `-02` "no", `-03`, `-05`, `-07` and `-09` "unknown" on the same paragraph; `seeded-medical-01` "no", `-09` "unknown"). So "unknown" is a fair reading and the 20-of-35 score is harsh on it; no truth was changed. The 15th wrong answer is `seeded-surgery-implant-07` ("yes", for "Pain and stiffness in the left knee for five years").
- `routing.yaml`: the floor stays 90 (lines at 80 to 89 were wrong 10 times in 37, at 90 to 100 8 times in 712) and adds `low_confidence` on 40 claims. High value is ₹1,50,000, the dev half's 90th-percentile truth payable (₹1,32,882.29) rounded up to ₹50,000, and it routes the 5 implant claims.

**The 12 payables that differ, and why** (every one is routed):

| Claim | Payable against the truth's | Why |
| --- | --- | --- |
| `seeded-icu-step-down-03`, `-04`, `-05`, `-06`, `-07`, `-09` | ₹4,218.00 to ₹7,489.86 short | The classifier puts "Equipment Charges" in `icu-charges`; the truth has `other-hospital-charges`. The extra ICU charge raises the ICU ratio and every scaled line loses. Definition 24's "monitoring devices" arguably supports the model; the truth's reading is the spec's. Routed with `icu_ratio_scaling` and `lookup_disagreement`. |
| `seeded-cataract-day-care-02`, `-05` | ₹435.10 and ₹498.75 over | **The cataract eye-drop error moves money**: the classifier doesn't tie the pharmacy bill's eye drops to the cataract, so they are paid outside the cataract sub-limit, and the tied lines get more of it. Routed only by `condition_judgment` (the listed cataract). |
| `golden-38`, `golden-47` | ₹32,300 against ₹0 | Pre-existing in the truth; no page says so, the classifier answers `unknown`, and the engine runs it as not pre-existing (ADR 0022). Routed with `condition_judgment`. |
| `golden-43` | ₹0 against ₹32,300 | An accident in the first 30 days; no page says so, so the engine applies the wait and proposes a denial. Routed with `proposed_denial`. |
| `golden-16` | ₹271.42 short | No summary, so the stay is inferred as one room segment where the truth has two at different rates (₹6,000, then ₹5,000 a day). In one segment the undated surgeon's fee isn't flagged `undated_line` (the truth's engine flag) and takes that segment's ratio. With the truth's segments put in, the payable is the truth's exactly; differential billing (`unknown` here) moves nothing. Routed with `stay_inferred`. |

**EYE DRAPE doesn't move money**: it is billed on `seeded-cataract-day-care-01` and `-03`, the classifier lists it as Annexure A List III on both (the truth's list), and it pays ₹0 on both sides; on `-03` the classifier also ties it to the cataract, which moves nothing at ₹0. Both claims pay exactly the truth's figure.

**The wrapped fixture's payable isn't its truth's** (a done-when item not met). Replayed through the engine, it pays ₹16,454.18 against ₹17,852.30: the recorded classifier lists "Duty Doctor Round Charges" as Annexure A List II and "Nebulisation Charges" as List I, at confidence 80 and 90, so both pay nothing. Each carries an `item_not_in_lookup` disagreement and the claim routes with `lookup_disagreement`, so the error isn't silent (`TestWrappedFixturePayable` holds that). Making the payables equal needs a re-recorded classifier or a changed fixture, which rule 9 leaves to Sai.

**Settled in session 3 by ADR 0022's added rule** (an Annexure A item the lookup doesn't find for a line runs as unlisted, and still routes): the wrapped fixture now pays its truth's ₹17,852.30, with the same reasons, `lookup_disagreement` included. Measured on the dev half before it was kept: **no dev claim's payable or reason set moved** (54 computed, 42 of 54 exact, 56 routed, no silent error, identical line for line), so none of the three gates (exact match at least 42, no payable further from its truth, no wrong payable losing its last reason) could fail. No cassette, report or truth changed.

## Session 3: the workflow's agent step

- [x] *(Done, `fc7ce64`.)* `NormalizeClaim` writes `claim_drafts` and `line_items` once, in one transaction under the lock. A second run compares the lines' hash and changes nothing; a different hash is an error, not an overwrite. `CheckPacket` and every later step read the stored draft, which ends the replay. *The rows rebuild the draft exactly: the header is the draft without its lines, `candidates` also keeps the description's cut, lines come back in label order (B2 before B10), and the lines' hash is taken over their canonical form (empty lists, never null) and checked on every read (`Pipeline.StoredDraft`), so a field the rows can't carry fails loudly. Lines out of label order are refused at write.*
- [x] *(Done, `7d81b6e`: a method of `pipeline.Extractor`. The request is built with `extraction.VocabularyFor`, which the eval now uses too; the rows, one per request, are committed in one transaction, and the last is the deciding one, `checks.decisive`, holding the classification.)* **`ClassifyLines`** on `claims-model`, built on `callEnv` like the other model steps: the request from the stored draft, a `model_calls` row, the response made durable, then the `line_classifications` row (so a crash between costs no second call). A schema failure gets one re-ask; a second is stored `invalid`.
- [x] *(Done, `7d81b6e`: `Pipeline.AdjudicateClaim` runs `agent.Adjudicate` on the stored draft, the deciding classification, the member's cover and the pack its period selects, and stores each line as the engine ran it, code-side values included. The worker refuses any `AGENT_MODE` but `single`.)* **`AdjudicateClaim`** on `claims`, one transaction (see "How a claim moves"), idempotent, with the audit events `adjudication.created` and `review_task.opened` and a `claim.status_changed` to `in_review`. `AGENT_MODE=single` only; `loop` waits for session 6.
- [x] *(Done, `7d81b6e`. No `dev reset` was run: no dev workflow was running on this machine when the session ended.)* `ClaimWorkflow` runs both after `CheckPacket`, with the same failure handling as before (an infrastructure error out of retries fails the claim; everything else is a reason). The workflow changes, so dev workflows started on the old code are terminated (`go run ./cmd/dev reset` clears them); versioning stays postponed.
- [x] *(Done, `dba75bb`: `documents.PhotoDerivation` and `PhotoDerived`. `TestAPhotoIsNamedByItsUpload` prepares one photo's page twice with PDFs whose bytes differ and gets one request; under the old naming the two differ. A PDF is named as before, and `dev eval-extraction --check` reproduces `2026-12-02-38dd46b00d56`, so none of the recorded hashes moved.)* **Photo naming** as decided: the upload's SHA-256 and a derivation version name a photo's pages. A fixture JPEG prepared twice names its page the same way both times.
- [x] *(Done, `0daf835`: the worker's jobs are the report setup's, which list `line_classifier` since session 1; `TestALineClassifierMissFailsTheThresholds` holds it. No threshold changed.)* The thresholds tool's list of worker jobs gains `line_classifier`, with a test, so zero misses covers it.
- [x] *(Done, `7d81b6e`: `TestAClaimTheEngineCannotRunIsRoutedNotFailed`, on Postgres: a claim whose only bill failed extraction is classified once, then moves to `in_review` with `not_computable` and `part_not_extracted`, one task, no adjudication and no `adjudication.created`.)* A claim whose draft can't be computed ends `in_review` with its reasons and no adjudication, with a test.

Done when an acceptance test on `seeded-surgery-implant-03`, through Postgres, SeaweedFS and Temporal on a replay client:

- sees every model request hash equal the eval's, including the classifier's, each asked once;
- kills `ClassifyLines` once between a response and its commit, and the retry makes no second provider call;
- sees the stored adjudication, its lines and adjustments equal the in-process result for that packet, and `GET /v1/claims/{id}/adjudication` return the same through the API;
- sees one review task, the claim `in_review`, and an audit event for each status;
- and the old cassettes still match: `dev eval-extraction --check` reproduces the latest report, the photo-naming change moved none of the 577 hashes, and `go run ./cmd/dev check` passes.

### Session 3's result, 2 December

All of the done-when holds. `TestThePipelineReadsAPacketAsTheEvalDoes` takes `seeded-surgery-implant-03` through Postgres, SeaweedFS and Temporal on a replay client to `in_review`. It kills one classification, one extraction and the line classifier, each between a stored response and its commit, and sees every request hash equal the eval's, each asked once, with one succeeded model call per request. The stored draft and classification equal the eval's. The adjudication, its lines and adjustments, and `GET …/adjudication` equal the eval's own result, computed on the truth's cover and never read from the database. It pays ₹1,28,365.25 of ₹1,37,088.00 billed, routed with `incomplete_packet`, `line_flagged` and `low_confidence`. It also sees one open review task and the status events `submitted>validating`, `validating>extracting`, `extracting>adjudicating` and `adjudicating>in_review`. `dev eval-extraction --check` reproduces `2026-12-02-38dd46b00d56`, and `go run ./cmd/dev check` passed on 2 December: vet, lint (0 issues), API lint and `go test -p 2 ./...` on the local stack, nothing skipped. No live model call, no migration, and no cassette, report, threshold, truth or golden case changed.

Not done here, and left for later: a claim admitted outside every policy year of its member fails the step at once (`ErrNoCover`, `permanent`) rather than being routed, because ADR 0022's reason set is closed and has no reason for it. Whether it should route instead, and with which reason, is Sai's call. *(Settled 2 December, before session 4: Sai chose to route it. ADR 0022 is amended with `outside_policy_period`; `ClassifyLines` asks nothing for such a claim, and `AdjudicateClaim` moves it to `in_review` with that reason beside `not_computable` and no adjudication. `TestAClaimOutsideEveryPolicyYearIsRoutedNotFailed` holds it on Postgres. `ErrNoCover` no longer fails a step.)*

## Session 4: the web page

ADR 0021 governs. **Proof first, with a stop:** a browser's `PUT` to a presigned URL must reach SeaweedFS with its bucket CORS set for the page's origin, and the Vite proxy must reach the API. If either fails, the session stops and the choice becomes its own ADR.

- [x] *(Passed, 2 December: SeaweedFS 4.55 takes `PutBucketCors` through its S3 API, set by the new `go run ./cmd/dev web-cors` (origin `http://localhost:5173`, method `PUT`, header `content-type`). From a page Vite served at that origin, the browser's `PUT` of a small file to a URL from the real API, with its one signed header (`Content-Type`), was preflighted (200), answered 200 with an ETag, and `complete` marked the file `uploaded`. The page's `/v1` reached the API through Vite's proxy, and the same `PUT` from `http://127.0.0.1:5173` was refused. The proof's log printed that one 15-minute upload URL, signature included; the committed test logs none.)* **The proof,** in a throwaway Playwright test in the pinned image: the page's origin `PUT`s a small file to a URL from the real API (the signed headers sent exactly), and the preflight is answered. Set the bucket's CORS however SeaweedFS supports it, found by trying, not assumed.
- [x] *(Done: [ADR 0021](../adr/0021-web-app-built-in-a-pinned-node-container.md)'s table has each version and publish date, and both images by tag and digest. Node 26.13.1 (LTS, released 10 November) in `node:26.13.1-alpine`; `--before` was first seen to work (React 16.12.0 for 2020-01-01). Every pick is the newest stable release before `2026-11-18T00:00:00Z` except TypeScript, 5.9.3, the newest that satisfies `openapi-typescript`'s peer `^5.x`. All 93 lock entries were checked against `npm view`: none on or after the cutoff. `TestWebVersionsMatchTheADR` and `TestPinnedWebImages` hold the table, `package.json`, the lock file, `compose.yaml` and the image constants together.)* **Versions, by a method, not by memory.** In the pinned Node image: for each package in ADR 0021's table, `npm view <package> time --json` gives its newest release published at least 14 days before the session's date; install with `--save-exact` and `--before=<that date>` so transitive packages obey the same rule. First confirm that image's npm honours `--before` (install a package with an old `--before` into a scratch directory and see an old version). The Node image and the Playwright image (its tag matches `@playwright/test`'s version) are pinned by tag and digest. The ADR's table gets each version and its publish date, and `web/package-lock.json` is committed. Nothing is installed on the host.
- [x] *(Done: `web`, `web-gen`, `web-build`, `web-check` and `web-test`, plus `web-cors`, which `app` and `web` run so the bucket's rule survives `dev reset`. `node_modules` lives in Docker volumes, never on the host. `web-check` fails on a hand-made drift of the generated types, tested once.)* **`cmd/dev`:** `web` (a Compose service in the `app` profile: `npm ci` and the Vite dev server), `web-build`, `web-gen` (types from `api/openapi.yaml`), `web-check` (types regenerated and compared, `tsc`, build) and `web-test` (Playwright in its image). All in Go; no host shell script.
- [x] *(Done: `web/src`, one stylesheet. Rupees are parsed and printed as digits, never by fractional arithmetic, so the API gets integer paise.)* **The page,** in `web/`: no router, no CSS framework, one small stylesheet. A form for the claim (member ID, dates, hospital, amount) and a file picker; the upload flow (create with an `Idempotency-Key`, register each file, `PUT` with the signed headers, complete, submit); then polling `GET /v1/claims/{id}` every two seconds while the claim moves, and `GET …/adjudication` when there is one. It shows the status timeline, the totals, each line with its category, payable and clause IDs, each adjustment's explanation, and the reasons, under the words "Proposed: a person decides." The bearer token is pasted and held in memory only. Semantic HTML, labelled fields and an `aria-live` status line.
- [x] *(Done: `datagen.ClaimValuesOf`, with `-json` for the browser test; it also lists the packet's files in the order to pick them, which names the bills.)* `go run ./cmd/datagen claim <scenario>` prints the create-claim values (member ID, dates, hospital, amount) a packet's claim form shows, so a person can fill the form from `out/<scenario>/`.
- [x] *(Done: the Web job runs `go run ./cmd/dev web-check`, the same check as on the machine.)* **CI:** a Web job in the pinned image regenerates the types and fails on a difference, type-checks and builds.
- [x] *(It didn't fit: the first full run took Docker Desktop's 4 GB VM down mid-test. The browser test passed with `otel-lgtm` stopped, and `web-test` now starts only the app's services and what they need, never `otel-lgtm`.)* **The 8 GB risk.** The whole stack, Vite and Chromium together may not fit. If they don't, the browser test runs with `otel-lgtm` stopped (`docker compose stop otel-lgtm`), and the session says so.

Done when:

- the proof passed (or the session stopped and said why);
- a Playwright test drives one seeded packet's upload, submit and status through the page and sees `in_review`, the reasons and the adjudication, on the developer's machine (CI doesn't run the stack);
- the generated types match the contract in CI, the Web job passes, `go run ./cmd/dev web-check` passes from a fresh `npm ci`, and the lock file and ADR 0021's table agree;
- and `go run ./cmd/dev check` passes.

### Session 4's result, 2 December

`go run ./cmd/dev web-test` passed. It starts the app with the worker keyless, so the worker never polls the model queue, and `TestThePageTakesAPacketToReview` serves that queue from the committed cassettes (replay, as ADR 0014 allows tests). It then runs Playwright in its pinned image. The browser filled the form for `seeded-surgery-implant-03` from `datagen claim -json`, uploaded its 8 files in order, waited for the checks and submitted. The claim reached `in_review` (15.3 s in the browser), and the page showed what the API holds: the status timeline, the reasons, every line's category, payable and clauses, the adjustments and the totals. The claim pays ₹1,28,365.25 of ₹1,37,088.00, routed with `incomplete_packet`, `line_flagged` and `low_confidence`, exactly session 3's acceptance result. All 15 model requests were answered from cassettes. No live model call was made, and no video, screenshot or trace was kept.

Two things stood in the way first, and both are worth knowing before the demo:

- **A backlog of test leftovers.** Database tests leave claims and outbox rows behind (CLAUDE.md). When `dev app` started the relay, it delivered 7,146 of them, and 2,882 `ClaimWorkflow`s ran on the `claims` queue. Their failing `PrepareFile` retries starved the new claim's checks, and with `otel-lgtm` running they took the VM down. On Sai's go-ahead, only the running workflows of claims made by `test-*` principals were terminated (2,948 in all, in batches with the Temporal CLI). No row was deleted, and the 11 other claims' workflows were left alone. A fresh clone after `dev reset` (session 7's runbook) won't meet this. A long-lived dev stack will, after every `dev test` run followed by `dev app`.
- **Memory**, as above: `otel-lgtm` stays stopped for the browser test on this machine.

## Session 5: tools and turns in `internal/llm`

- [x] *(Passed, 3 December, in 3 live calls (`go run ./cmd/dev loop-proof`, writing nothing), with the loop's real v1 declarations and draft prompt on `seeded-icu-step-down-03`'s projection: flash-lite, thinking `minimal`, the ANY calling mode. Each of the three turns ended `STOP` in exactly one call and no text, and `CheckCalls` accepted every call (`get_claim_facts {"section":"all"}`, `check_waiting_period`, `lookup_item_list` on Excl02). Every call came back with an ID (`call_…`) and a 167-byte thought signature. Turns 2 and 3 took the earlier calls back with their signatures and their results, and answered. Turns used 7,383, 9,054 and 9,092 input tokens and 18 to 31 output tokens. Google accepted every declaration, `submit_adjudication`'s nullable and nested schema included, on every turn. `StrictToolInputs` stays true. A function with no arguments isn't in our schema subset (an object needs properties), so `get_claim_facts` takes a `section`. The proof didn't reach a submission; the live iteration exercises one.)* **Proof first, with a stop.** One to three live calls (`go run ./cmd/dev smoke`, extended) on flash-lite with thinking `minimal`, with strict function declarations and the setting that requires a call, to see what a turn really returns: a call with arguments that match the declared schema, on every turn, and whatever the provider needs sent back (for example an opaque value attached to a call). If it fails, the session stops. Nothing about Gemini's function-calling behaviour is assumed in this plan.
- [x] *(Done, `1912d3b`, offline: `internal/llm/tools.go`. A request with tools may leave out the response schema, since Gemini has refused one beside function calling and the loop answers through a tool; whether the two can be combined is for the proof to show. The adapter declares `StrictToolInputs`, maps a required call to the ANY mode, and sends each call back with its thought signature. `CheckCalls` holds every call to its declaration whatever the provider promises, and `MALFORMED_FUNCTION_CALL` is a new stop, `malformed_call`. A cassette keeps a turn's calls, compacted on replay. What a live turn really returns is still the proof's to show.)* **`llm.Request`** gains tool declarations (name, description, a parameter schema in the subset `CheckSchema` accepts) and earlier turns (a model's calls and the tool results); **`llm.Response`** gains the calls a turn made. The adapter maps both through `genai`, declares `StrictToolInputs`, and a request with tools to an adapter without it fails before any call.
- [x] *(Done, `1912d3b`: `tools`, `tool_choice` and `turns`, each `omitempty`; the tool choice joins the hash too, since it changes what is asked. `TestEveryCommittedCassetteStillHashesToItsName` counts 645 committed cassettes (635 dev half, 6 fixtures, 4 smoke; the plan's "577 plus 3" predates session 1's recordings), and each re-encodes byte for byte and hashes to its own name.)* **The hash, as ADR 0020 says.** `RequestSummary` gains `Tools` and `Turns`, each `omitempty`: a tool by name and the SHA-256 of its declaration's canonical JSON, a turn by role and the SHA-256 of its canonical content (arguments decoded and re-encoded with sorted keys). `HashVersion` stays 1. A request with no tools and no turns encodes exactly as today.
- [x] *(Done, `70e5083`: the limiter already paced by estimated tokens and corrected the window with the response's count (`Ticket.Done`); the estimate now counts tools and earlier turns, and `TestLimiterHoldsALongConversation` holds the thirteenth of fifteen 20,000-token turns for the minute to roll.)* **The limiter holds tokens too.** Before sending, it counts the request's estimated input tokens against the minute's 250,000, and corrects the window with the response's real count. A long conversation waits instead of drawing a 429.
- [ ] *(Waits for the proof: it needs a live call.)* A smoke cassette for the loop's first turn.

Done when:

- the pinned request hash is unchanged, and a test decodes the recorded summary of **every committed cassette** (645 on 3 December: 635 dev half, 6 fixtures, 4 smoke; `TestEveryCommittedCassetteStillHashesToItsName` pins each directory's count, so a recording changes it there with its cassettes), re-encodes it with the new struct and gets its file name back as the hash;
- the dev half's replay still has no misses and `dev eval-extraction --check` reproduces the latest report;
- two requests that differ only in a tool, or in an earlier turn, hash differently, and two that differ in neither hash alike;
- a limiter test with a fake clock sends fifteen 20,000-token turns and the thirteenth waits for the minute to roll;
- the adapter's tests cover a call, a refusal to send tools where unsupported, and a malformed call;
- and `go run ./cmd/dev check` passes.

## Session 6: the agent loop, recorded

- [ ] **Migration 000005:** `agent_runs` and `agent_messages` (turn numbers unique per run, insert-only) and `line_classifications.agent_run_id`, with grants and db-check.
- [ ] **The tools** in `internal/agent`, each strict and each tested: `get_claim_facts` (the classifier's projection), `lookup_item_list` (the policy lookups over the wording's lists), `check_waiting_period` (the date check, in code, from the cover and the condition; if the engine has no exported function for it, add one with no behaviour change and every golden case unmoved), `flag_for_review` (lines and a reason from a closed list) and `submit_adjudication` (validated like the single call's answer; an unknown clause ID comes back as a tool error, with one retry). No tool returns an amount.
- [ ] **The loop,** driven by workflow code with no clock, randomness or I/O: for up to 12 turns, an `AgentTurn` activity makes one model call and stores the message and its `model_calls` row, then one `AgentTool` activity per call stores the result. A run ends on `submit_adjudication`, the turn limit, or the claim's token budget (set from the recorded runs, such as twice the median); the last two route with `step_limit` and no adjudication. Activities pass only IDs and counts.
- [ ] `AGENT_MODE=loop` makes `AdjudicateClaim` read the loop's validated submission as a `line_classifications` row with source `loop`.
- [ ] `go run ./cmd/dev record-loop`: dev-half claims in order, only turns without a cassette, the worker stopped, stopping at the day's limit and resuming the next day by replaying every earlier turn. Live iteration first on 5 claims, then the prompt (`prompts/agent_loop/gemini/v1.md`) is frozen. `routing.yaml` gains the loop's own confidence floor, set on the dev half.

Done when:

- an acceptance test takes `seeded-surgery-implant-03` through the loop to `in_review` on a replay client, kills an `AgentTurn` between a response and its commit, and sees no second provider call;
- **a resume test:** a fake day limit ends a run partway through a claim, the next run replays the earlier turns from their cassettes and asks only for the turns it doesn't have, and a counting fake provider sees no request twice;
- a run that hits 12 turns, and one that hits the token budget, each route with `step_limit`;
- no tool's output holds a money field (a reflection test), and a tool-result injection test shows planted text in a tool result doesn't change a recorded category;
- the loop's cassettes replay on the dev half with no misses;
- and `go run ./cmd/dev check` passes.

## Session 7: the end-to-end eval and the demo

- [ ] **`go run ./cmd/evalrunner endtoend`** (package `evals/endtoend`): per dev-half packet, preparation through the committed cassettes, normalisation, the classifier (and, separately, the loop), the engine on the truth's cover and register entry, `Route`, and a comparison with the engine run on the truth's facts. Both modes are scored on the same claims. It reports:
  - payable exact match, n of 57, and for the 22 golden packets, against the hand-checked figures in `golden-cases.csv` (read only);
  - **silent errors twice,** once with every reason and once ignoring `incomplete_packet`, each with a target of zero;
  - the share routed, the reasons by count, claims computed and claims routed without a run;
  - per-line payable exact match, requests, tokens and dollars per claim, and each mode's cost beside its result;
  - the two fixtures, each with its own pass-or-fail line;
  - a first-page note that the thresholds were tuned on the dev half.
- [ ] `thresholds --eval endtoend` writes `evals/thresholds-endtoend.yaml` from a clean-tree report; `--check` and a CI job ("End-to-end eval", replay with no key) fail below it, on a changed pin or on a miss for a worker job; a test builds a deliberately worse report and sees it rejected, as week 4 did.
- [ ] **CLAUDE.md's rule 9** gains the new file, reports and cassettes, in the words Sai approved in "Decide first".
- [ ] **The loop's verdict** by the rule in "Decide first", recorded in the report and as an addendum to ADR 0020, and `AGENT_MODE`'s default set in `compose.yaml` to match.
- [ ] **The runbook,** `docs/demo.md`, and the README's first-run section: from a fresh clone, `dev up`, `migrate`, `seed`, `app` and `web`, `datagen render` and `datagen claim` for the chosen packet, `dev token submitter`, the page, then the status to `in_review`, and `dev db-check`. The fresh clone is run after `dev reset`, which deletes the local data, so Sai agrees before it runs.
- [ ] **The live run and its video,** with the Playwright test's video on, in `out/demo/`. The worker is live: it spends the day's quota (about 25 requests, at most 45) and leaves no cassette.

Done when:

- the end-to-end report is committed with its thresholds, CI reproduces it, and the worse-report test fails the gate;
- the loop's verdict is recorded and the default matches it;
- the runbook has been followed from a fresh clone to `in_review`, with the claim's audit chain checked by `dev db-check`, and the video exists;
- and `go run ./cmd/dev check` passes from a fresh clone.

## Open items carried from week 4

- **Photo naming:** settled in session 3 (`dba75bb`), by the upload's SHA-256 and a derivation version.
- **Recomputing the draft:** measured in session 2, ended in session 3 (`fc7ce64`) by storing the draft once.

## Open items from session 2's dev-half run

- **ICU equipment charges.** Definition 24 (the wording, page 4, "ICU (Intensive Care Unit) Charges") includes "monitoring devices" in ICU charges: "the amount charged by a Hospital towards ICU expenses which shall include the expenses for ICU bed, general medical support services provided to any ICU patient including monitoring devices, critical care nursing and intensivist charges". Checked against the wording (page 4) by the reviewer on 2 December: the quote is exact. The classifier reads "Equipment Charges" in an ICU stay as `icu-charges`; the truth doesn't. Six claims (`seeded-icu-step-down-03`, `-04`, `-05`, `-06`, `-07` and `-09`, ₹4,218.00 to ₹7,489.86 short), all routed. **Undecided:** it needs a reading of what the line covers. No truth or prompt change until it is decided.
- **The cataract eye-drop miss, for a future prompt v2.** The classifier doesn't tie a pharmacy bill's eye drops to the claim's cataract, so they are paid outside the cataract sub-limit and the tied lines get more of it: `seeded-cataract-day-care-02` and `-05` pay ₹435.10 and ₹498.75 over the truth, routed only by `condition_judgment`. Prompt v1 is frozen, and a v2 re-records the classifier on all 57 claims (rule 9), so the fix waits for a v2 with other changes.

## Not this week

- Everything on week 4's postponed list, in its order: degraded scans and two-pass agreement; asking for missing documents with the full checklist; the review UI, the decision endpoint and the ledger at finalize; dashboards and alerts; the 30-packet adversarial set with cross-bill deduplication; workflow versioning with replay tests; the clause table and MCP server; the live events endpoint.
- The "payable within a margin of a limit" routing reason: the engine doesn't report how near a limit it was.
- A test-half number. The honest figure waits for a `--release` run after the demo.
- No real documents, ever ([ADR 0006](../adr/0006-synthetic-data-only.md)), and no new Go dependency.

## Done by the end of week 5

- [ ] A packet uploaded through the page is prepared, classified, extracted, normalised, classified by line, adjudicated and routed by its claim's workflow, and ends `in_review` with its proposed adjudication, its reasons and its audit chain.
- [ ] The line classifier and the loop are recorded on the dev half, and the end-to-end report scores both against the truth, with its thresholds gated in CI.
- [ ] The loop is, or isn't, the default, by the rule written before it ran.
- [ ] The demo has a runbook and a video, and `go run ./cmd/dev check` passes from a fresh clone.

## Review notes, 1 December

Changes from week 4's sketch, and the checks that produced them.

| Change | Where | Why |
| --- | --- | --- |
| The classifier's answer has its own table, `line_classifications` | Decide first; Data | `extractions` is per file and page (`document_id NOT NULL`, foreign keys to pages), its `job` check is closed, and 000003 is applied |
| Migration 000004 holds seven tables, not four, and the agent tables move to 000005 | Decide first; Data | The API needs per-version lines, and the agent tables' columns depend on session 5's proof |
| The contract changes before any handler | Session 2 | `Adjudication` has no reasons, flags or confidence, and a claim routed with no engine run would 404 with nowhere to show why |
| `AdjudicateClaim` is one activity and one transaction | How a claim moves | A claim must never be `in_review` without its task, or a task without its adjudication |
| The request projection carries no flags, and a golden pins it before recording | Decide first; session 1 | A later change to a check must not move a recorded request, and a change after recording re-records all 57 claims |
| Two fixtures outside the split | Decide first; sessions 1 and 2 | The thresholds pin every dev denominator and refuse a change, and the dev replay test rejects a cassette that answers no dev request |
| A wrapped description passes by a two-row rule | Decide first; session 1 | Flagging it would route ordinary bills for their layout; the rule is tight so the swap check still fails |
| The end-to-end eval gets its own thresholds file and a CI job | Decide first; session 7 | Without it the payable number is the one metric nothing gates, and week 4 said it is never cut |
| The loop is the default only if it earns it | Decide first; session 7 | Architecture.md requires the single call as the baseline, and the loop costs about five times the requests |
| Routing thresholds are tuned on the dev half and the report says so | Decide first | The dev half's silent-error count is the best case; the honest one is a `--release` run |
| The function-calling proof opens session 5 with a stop | Session 5 | Gemini's behaviour here isn't established in this repo, so the plan states none |
| A cassette-by-cassette hash test | Session 5 | A pinned hash proves one request; decoding every recorded summary and re-hashing it proves every committed cassette (645 on 3 December, counted and pinned by the test) |
| Package versions by a method, with `--before` | Session 4 | A guessed version might be less than two weeks old, and its transitive packages could be |
| "Recorded" demo means a video | Decide first; session 7 | The worker is live-only and writes no cassette |
| The demo packet is picked by a rule that names the six new dev packets, not by a guess | Decide first | The first packet in split order is a golden one, which may have no seed or no KYC; by the rule the demo is `seeded-medical-09` |
| Table constraints accept anything the pipeline can emit; `claimed_amount_mismatch` is a reason, not a CHECK | Data; session 2 | The engine guarantees payable at most billed, not at most claimed, and week 4 keeps lines whose arithmetic fails, flagged; a CHECK would fail the claim at insert instead of routing it |

## Sources

Checked in the repo on 1 December 2026, at `89281d3`:

- `db/migrations/000003_extraction_results.up.sql` (`extractions`' columns, foreign keys and job check; `hospitals`);
- `api/openapi.yaml` (`getAdjudication`, `Adjudication`, `LineItem`, `Adjustment`, `ReasonCode`, `ReviewTask`, `CreateClaimRequest`, `Claim`);
- `internal/llm/llm.go`, `hash.go` and `models.yaml` (`Request`, `RequestSummary` without tools or turns, `HashVersion` 1, the free-tier limits), `internal/llm/gemini/gemini.go` (`Capabilities`), `go.mod` (`genai` v1.79.1);
- `internal/rules/facts.go`, `result.go` and `pack.go` (the engine's input, result, flag codes and categories);
- `internal/extraction/normalize.go` (`Draft`, `DraftLine`, the candidates), `rows.go` (`onRow`) and `classify.go` (`ScanInstructionLike`); `internal/datagen/render.go` (`errTooWide`);
- `internal/pipeline` (`Pipeline.Draft`, `NormalizeClaim`, `CheckPacket`) and `internal/workflow/claim.go`;
- `evals/extraction/cassettes` (437, 105 and 35 files), `internal/extraction/testdata/cassettes` (3), `evals/thresholds.yaml`;
- `.github/workflows/ci.yml` (the jobs) and `compose.yaml` (the `app` profile).

- [Week 4's plan](week-4.md), its session results and its open items.
- [Architecture and design plan](architecture.md): the lifecycle, the agent's jobs and tools, the review triggers and the evaluation strategy.
- [ADR 0014](../adr/0014-record-and-replay-model-calls.md), [0016](../adr/0016-gemini-free-tier-for-development.md), [0017](../adr/0017-extraction-activities-in-the-claim-workflow.md), [0018](../adr/0018-hand-checked-wording-lists.md), [0019](../adr/0019-reference-data-for-facts-no-page-prints.md), [0020](../adr/0020-line-classifier-first-then-the-agent-loop.md) and [0021](../adr/0021-web-app-built-in-a-pinned-node-container.md).
