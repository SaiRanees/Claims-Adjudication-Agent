# Week 6 · After the demo: an honest silent-error count, the loop's gaps, small fixes, workflow versioning and the review decision

By the end of week 5, a packet uploaded through the page ends `in_review` with a proposed adjudication and its reasons, and the end-to-end eval gates both agent modes. Week 6 first makes that eval stricter. Today a wrong payable counts as caught if the claim has any reason at all, even one unrelated to what went wrong. Then it closes the loop's gaps and three small faults the demo showed. Then it starts the postponed list: workflow versioning with replay tests, then the review decision with the ledger written at finalize, then a reviewer's page.

Drafted 3 December 2026 against the repo at `18e3fc5` (main after #53; see "Review notes"). **Sai accepted the "Decide first" items on 3 December, after #54 merged:** 1 to 10 and 12 to 14 as written, with the choices noted under items 5, 7, 11 and 13. #54 also carried two docs-only changes to week-5.md that #53's squash left out: the "Done by the end of week 5" boxes ticked, and the note on the relay test's SQLSTATE 40001.

## Where the week starts

Checked in the repo on 3 December, at `18e3fc5`:

- **The workflow ends at `in_review`.** Every claim stops at a person (ADR 0022). `review_tasks` has `SELECT` and `INSERT` grants only. Five operations still answer 501: `listAuditEvents`, `streamClaimEvents`, `listReviewTasks`, `claimReviewTask` and `decideReviewTask`. The contract's decision is `approve`, `correct` or `override`, with reason codes and `InputChange`s, and has no "deny" outcome: approving a proposed denial is the person's denial.
- **The end-to-end report** `2026-12-03-5b1fde07d452` and `evals/thresholds-endtoend.yaml` (13 pinned, 9 floors, 4 ceilings) gate both modes in CI. compose.yaml runs the worker with `AGENT_MODE=loop`, by the rule in ADR 0020's addendum.
- **A silent error today is a computed claim with a wrong payable and no reason at all** (`evals/endtoend/endtoend.go`). Both modes have 0. The single call has 12 wrong payables and the loop 9, and every one carries some reason.
- **Reasons are claim-level codes.** `review.Route` returns `[]string`. The line-level evidence already exists, though: each classified line's `review` flag and `confidence`, each disagreement's `label`, each draft line's flags, and each engine flag's `LineID` (`rules.Flag`). So the eval can attribute a reason to a line without changing `Route`, the contract or ADR 0022.
- **The loop's condition answers differ from the single call's.** In the committed cassettes, the loop's 68 submissions (57 claims, 11 of them resubmitted after a refused clause ID) answer `pre_existing` "no" 53 times, "unknown" 8 and "yes" 7. The single call's 58 requests answer "no" 16 times, "unknown" 37 and "yes" 5. These are text counts over the cassettes, not counts per claim; session 1 checks them per claim. The 22 golden packets print no discharge summary, so no page in them states a history or an accident.
- **`golden-38`, `-43` and `-47` are ₹32,300 off in both modes.** The single call routes all three with `condition_judgment` and `low_confidence`. The loop gives them neither; they reach a person only through `incomplete_packet`, `differential_billing_unknown`, `stay_inferred` and, on `-43`, `proposed_denial` and `tranche_excluded`. The loop also drops `condition_judgment` on `golden-16`, but `stay_inferred` there names that claim's actual cause.
- **`seeded-cataract-day-care-05` isn't computed in loop mode** (`extraction_check_failed`, `not_computable`), although its draft is the same one the single call computes from. `agent.engineRefusal` maps every engine refusal of a `Facts.Lines` field to `extraction_check_failed`. That includes `Treatment.Eye`, which the engine refuses for a cataract line with no eye.
- **The wrapped fixture has no loop cassettes.** `dev record-fixtures` records page, bill and classifier calls only. The instruction fixture's loop turns were recorded by session 6's injection run.
- **`ClaimWorkflow` has one version marker** (`agent-mode`, `GetVersion`, `internal/workflow/claim.go`), and no test replays a recorded history. The Temporal SDK is v1.52.0.
- **The status timeline:** `internal/api/view.go`'s `timeline` returns two entries, created and current. Status changes are audited as `claim.created`, `claim.submitted` and `claim.status_changed`, the last with `from` and `to` and no claim version, but `ClaimStatusEvent` in the contract requires `version`. `claims_app` can `SELECT` and `INSERT` `audit_events` (db-check).
- **`dev down` and `dev reset`** run `docker compose down` without `--profile app`, so `api`, `relay`, `worker` and `web` keep running.
- **The halves:** the dev half has 57 packets, the test half 55, and the 2 fixtures sit outside both. `evalrunner endtoend` runs only the dev half from cassettes and has no `--release`. There are 813 committed cassettes.
- **The latest migration is 000005 and the latest ADR is 0022.**

## The week's scope

**First, as Sai listed them on 3 December:**

1. A stricter silent-error measure in the end-to-end eval (session 1).
2. The loop's gaps: the wrapped fixture's loop recordings and `seeded-cataract-day-care-05` (session 2).
3. Small fixes: `dev down` and `dev reset` also stop the app's services, the page's status timeline is read from the audit events, and the status line stays visible during processing (session 3).

**Then the rest, in the order proposed below:** workflow versioning with replay tests (session 4); the review decision and the ledger at finalize (sessions 5 and 6); the reviewer's page (session 7). Asking for missing documents, the adversarial set, degraded scans, and dashboards and alerts are for weeks 7 and 8.

**Every session:** synthetic data only. Golden cases, the generator's truth, cassettes, reports and thresholds change only as rule 9 allows. Any schema change is a new migration. The worker is stopped during any recording. The test half stays untouched. `go run ./cmd/dev check` passes.

**Cuts, in this order, if the week runs long:** the reviewer's page (session 7: the decision is then driven through the API and the tests), then session 4's run of the whole dev half through the workflow (the replay tests stay). Never sessions 1 to 3, the versioning, or sessions 5 and 6 apart from each other (see "Decide first" item 10).

## The order for the rest

Sai's list of 3 December, in Sai's order, with one move: versioning goes first. Each item's position is explained below.

| Order | Item | When | Why there | Needs first | Model calls |
| --- | --- | --- | --- | --- | --- |
| 1 | Workflow versioning with replay tests, and M3's gate (the dev half through the real workflow) | Week 6, session 4 | **Moved up from fifth.** The review decision and the missing-documents wait are the first steps that keep a workflow open for days. Once a claim waits in `in_review`, a deploy can no longer terminate it, so the guard has to exist before the first wait does. Running the dev half through the workflow gives the recorded histories the replay tests need. | Nothing | 0 (replay client) |
| 2 | The review decision endpoint, the lease, recomputing on a correction, and the ledger at finalize | Week 6, sessions 5 and 6 | First in Sai's list. It meets M4's gate ("a reviewer can override"), and the review queue is on architecture.md's never-cut list. | Versioning (the decision is a new wait) | 0 |
| 3 | The review UI | Week 6, session 7 | Same item. It goes last in the week because the API and the tests can drive a decision without it. | Sessions 5 and 6 | 0 |
| 4 | Prompt v2 of the classifier and the loop, if Sai decides ICU equipment and the eye-drop miss | Week 7, day 1 | Before anything new is recorded on v1. The adversarial packets would otherwise be recorded twice. | "Decide first" items 11 to 13 | About 300 typical, 900 worst |
| 5 | Asking for missing documents, with checklist v2 | Week 7 | Second in Sai's list. It adds a wait, so it needs versioning, and a wait that runs out goes to a reviewer, so it needs the decision flow. | Items 1 and 2; a decision on checklist v2's keys (below) | 0, unless new packets are written |
| 6 | The 30-packet adversarial set, with cross-bill deduplication | Week 7 | Third in Sai's list. It tests routing end to end, including a reviewer's outcome. | Item 2; prompt v2 recorded or declined | About 270 typical for its 15 dev packets: one day |
| 7 | Degraded scans and two-pass agreement | Week 8 | Fourth in Sai's list. Week 4's list put it first; Sai's list of 3 December doesn't. It costs the most quota and needs its own ADR on reading and grounding a page with no text layer. | Its ADR | About 600 typical for 25 dev packets read twice: two days or more |
| 8 | Dashboards and alerts | Week 8, or any day whose quota is spent | Last in Sai's list. It makes no model calls. Its alerts (review tasks past their target, failed workflows) need items 1 and 2. | Items 1 and 2 | 0 |
| 9 | The test half, once, with `--release` | Week 8, at the release candidate | The honest figures. Running it earlier and tuning afterwards would spend the held-out half. | Everything tuned and frozen; `endtoend --release` built | About 810 typical: two to four days |

Weeks 7 and 8 are a sketch here. Each gets its own plan file, reviewed against the repo, before its first session. Two decisions belong to them and are listed so they aren't lost:

- **Checklist v2's metric keys.** Requiring the wording's full document list changes the extraction report's pinned checklist denominator (277 items, 271 found), and the thresholds writer refuses that. Recommended: score v2 under new keys beside v1's, so v1's pins stay and v2 starts as an addition.
- **Cross-bill deduplication must move no dev-half draft.** If it moves one, every claim whose draft moved is re-recorded in both modes. The session shows `normalize.golden.json` and the projection golden unchanged before anything else.

## Decide first

- [x] **1. What catches a wrong payable, under the stricter measure.** The eval compares the run's engine input with the truth's. A *cause* is a field that differs **and** moves the payable when the truth's value is put in on its own. The engine is pure and fast, so the eval runs it once per difference. If no single difference moves the payable but the payable still differs, every difference counts as a cause. A wrong payable is *caught* only if **every** cause has a related reason:

  | Cause | Related reasons |
  | --- | --- |
  | The condition: pre-existing, listed group, accident, onset | `condition_judgment` |
  | A line's category, Annexure A list, treatment or eye, or package rate | A reason on **that line**: its own review flag (`line_flagged`), its own confidence under the floor (`low_confidence`), a `lookup_disagreement` naming its label, a draft flag on it, or an engine flag with its `LineID` |
  | A line's amount, quantity, unit price or date; a truth line with no draft line, or the reverse | An extraction reason on that line or its bill: `extraction_check_failed`, `totals_mismatch`, `ungrounded`, `part_not_extracted` |
  | The stay: admission, discharge, segments | `stay_inferred`, `stay_unclear`, `no_stay`, `room_days_mismatch`, `dates_disagree` |
  | Differential billing | `differential_billing_unknown`, `hospital_unverified` |
  | The bill discount | `bill_discount` |

  **Reasons that never count:** ones that say what the engine did but not what is wrong. These are `proposed_denial`, `tranche_excluded`, `high_value`, `incomplete_packet`, `instruction_text`, `claimed_amount_mismatch`, and an engine flag with no `LineID` (so a claim-level `icu_ratio_scaling` doesn't count for a line cause). Cover and the hospital register come from the truth in the eval, so neither can be a cause. Two other reasons were considered for a condition cause and left out: `low_confidence` from the condition's own confidence, and `proposed_denial` (a denial goes to a person anyway, but it names the result, not the cause). Sai's brief says a condition error needs `condition_judgment`, and this follows it. `incomplete_packet` is never related, so there is one stricter count per mode, not two.
- [x] **2. The stricter count is gated from its first value, with a target of zero.** The report gains `silent_errors_strict` per mode and keeps both old counts. `thresholds --eval endtoend` adds the new key as a ceiling at the first report's value, which will probably be above zero, and leaves every existing key unchanged. A ceiling only ever goes down: a fix lowers it through a fresh report, and nothing raises it. The old counts stay gated at 0.
- [x] **3. The loop's verdict is re-applied under the stricter count, by a rule written now.** The loop stays the default only if, besides the rule already in ADR 0020's addendum, its stricter count is no more than the single call's. The rule is applied to session 1's report and again to session 2's. The default follows the latest result in `compose.yaml` (`AGENT_MODE: ${AGENT_MODE:-loop}`) and `.env.example` (`AGENT_MODE=loop`) together, and each change of default is an addendum to ADR 0020 in the session that makes it. `dev up` adds only variables that are new in `.env.example`, so an existing `.env` keeps its value until it is edited; the session says so in its result. **Both outcomes are allowed.** The plan doesn't predict which mode wins: the loop's three golden condition misses and the single call's two cataract lines may both count.
- [x] **4. A condition reading that no page supports routes.** Recommended, as an amendment to ADR 0022: when the packet prints no discharge summary, so no page states a history or an accident, the claim routes with `condition_judgment` whatever the classifier or loop answered. This is the same principle as the Excl02 backstop: code adds a reason the model can't remove. It costs no model call and no re-record. In single mode it moves nothing, because all 22 golden packets already carry `condition_judgment` from an "unknown". In loop mode it adds the reason to the golden packets that lack it, `golden-38`, `-43` and `-47` among them. The alternative is a loop prompt v2 telling the model that no history means "unknown". That costs a re-record (item 13), and a prompt never guarantees an answer. Recommended: the rule now, and v2 as well if v2 happens.
- [x] **5. `seeded-cataract-day-care-05` is fixed in code first.** Session 2 finds which engine input the loop's answer failed. If the hypothesis holds (a cataract line with no eye), there are two fixes:
  - (a) `engineRefusal` names the real reason (`treatment_eye_unknown`) instead of `extraction_check_failed`. This costs nothing, but the claim stays not computed.
  - (b) `submit_adjudication` refuses a cataract line with no eye as a tool error with one retry, as it already does for an unknown clause ID. This changes what the loop sees from that turn on, so that claim's later turns are re-recorded.

  Recommended: (a) always, and (b) only with item 13's approval to delete the orphaned cassettes.

  **Decided 3 December: both (a) and (b).** For (b), Sai gives written approval to delete only `seeded-cataract-day-care-05`'s `agent_loop` cassettes that (b) leaves unreachable. The PR lists each deleted file.
- [x] **6. The timeline's contract.** Status-change events carry no claim version, so `ClaimStatusEvent.version` becomes optional, filled only for the current status from the claim row. The alternative is a version in future events' `details`, but older events would still have none. The contract changes first, then `dev gen` and `dev web-gen`.
- [x] **7. How workflows are versioned, written as ADR 0023 in session 4.** Recommended: the patching API (`workflow.GetVersion`), already used once, rather than worker deployment versioning, because Compose runs one worker. Every change to `ClaimWorkflow`'s commands needs a marker, and a test fails on a committed history that no longer replays. Histories are exported by a Go helper through the Temporal client, never by hand. Proposed wording for CLAUDE.md, for Sai to approve: "Recorded workflow histories under internal/workflow/testdata/histories change only by an export run, from a clean tree. Never edited, re-exported or deleted to make a replay test pass; a failing replay is fixed with a version marker."

  **Decided 3 December: the patching API, and the CLAUDE.md wording above is approved word for word.** It goes into CLAUDE.md with ADR 0023 in session 4.
- [x] **8. M3's gate runs through the real workflow.** Architecture.md's M3 gate is "50 claims end to end", and today only one packet goes through the stack in a test. Recommended: session 4 runs every seeded dev claim through the API, relay and workflow on a replay client, compares each stored adjudication and reason set with the eval's, and exports histories from those runs. That is 56 claims: `golden-07` isn't seeded until the ledger can hold its earlier use. This is an addition to Sai's list, and it costs no model call.
- [x] **9. What a decision does.** Recommended, as ADR 0024 in session 5:
  - **The lease:** a reviewer claims a task for 30 minutes and may renew it while holding it. Another reviewer gets a 409. An expired lease frees the task. A decision checks the claim's version.
  - **`approve`** accepts the adjudication version the task shows. On a ₹0 proposal with `proposed_denial`, that is the person's denial.
  - **`correct`** changes a misread input: an amount, quantity, unit price or date. **`override`** changes a judgment: a category, item list, treatment or eye, pre-existing, listed group or accident. Each change is stored beside the model's value, never over it.
  - **Recompute:** the engine reruns on the changed inputs, which makes adjudication version N + 1. Routing runs again, and **a new task opens for the new version**, so a person approves the payable they actually see. Nobody types a total.
  - **Closed lists in the contract:** `InputChange.field` becomes an enum of those fields, and decision reason codes come from a closed list in the ADR.
  - **Rules 3 and 4 hold:** the decision, its changes, the task update and a `reviewDecided` outbox row (IDs only) commit in one transaction under the claim's lock.
  - **Claims already in `in_review` have no workflow waiting.** Every claim that reached `in_review` before session 5, the demo's included, ended its workflow there. A signal to it would wake nothing, and the relay would retry it every 5 minutes for ever. `GetVersion` guards running workflows, not finished ones. The API never calls Temporal (rule 3), so it can't ask. Recommended: `review_tasks` gains `awaits_decision` (migration 000006, default false). The new `AdjudicateClaim` sets it true when it inserts a task whose workflow will wait, so no `UPDATE` is needed. `decideReviewTask` answers 409 `no_waiting_workflow` for a task without it. Those claims are all dev or test data, and `dev reset` clears them.
- [x] **10. The ledger, and finalize.** Architecture.md keeps a locked balance row per policy year. Recommended instead: insert-only `ledger_entries` (sum insured used, cumulative bonus used, and sub-limit use such as cataract per eye), with the balance read as their sum. Finalize serialises a policy year with a transaction-scoped advisory lock keyed on it, as `idempotency_keys` already does, so `claims_app` needs no `UPDATE` grant on money.
  - **Finalize re-checks the cover:** it reruns the engine on the approved version's inputs against the current balance. If the payable is unchanged, it writes the entries and moves the claim to `decided` in one transaction. If another claim on the same policy year spent cover in between, it makes a new version routed with a new reason, **`balance_changed`** (an amendment to ADR 0022), and opens a new task. A different amount is never paid without a person.
  - **Sessions 5 and 6 merge as one PR,** so main never finalizes a claim without the ledger.
  - **This departs from architecture.md's locked balance row,** so it is recorded in ADR 0024 beside the decision (the two land together), and architecture.md's data-model row is updated to point to it.
- [x] **11. ICU equipment charges** (open since week 5, session 2). Definition 24 (page 4) includes "monitoring devices" in ICU charges. The truth puts "Equipment Charges" in `other-hospital-charges`, and both modes read it as `icu-charges`: the single call is ₹4,218.00 to ₹7,489.86 short on six ICU claims, the loop on five. There are two readings, each with its consequence:
  - **(a) The wording wins.** The truth is wrong, so the generator's mapping changes (generator version 4), every affected `truth.json` and the two pinned truth hashes move, and the extraction and end-to-end reports are rewritten by runs. Floors can only rise. A golden case with such a line stops the session: none may move. If code-side Definition 24 also takes equipment, those lines' candidates change, the projection moves, and those claims are re-recorded in both modes.
  - **(b) The truth stands.** The models are wrong, and the fix belongs in prompt v2 (item 13).

  Recommended: Sai reads the line and decides before v2 is written. Reading (b) is part of v2, and reading (a) changes the truth v2 is measured against.

  **Decided 3 December: reading (a), the wording wins.** Definition 24 includes monitoring devices, so ICU equipment charges are `icu-charges`. **It isn't built in week 6.** It is scheduled for week 7, day 1, together with prompt v2 (item 13), so the affected claims are re-recorded once. Until then the truth, the generator and code-side Definition 24 stay as they are.
- [x] **12. The cataract eye-drop miss.** The single call doesn't tie a pharmacy bill's eye drops to the claim's cataract, so `seeded-cataract-day-care-02` and `-05` are paid ₹435.10 and ₹498.75 over. The loop pays `-02` exactly and doesn't compute `-05`. The miss is in the baseline's prompt (`line_classifier` v1), not the default mode's. Recommended: fold it into the classifier's v2, with item 11(b). A code-side rule tying eye preparations to a cataract was considered and isn't recommended: it guesses from a description.
- [x] **13. Prompt v2 and its re-record.** One v2 for each prompt, holding everything decided by then: item 11(b), item 12, and item 4's prompt half if Sai wants it.
  - **When:** week 7, day 1. That is after session 1, so v2 is measured under the stricter count, and before anything new is recorded.
  - **Cost:**
    - The classifier: live iteration 20 to 40, then 57 to 114 to record.
    - The loop: iteration about 60 (session 6's three passes took 59), then 154 (as recorded) to 684 to record.
    - Together, about 300 typical and 900 worst: one day typical, two worst.
  - **Under rule 9:** v1's cassettes then answer no dev-half request. The replay tests reject such a cassette, so they must be deleted, which needs **Sai's written approval in the PR**. The same holds for item 5(b)'s few turns. If a floor would drop, the thresholds writer refuses: the session stops and reports, and Sai decides. A floor is never lowered by hand. The verdict (item 3) is re-applied on v2's report.

  **Decided 3 December: approved in principle.** Deleting v1's cassettes still needs Sai's written approval in that week-7 PR. Week 7's day 1 also carries item 11's reading (a).
- [x] **14. The test half runs once, at week 8's release candidate.** That is after prompt v2 (or its refusal), the adversarial set and the degraded scans, so that nothing is tuned afterwards. It needs `endtoend --release` (live only, like the extraction eval's). At the dev half's rates (about 10.0 shared extraction requests, 1.0 single-call and 3.7 loop requests per claim), the 55 claims cost about 810 requests typical and about 1,600 worst: two to four days. It is never re-run to improve a number. Running it in week 6 instead would give a number sooner, but every later tuning step would then spend the held-out half.

## Model-call budget

Every job runs on `gemini-3.5-flash-lite`: 15 requests and 250,000 input tokens a minute, **500 a day**, one quota for everything ([ADR 0016](../adr/0016-gemini-free-tier-for-development.md)). The day's count is kept in `out/llm-usage.json` by Pacific date, and the recording tasks refuse to start while the worker container runs.

| Session | What calls the model | Typical | Worst | Share of the day's 500 | Recording |
| --- | --- | --- | --- | --- | --- |
| 1 | None: the eval replays | 0 | 0 | 0 | No (a report) |
| 2 | The wrapped fixture's loop: one run, 3 to 8 turns, capped at 12 | 5 | 12 | 1% to 2% | Yes: `evals/extraction/fixtures/cassettes/agent_loop` |
| 2 | `seeded-cataract-day-care-05`'s loop from the refused turn, only under item 5(b) | 3 | 12 | under 3% | Yes: `evals/extraction/cassettes/agent_loop`, with the orphaned cassettes deleted on Sai's written approval |
| 2 | The no-summary routing rule (item 4) | 0 | 0 | 0 | No |
| 3 | None. Re-recording the demo video with the status line in view is optional and live | 0 (22 if re-recorded) | 45 | 0 (about 5% to 9%) | No: a video |
| 4 | None: the dev half goes through the workflow on a replay client | 0 | 0 | 0 | No: histories, exported |
| 5 to 7 | None: decisions, the ledger and the page run on stored adjudications and cassettes | 0 | 0 | 0 | No |
| **Week 6** | | **about 8** (30 with the video) | **about 24** (69) | | |

- **One live day at most,** for session 2, which the optional video can share.
- **Not this week, for the decisions above:** prompt v2, about 300 typical and 900 worst (item 13); reading 11(a), a re-record of the ICU claims in both modes if the projection moves (about 6 classifier requests and 20 turns, 70 worst); the test half, about 810 typical and 1,600 worst (item 14). With everything sketched for weeks 7 and 8 (v2, the adversarial set's 270, the degraded scans' 600 and the test half's 810), the two weeks need about **2,000 typical requests, four to five days of quota**, before re-asks.

## How a claim moves

Steps 1 to 12 run today (week 5's "How a claim moves"). Week 6 adds three:

13. **Wait for a decision** (`in_review`), under a version marker. The relay delivers `reviewDecided` as a signal, and the workflow loads the decision by ID.
14. **On `correct` or `override`,** `RecomputeClaim` applies the changes to the stored inputs, runs the engine and `Route`, and writes adjudication version N + 1 with its new task, in one transaction under the claim's lock. The workflow then goes back to step 13.
15. **On `approve`,** `FinalizeClaim` locks the policy year, re-checks the cover against the ledger, writes the entries and moves the claim to `decided`, or makes a `balance_changed` version and goes back to step 13.

`decided` to `closed` (the letter, settlement and the 15-day timer's escalation) stays postponed.

## Data

| Change | When | Holds | Key rule |
| --- | --- | --- | --- |
| `review_tasks` column grants | Migration 000006, session 5 | `UPDATE` on `status`, `assignee`, `lease_expires_at`, `outcome`, `decided_at` only | db-check gains a check that every other column refuses an update |
| `review_tasks.awaits_decision` | 000006 | Whether the task's workflow waits for a decision | `NOT NULL DEFAULT false`; set only at insert, never updated (Decide first item 9) |
| `review_decisions` | 000006 | Task, reviewer, outcome, reason codes, note, the adjudication version decided on | Insert-only; one per task |
| `input_changes` | 000006 | Decision, line (empty for a claim-level input), field, the model's value, the new value | Insert-only; the field from the closed list |
| `ledger_entries` | Migration 000007, session 6 | Policy year, member, claim, adjudication version, kind (sum insured, bonus, sub-limit and eye), paise used | Insert-only; at most one finalize per claim; paise above zero |

The only things a workflow passes are IDs, versions and enums. `scripts/db-check.sh` changes in the same commit as each grant.

## Session 1: the stricter silent-error measure

Order matters: the measure lands and is reported before anything that could move a reason, so the first figures show where things stand now.

**Files:**

- Code and tests: `evals/endtoend/causes.go` (new), `endtoend.go`, `report.go`, `thresholds.go` and `verdict.go`, with their tests.
- Written only by runs: `evals/reports/endtoend/` and `evals/thresholds-endtoend.yaml`.
- Only if the default changes: `docs/adr/0020-…`, `compose.yaml` and `.env.example`.

- [x] **The causes:** `evals/endtoend/causes.go` diffs the run's engine input against the truth's, per item 1's table, pairing lines through the existing label map. It runs the engine once per difference with the truth's value put in, to find the causes that move the payable.
- [x] **The attribution:** for each cause, the related reasons the claim actually has, read from the line-level evidence: the classified line's review flag and confidence against the mode's floor, disagreements by label, draft line flags, and engine flags by `LineID`. `Route`, the contract and ADR 0022 don't change.
- [x] **The report:** each mode gains "Silent errors, strict (target 0)". The table of wrong payables gains each cause and whether it was caught, and a new list shows every uncaught cause with the reasons the claim did have. The first page defines both measures.
- [x] **The gate:** the writer's `ceilings` gain `silent_errors_strict` (an addition, every existing key unchanged), and `TestAWorseEndToEndReportIsRejected` gains a report with one more strict error.
- [x] **The verdict:** `evals/endtoend/verdict.go` takes the stricter count by item 3's rule, with table tests for a tie, a loss on the stricter count alone, and a win. The verdict is applied to this session's report. If the default changes, this session writes ADR 0020's addendum and changes `compose.yaml` and `.env.example` in the same PR.
- [x] **The investigation,** in this plan's result: for `golden-38`, `-43` and `-47` in each mode, what was answered (pre-existing, listed group, accident, the condition's confidence), whether the loop called `check_waiting_period` and with what, what the truth holds, and which reasons the claim had and why. Then the per-claim count of the loop's "no" answers on packets with no printed history. Read only from the replayed runs, with no model call.
- [x] **A fresh report and thresholds, by runs:** `go run ./cmd/evalrunner endtoend` on a clean tree, then `thresholds --eval endtoend`.

Done when:

- the committed report gives both measures per mode, and each uncaught cause is named;
- `evals/thresholds-endtoend.yaml` has the new ceilings, and every existing key is unchanged;
- the worse-report test rejects one more strict error;
- the verdict is applied and recorded in the report (and in ADR 0020, `compose.yaml` and `.env.example` if it changed);
- `endtoend --check` and `dev eval-extraction --check` pass, and no cassette, truth or golden case changed;
- and `go run ./cmd/dev check` passes.

### Session 1's result (3 December)

Report `evals/reports/endtoend/2026-12-03-cd412ea52718` (commit `cd412ea`, clean tree), then `evals/thresholds-endtoend.yaml` from it. The thresholds file adds two ceilings, single 2 and loop 7, and every existing key is unchanged. `endtoend --check` reproduces the report and holds the thresholds. `dev eval-extraction --check` still reproduces `2026-12-02-38dd46b00d56`. No cassette, truth, golden case or `internal/rules` file changed, and no model was called.

| | single call | agent loop |
| --- | --- | --- |
| Payable exact match | 42 of 57 | 44 of 57 |
| Silent errors, every reason / ignoring `incomplete_packet` | 0 / 0 | 0 / 0 |
| **Silent errors, strict** | **2** | **7** |

**The uncaught causes.** Every one was found by `moves`: none was refused, together or unexplained.

| Mode | Claim | Cause | The claim's reasons |
| --- | --- | --- | --- |
| single | `seeded-cataract-day-care-02`, `-05` | `B2-L001` to `B2-L003` (pharmacy eye drops): treatment and eye. The truth ties them to the cataract, and the single call doesn't. | `condition_judgment` only |
| loop | `golden-38`, `-47` | the condition: pre-existing | `differential_billing_unknown`, `hospital_unverified`, `incomplete_packet`, `stay_inferred` |
| loop | `golden-43` | the condition: accident | the same, with `proposed_denial` and `tranche_excluded` |
| loop | `seeded-icu-step-down-03`, `-04`, `-06`, `-09` | `B1-L003` ("Equipment Charges"): category | `icu_ratio_scaling`, `lookup_disagreement` (on `B1-L002`), and on some `condition_judgment`, `bill_discount`, or `low_confidence` (on `B1-L012`) |

**Checking the ICU attribution.** On `seeded-icu-step-down-06` in loop mode, `B1-L003` has `review` false and a confidence of 90, which is at the floor, not under it. The only disagreement names `B1-L002` (Definition 24), and the claim's `low_confidence` comes from `B1-L012` at 85, so the cause is rightly uncaught. The single call misreads the same line on six ICU claims and flags it on all six (`line_flagged`, `low_confidence`). The loop flags it on one of its five (`-07`).

**These four rest on a truth Sai has ruled wrong (item 11(a)).** Definition 24 makes ICU equipment `icu-charges`, which is what both modes answered. Week 7's day 1 corrects the truth, and these four are then no longer wrong payables.

**The verdict: the single call.** The loop has more strict silent errors (7 against 2), so by item 3's rule the default flips:

- ADR 0020 has an addendum for the change.
- `compose.yaml` now has `AGENT_MODE: ${AGENT_MODE:-single}`, and `.env.example` has `AGENT_MODE=single` (`fd53211`).
- `docs/demo.md` and the README now say so.
- An existing `.env` keeps `AGENT_MODE=loop` until it is edited, because `dev up` adds only new variables.
- Nothing pinned the compose default. `dev web-test`'s and the demo's packets are exact in both modes, and their assertions read the API's own adjudication.

**The investigation: `golden-38`, `-43` and `-47`.** Read from the replayed runs, with no model call. None of the three packets prints a discharge summary: the golden packets print bills only, so no page states a history, an onset or an accident.

| Claim | Truth | Single call: pre-existing / listed / accident / confidence | Loop: pre-existing / listed / accident / confidence | Payable, both modes, against the truth |
| --- | --- | --- | --- | --- |
| `golden-38` | pre-existing, inside the 36-month wait | unknown / none / unknown / 0 | no / none / no / 95 | ₹32,300.00 against ₹0.00 |
| `golden-43` | an accident (onset 2025-05-10), in the first 30 days | unknown / none / unknown / 0 | no / none / no / 90 | ₹0.00 against ₹32,300.00 |
| `golden-47` | listed (24 months) and pre-existing | unknown / none / unknown / 50 | no / none / no / 100 | ₹32,300.00 against ₹0.00 |

- **The single call's "unknown" routes all three.** `ConditionNeedsJudgment` adds `condition_judgment`, and the confidence under 90 adds `low_confidence`. The single call pays the same wrong amounts, but under the stricter count all three are caught.
- **The loop's answers raise neither reason.** It answered "no" with high confidence and named no item, and with no accident printed an accident answer of "no" raises nothing. So it gets neither `condition_judgment` nor `low_confidence`.
- **The loop never called `check_waiting_period` on these three.**
  - `golden-38`: `get_claim_facts` (all), then `submit_adjudication`.
  - `golden-43`: `get_claim_facts` three times (all, condition and stay, lines), then `submit_adjudication`.
  - `golden-47`: `get_claim_facts` (all), then `submit_adjudication` twice. The two submissions differ only in clause IDs: the first cited `C.I.4` on the room line.
- **Item 4's no-summary rule (session 2) adds `condition_judgment` to all three.**

**The loop's pre-existing answers per claim.** On the 22 dev packets that print no history (all 22 golden packets, none with a discharge summary):

- **The single call** answers "unknown" on all 22.
- **The loop** answers "no" on 18 and "unknown" on 4.
- **The 18 "no"s are on:** `golden-02`, `-07`, `-10`, `-11`, `-13`, `-15`, `-16`, `-20`, `-22`, `-32`, `-37`, `-38`, `-40`, `-43`, `-44`, `-47`, `-49` and `-52`. Only `-38`, `-43` and `-47` have a truth where the answer moves the payable.
- **On the 35 packets that print a history,** the single call answers no 16, unknown 14 and yes 5, and the loop answers no 25, unknown 3 and yes 7.

**Found ahead of session 2.** `seeded-cataract-day-care-05` is the hypothesis in item 5. The loop tied `B1-L001`, a room-rent line, to the cataract with no eye. The engine refuses it with `Facts.Lines[0].Treatment.Eye: a cataract line needs left or right, got ""`, which `engineRefusal` maps to `extraction_check_failed`.

**What I expect from session 2,** written before it runs:

- The no-summary rule catches `golden-38`, `-43` and `-47` in loop mode.
- The loop's strict count then falls to 4, the ICU claims, plus whatever `cataract-day-care-05` becomes once it is computed.
- The single call stays at 2, so the default stays single, resting on the four ICU claims until week 7 corrects their truth.

## Session 2: the loop's gaps

**Files:**

- Code and tests: `internal/agent/facts.go` (`engineRefusal`), and the `submit_adjudication` check in `internal/agent` under item 5(b) only; `internal/review/route.go` and `route_test.go`; `cmd/dev/main.go`'s `record-fixtures` and the fixture recorder in `evals/extraction`; `evals/extraction/fixtures_test.go` and `fixtures_route_test.go`.
- Docs: ADR 0022's amendment.
- Written only by recorders and runs: `evals/extraction/fixtures/cassettes/agent_loop/`, and the end-to-end report and thresholds.

- [x] **`seeded-cataract-day-care-05`:** replay the loop's run and name the engine's refusal (field and detail). Then apply item 5's fix: (a) always, and (b) with its re-record if Sai approved it. A test shows the claim's refusal maps to the reason that names its cause.
- [x] **The no-summary rule** (item 4), if accepted: ADR 0022's amendment, then `Route`'s rule with table tests for a packet with no summary, one with a summary that prints no history, and one that prints both.
- [x] **The wrapped fixture's loop:** `dev record-fixtures` gains the loop's turns for any fixture without them. It is recorded live, from a clean tree, with the worker stopped. `TestWrappedFixtureReplay` gains the loop, and the report's fixture line passes or names why not.
- [x] **A fresh end-to-end report and thresholds, by runs.** The floors may rise (fixtures passed to 4, the loop's claims computed), and the strict ceiling may drop. Nothing is lowered.
- [x] **The verdict, re-applied** to this report by item 3's rule.

Done when:

- the fixtures are 4 of 4, or the report names what fails and why;
- `seeded-cataract-day-care-05` is computed in loop mode, or routes with the reason that names its cause and the result says what would compute it;
- `golden-38`, `-43` and `-47` are caught under the stricter measure in both modes, or the result names what is left and why;
- the verdict is re-applied and recorded;
- every replay has no misses, and `go run ./cmd/dev check` passes.

### Session 2's result (3 December)

The report is `2026-12-03-86c2298d469a`, and the thresholds come from it. The expectation written at the end of session 1 held.

| | Single call | Loop |
| --- | --- | --- |
| Silent errors, strict (session 1, `cd412ea52718`) | 2 | 7 |
| Silent errors, strict (session 2, `86c2298d469a`) | 2 | 4 |
| Silent errors, and ignoring `incomplete_packet` | 0 and 0 | 0 and 0 |
| Payable exact | 42/57 | 45/57 (was 44) |
| Computed | 54/57 | 54/57 (was 53) |
| Lines right | 677/753 | 697/753 (was 689) |

**The verdict, re-applied: `AGENT_MODE=single`, unchanged.** The loop has more silent errors on the stricter count, 4 to 2. Its four uncaught claims are the ICU step-down claims (`-03`, `-04`, `-06`, `-09`): `B1-L003`, "Equipment Charges", is read as `icu-charges` against a truth of `other-hospital-charges`, so it waits for item 11(a) in week 7. The single call's two are `seeded-cataract-day-care-02` and `-05` (the eye drops, item 12). The default doesn't change, so there's no ADR addendum, and neither `compose.yaml` nor `.env.example` moves.

**`golden-38`, `-43` and `-47` are caught in both modes.** Each has one cause, the condition (pre-existing for `-38` and `-47`, the accident for `-43`). The no-summary rule adds `condition_judgment` to the loop's answer, and the single call already had it from its "unknown". Item 4 resolved all three; no prompt changed.

**`seeded-cataract-day-care-05` is computed in loop mode and exact (₹38,000.00).** Its recorded fourth turn now fails the eye check in `submit_adjudication`: `B1-L001` is tied to the cataract with no eye. The loop resubmits in a new fifth turn, recorded with `dev record-loop`. A claim the engine still refuses for the same cause now routes with `treatment_eye_unknown` (item 5(a), tested in `TestAdjudicate`). **No cassette was deleted.** The refused submission was the run's last turn, so no earlier turn became unreachable, and `TestAgentLoopReplay`'s orphan check passes. Item 5(b)'s deletion approval was not used.

**The wrapped fixture's loop is recorded, and its line fails one check.** Turn 1 was already in the folder; turns 2 to 4 are new. The loop answers 8 of 8 lines right after one refused submission (a wrong clause), and pays the truth's ₹17,852.30. "Every line that pays differently from the truth carries a disagreement" passes. The check that fails is "routes with `lookup_disagreement`". It was written for the single call's recorded answer, which lists two Annexure items the lookup doesn't find, so Sai's rule fires. The loop's answer lists none, so it has nothing to disagree with. The fixtures stand at 3 of 4, and the check is unchanged here: changing it after seeing the result would raise a gated number. Two options are for Sai, and either needs a fresh report run:

- require `lookup_disagreement` only when the answer carries a disagreement, both ways;
- or keep the check for the single call only.

**Decided 4 December, in writing by Sai: the first option.** A fixture requires `lookup_disagreement` only when the answer carries a disagreement; otherwise it passes on its payable and lines being right. The check is now "routes with `lookup_disagreement` exactly when the answer carries a disagreement" (`wrappedChecks` in `evals/extraction/fixtures_eval.go`), in both modes, and "every line that pays differently from the truth carries a disagreement" is unchanged. The fixtures floor rises only through a fresh end-to-end report and `thresholds --eval endtoend`, both runs (session 4's first commits).

**Model calls on 3 December (Pacific): 4,** all `gemini-3.5-flash-lite`: 3 for the wrapped fixture's loop and 1 for `-05`'s fifth turn. No call went to the test half. The optional video re-record was skipped.

## Session 3: small fixes

**Files:**

- The contract: `api/openapi.yaml`. Generated: `internal/api/apigen` (`dev gen`) and `web/src/api/schema.ts` (`dev web-gen`).
- The dev tool: `cmd/dev/main.go` and its test.
- The API: `internal/api/view.go` (`timeline`), and a read of a claim's status events in `internal/claims`.
- The page and its tests: `web/src/App.tsx`, `web/demo/demo.spec.mjs` and `web/e2e/upload.spec.mjs`.
- The relay test helper: `internal/relay/trace_test.go`.

- [x] **`dev down` and `dev reset` stop the app's services too:** `--profile app` on both, so `api`, `relay`, `worker` and `web` stop with the stack. A `cmd/dev` test holds the arguments. `dev ps` gets the profile as well, so it shows them.
- [x] **The timeline from the audit events:** the contract first (item 6), then `getClaim` reads the claim's `claim.created`, `claim.submitted` and `claim.status_changed` events in chain order and returns every status with its time. A test on Postgres takes a claim to `in_review` and sees every status in order, `validating`, `extracting`, `adjudicating` and `in_review` included. A `failed` claim shows its move too. The page lists them as they are.
- [x] **The status line stays in view during processing:** after the submit click, the page moves focus to the `aria-live` status region (scrolling it into view), and `web/demo/demo.spec.mjs` and the e2e test assert it is in the viewport while the claim moves. Re-recording the video is optional and live (see the budget).
- [x] **The relay test helper retries SQLSTATE 40001** a bounded number of times in its `repeatable read` transaction. Production code doesn't change; it runs at `read committed`. A test forces one serialization failure and sees the retry.

Done when:

- after `dev down`, `docker compose ps --all` lists no running app container;
- the API test and `dev web-test` show the full timeline;
- the page's status line is in the viewport during processing (asserted);
- `dev gen`, `dev web-gen`, `dev lint-api` and `dev web-check` pass;
- and `go run ./cmd/dev check` passes.

### Session 3's result (3 December)

- **`dev down`, `reset` and `ps`** pass `--profile app` (`TestStackTasksIncludeTheAppProfile`). With the `api` container up, `dev down` stopped everything and removed the network, and `docker compose --profile app ps --all` listed nothing. The same held after `dev web-test` and `dev demo -replay` had started all four app services.
- **The timeline:**
  - `ClaimStatusEvent.version` is optional in the contract, set only on the current status.
  - `claims.Store.StatusEvents` reads the chain. Every write that changes a status appends its event in the same transaction: the create, submit, `MoveStatus` and `SaveAdjudication`.
  - `getClaim` and `submitClaim` list every status. When the last event isn't the current status, the claim row's status ends the list. That happens in the create response, and in tests that move a row by hand.
  - `TestStatusEvents` passes on Postgres: `in_review` through all six statuses, `failed` after `validating`, and a draft. The pipeline stack test reads the six statuses through the API, with the version on the last only.
  - `dev web-test` checks each item on the page, in order.
- **The status line:**
  - It takes focus, with `tabIndex` -1, and scrolls to the middle of the window after the submit click and on an error.
  - `dev web-test` and `dev demo -replay` (keyless, 22 requests from the cassettes) assert that it is focused and in the viewport after the click, while the claim moves and at `in_review`.
  - The video wasn't re-recorded.
- **The relay test helper** is `isolated` in `relay_test.go`, which `trace_test.go` uses. It retries a 40001 in a fresh transaction, at most 5 times. `TestIsolatedRetriesASerializationFailure` forces one with a concurrent write and passes after the second transaction.
- `dev gen` and `dev web-gen` leave nothing to commit, and `dev lint-api` and `dev web-check` pass.

## Session 4: workflow versioning, replay tests and M3's gate

**Files:**

- Docs: `docs/adr/0023-…` and `CLAUDE.md`.
- The replay test: `internal/workflow/replay_test.go`, with the histories in `internal/workflow/testdata/histories/` (written by the export helper only).
- The dev-half run and the export helper: a stack test in `internal/api`, beside `loop_stack_test.go`.

- [x] **ADR 0023 first** (item 7), with the CLAUDE.md wording Sai approves.
- [x] **The replayer:** confirm the API against SDK v1.52.0's documentation before writing anything (`worker.NewWorkflowReplayer` and its JSON history loader), then `internal/workflow/replay_test.go` replays every history under `internal/workflow/testdata/histories/`. It runs in CI's Go job with no stack.
- [x] **The dev half through the workflow (M3's gate):** a stack test (in the `dev test` stack tests, not CI's, because of the 8 GB machine) runs each of the 56 seeded dev claims through `datagen upload`'s client, the relay and `ClaimWorkflow` on a replay client in loop mode. It uses its own task queue, so `dev app`'s leftovers can't starve it. It compares each claim's stored adjudication, lines and reasons with the end-to-end eval's loop result for that packet. It runs one claim at a time, with `otel-lgtm` stopped.
- [x] **The histories:** from those runs, the export helper writes one history per claim type, plus a not-computable claim, `golden-16` (an inferred stay) and a `step_limit` run (from the existing limit test). These are IDs, counts and enums only, which a test checks by decoding every payload into its known type. A single-mode history comes from the acceptance test's packet.
- [x] **The proof that it guards:** an activity added to `ClaimWorkflow` without a marker fails the replay test, and the same change behind `GetVersion` passes. This is shown once in the session and not committed.

Done when:

- 56 of 56 seeded dev claims reach `in_review` through the stack, with each adjudication and reason set equal to the eval's;
- the committed histories replay in CI, and the unmarked change was shown to fail;
- ADR 0023 is accepted and CLAUDE.md has the approved wording;
- and `go run ./cmd/dev check` passes.

### Session 4's result (4 December)

**First, the wrapped fixture (Sai's decision of 4 December).** The check changed, and then two runs followed:

- the end-to-end report `2026-12-04-a3428480909d`, with fixtures at 4 of 4. Single 42/57 and loop 45/57 exact, strict silent errors 2 and 4, and the verdict still single.
- `thresholds --eval endtoend`, which moved `fixtures_passed` from 3 to 4. Nothing else moved.

**ADR 0023 is accepted, and CLAUDE.md has rule 10 with the approved wording.** Before anything was written, the replayer API was confirmed against SDK v1.52.0 itself (`go doc` and the module source):

- `worker.NewWorkflowReplayerWithOptions`, with the tracing interceptor the worker uses;
- `RegisterWorkflowWithOptions`;
- `client.HistoryFromJSON`, which reads the export's `temporalproto` JSON and discards unknown fields;
- `ReplayWorkflowHistory`.

**M3's gate ran in both modes, not only the loop.** `go run ./cmd/dev workflow-dev-half [single|loop|both]` runs `TestTheDevHalfThroughTheWorkflow`. It ran with `otel-lgtm` stopped and `dev app` down, one claim at a time, on its own task queue and a replay client over the committed cassettes. For each claim it checks:

- the status (`in_review`) and the review task's reasons;
- the stored adjudication: version, claimed, billed, payable, rule pack and reasons;
- every line: label, category, item, treatment, eye, billed and payable.

All of it is compared with the eval's own `AdjudicateMode` result for that packet, and with the committed report's per-claim line. A claim the engine can't run must have no adjudication. Results:

- single: 56 of 56, in 200 s;
- loop: 56 of 56, in 150 s;
- `golden-07` is the only claim skipped, since its member isn't seeded until session 6.

The export run is `-export`. It runs both modes and the step-limit test from a clean tree, so every history comes from one run.

**17 histories are committed in a commit of their own**, written only by `workflow.HistoryExporter`:

- one per claim type in each mode;
- `golden-15` (not computable) and `golden-16` (an inferred stay) in each mode;
- the loop's `step_limit` run.

The exporter refuses any of these:

- a dirty tree;
- a file that already exists;
- a workflow that hasn't completed;
- an identity other than `claims-test`;
- the host name or the home folder anywhere in the file.

The first export attempt was stopped for exactly that last reason. The sticky task queue's name (host and UUID) is recorded in each `WorkflowTaskScheduled` event, so an export run now turns sticky execution off (`worker.SetStickyWorkflowCacheSize(0)`).

`internal/workflow/replay_test.go` does three things:

- pins the 17 names;
- replays each history with no stack;
- decodes every payload (activity inputs and results, signals, markers and the workflow's input and result) into its known Go type with unknown fields refused, and fails on an event type it doesn't know or on a URL, token or key pattern.

**The guard was shown once and not committed.** A second `CheckPacket` call after `NormalizeClaim` with no marker failed all 17 replays: "single-seeded-medical-01 no longer replays; put the change behind workflow.GetVersion (ADR 0023): [TMPRL1100] lookup failed for scheduledEventID to activityID". The same call behind `GetVersion("guard-proof", DefaultVersion, 1)` replayed all 17, and the change was reverted.

No model call was made, and no cassette, report, threshold, truth or golden case was edited by hand.

## Session 5: the review decision

**Files:**

- Docs: `docs/adr/0024-…`.
- The contract: `api/openapi.yaml` and the generated code.
- The schema: `db/migrations/000006_review_decisions.up.sql` and `scripts/db-check.sh`.
- The decision path: the review handlers in `internal/api`, the decision and lease methods in `internal/claims`, the signal kind in `internal/relay`, the wait in `internal/workflow/claim.go`, `RecomputeClaim` in `internal/pipeline`, and the new actions in `internal/audit`.

- [x] **ADR 0024** (item 9) and **the contract first:** `InputChange.field` as an enum, the decision reason codes, `listReviewTasks`' order (by settlement deadline, then time waiting), then `dev gen` and `dev lint-api`.
- [x] **Migration 000006** and `scripts/db-check.sh` in one commit (see "Data").
- [x] **`listReviewTasks`, `claimReviewTask` and `decideReviewTask`,** with tests for every role: a reviewer can do all three; an admin can list but not decide; a submitter can do none. Also tests for a lease held by another reviewer (409), an expired lease, a stale claim version, a change to an unknown field or line (422), a task with no waiting workflow (409 `no_waiting_workflow`), and a decision written with its outbox row and audit event in one transaction.
- [x] **The relay and the workflow:** `reviewDecided` becomes a signal, and `ClaimWorkflow` waits for it after `AdjudicateClaim`, under a marker. Its new branches add histories, exported as in session 4.
- [x] **`RecomputeClaim`:** the stored inputs with the changes applied, the engine and `Route`, then version N + 1 and its task, idempotent. The engine runs only on stored inputs and the changes, and makes no model call.

Done when an acceptance test on `seeded-surgery-implant-03`, on a replay client:

- leases the task, overrides one line's category with a reason, and sees version 2 with the engine's new payable, a new task, the model's value kept beside the change, and audit events for each step;
- approves version 2, and its workflow reaches finalize (session 6);
- and `go run ./cmd/dev check` passes.

## Session 6: the ledger at finalize

**Files:**

- The schema: `db/migrations/000007_ledger.up.sql` and `scripts/db-check.sh`.
- The ledger and the cover read: in `internal/claims`.
- Finalize: `FinalizeClaim` in `internal/pipeline`, and the step in `internal/workflow/claim.go`.
- Docs: ADR 0022's amendment and the data-model row in `docs/plan/architecture.md`.
- The seed, only if `golden-07` is seeded: `cmd/datagen/seed.go`.

- [x] **Migration 000007** (`ledger_entries`) and db-check, the `balance_changed` amendment to ADR 0022, and the cover read (`claims.Store.Cover`) taking earlier use from the policy year's entries.
- [x] **`FinalizeClaim`** (item 10): the policy year's lock, the engine re-run against the current balance, then the entries and `decided` (with `decided_at`) and `claim.decided`, or a `balance_changed` version and a new task. All in one transaction and idempotent.
- [x] **Two claims on one policy year, decided at the same time:** the test forces both lock orders, as `TestCompleteAndSubmitNeverBothCommit` does. The second finalize sees the first's entries. If its payable changes, it routes with `balance_changed` and is never paid a different amount.
- [x] **`golden-07`** (earlier use this year) can now be seeded with a ledger entry instead of being skipped. If it is, session 4's run gains it (57 of 57). `datagen seed` writes `db/seed/scenarios.sql` only when the file doesn't exist, so the session either adds an explicit flag to rewrite it, or asks Sai before deleting the file and writing it again. Either way the file is never edited by hand, and the test that regenerates it from the specs still holds.

Done when:

- the acceptance test's approved claim is `decided`, with its ledger entries and its audit chain checked by `dev db-check`;
- the race test passes in both lock orders;
- and `go run ./cmd/dev check` passes. Sessions 5 and 6 merge as one PR.

### Sessions 5 and 6's result (4 December)

**ADR 0024 and the contract came first.** Then each migration was committed with its db-check lines and grants in the same commit:

- 000006: `review_decisions`, `input_changes`, and the task's lease and `awaits_decision` columns;
- 000007: `ledger_entries`, insert-only, with `balance_changed` added to ADR 0022's closed set.

`dev db-check` has 158 checks, and it passed after the acceptance test had decided its claim.

**The decision path** (`internal/claims/review.go`, `internal/api/review.go`):

- **The queue** is ordered by submission (the settlement deadline is a fixed time after it), then by the task's age. Its cursor is opaque.
- **The lease** lasts 30 minutes and renews when its holder takes it again. An expired lease shows as open.
- **A decision is checked:**
  - against the closed lists (`review.CheckDecision`): an unknown field is a 400 from the contract's enum, and the other refusals are 422 with a pointer;
  - then, under the claim's lock, against the lease, the reviewer's own claims, `awaits_decision` (else `409 no_waiting_workflow`), the claim's version and each line.
- **One transaction holds** the decision, its changes (each with `model_value`), the task's move to `decided`, `review.decided` and the `reviewDecided` outbox row, which carries the decision's ID alone.
- **The handlers are tested for every role,** and for each refusal the plan lists.

**The workflow** gets `GetVersion("review-decision", DefaultVersion, 1)` before `AdjudicateClaim`. Under it, the task is opened with `awaits_decision`, and the workflow then waits for `reviewDecided` signals:

- a signal repeated by its event or its decision is ignored;
- `correct` or `override` runs `RecomputeClaim` and waits again;
- `approve` runs `FinalizeClaim`, and the workflow ends once the claim is decided.

Both steps make no model call:

- **`RecomputeClaim`** applies every decision's changes, in decision order, to the stored draft and classification. It runs the engine and routing, then writes version N + 1 and its task. It is idempotent through `review_tasks.decision_id`.
- **`FinalizeClaim`** locks the claim, then takes the policy year's advisory lock, then reads the cover, so it sees every entry committed before it. It reruns the engine. If the payable, each line's payable and each adjustment equal the approved version's, it writes the entries and `decided` with `decided_at`, plus `ledger.written`, `claim.decided` and `claim.status_changed`. Otherwise it writes a version routed with `balance_changed`, on a new task.
- **`claims.Store.Cover`** reads earlier use as sums over the ledger: `paid` per policy year, and the sub-limit kinds per year and member.

**Tests:**

- **The race test** (`TestFinalizeTwoClaimsOnOneYear`) holds the year's lock and queues the two finalizes behind it in a set order, checked with `pg_blocking_pids`. It passes in both orders. The first claim is decided. The second sees the first's entry, so its engine pays less. It goes back to a person with `balance_changed` and a ledger of zero, and finalizing it again finds the same task.
- **`TestClaimWorkflowWaitsForDecisions`** covers a recompute, a duplicate signal, an approval and a `balance_changed` finalize in the test suite.
- **The acceptance test** (`TestAReviewerDecidesAClaimThroughTheWorkflow`, `go run ./cmd/dev workflow-review`) sends `seeded-surgery-implant-03` through the API, relay and workflow on a replay client:
  1. Version 1 pays the eval's figure.
  2. A reviewer leases the task and overrides the implant line's category to `road-ambulance` (`wrong_category`).
  3. Version 2 pays exactly what the engine pays on the eval's draft and classification with that change, which is less than version 1 under C.I.1.1(v)'s ₹2,000 limit. The task is new, and the stored change keeps the model's `implants-devices`.
  4. The reviewer approves version 2, and the claim is `decided`. Its one `paid` entry is version 2's, and the audit chain has each `review_task.opened`, `review_task.leased` and `review.decided`, then `ledger.written` and `claim.decided`.

The acceptance test logged:

- version 1 pays ₹1,28,365.25;
- version 2 pays ₹1,01,860.25 with `B1-L005` as `road-ambulance`.

The difference is ₹26,505: the ₹27,900 over the limit, less the 5% co-payment.

**The test member.** The acceptance test runs on a policy of its own: `db/seed/dev.sql`'s SYN-AS-000003, with the scenario's year, sum insured and continuous cover. Ledger entries are never deleted, so the seeded scenarios' years are never spent.

- Its cumulative bonus is ₹1,00,00,000, so the cover cap doesn't bind for about 80 local runs. The wording allows no such bonus; it is a test fixture.
- The sub-limits come from the sum insured, so the engine pays what the eval pays.
- When the test reports the year spent, `dev reset` clears it.

**The stack tests waited for a workflow to complete,** and those workflows now wait at `in_review`:

- the API stack tests wait until `AdjudicateClaim` has completed (`waitForReview`), then terminate the workflow when they end;
- the relay's end-to-end test delivers a `reviewDecided` signal through the relay, and its workflow ends.

Each stack test passed when run alone.

**`golden-07` is seeded.** `datagen seed` gained `-rewrite`, and earlier use is now written as `opening` ledger entries keyed by the scenario and kind. `golden-07` gets one `paid` entry of ₹4,00,000. The file was written again only by `go run ./cmd/datagen seed -rewrite`, and `TestScenarioSeedMatchesTheSpecs` still regenerates it.

**M3's gate ran again** (`go run ./cmd/dev workflow-dev-half both`). Each claim is now compared once its workflow has finished `AdjudicateClaim` and waits for a reviewer, and the workflow is ended when the test ends. Results, against the end-to-end report `2026-12-04-a3428480909d`:

- single: 57 of 57, in 516 s;
- loop: 57 of 57, in 806 s;
- `golden-07` pays the eval's ₹95,000 with `cover_exceeded`, reading its earlier use from the opening entry.

Both runs were slower than session 4's because the eval checks ran beside them.

**One history is added,** `single-review-seeded-surgery-implant-03`. It was exported by `go run ./cmd/dev workflow-review -export` from a clean tree. It carries:

- the `review-decision` marker;
- both `reviewDecided` signals;
- `DecisionOutcome`, `RecomputeClaim` and `FinalizeClaim`.

The replay test pins it beside the 17 from session 4, which still replay without the marker: the old command sequence. `workflow-dev-half -export` is now refused, because the dev half's workflows wait for a reviewer and none completes.

No history covers the `balance_changed` path. It runs the same commands as a recompute (an activity, then a wait), and `TestClaimWorkflowWaitsForDecisions` covers it.

No model call was made, and `internal/rules`, the rule packs, cassettes, reports, thresholds, truth, golden cases and the existing histories didn't change.

## Session 7: the reviewer's page

**Files:**

- The audit endpoint: `ListAuditEvents` in `internal/api`.
- The page: a reviewer's view in `web/src/`, with no new package.
- The browser test: `web/e2e/`, and its Go driver beside `internal/api/web_stack_test.go`.

- [x] **`listAuditEvents`** (reviewer and admin), built and tested, for the page's audit trail.
- [x] **The page, in `web/`, still one page with no router:** a reviewer's token shows the queue (reasons, claim value, time waiting); a task's claim, with flagged lines first, each line's category, payable, clauses and confidence, and each adjustment's explanation; the audit trail; and a decision form (approve, correct or override, reason codes, changes by field). It never shows an input for a total. No new npm package: if one is needed, ADR 0021's table and Sai's approval come first.
- [x] **`dev web-test` extends:** the reviewer takes `seeded-surgery-implant-03` from `in_review`, overrides one line, sees version 2 and approves it, and the claim reaches `decided`. Keyless, with the model queue served from cassettes.

Done when `dev web-test` and `dev web-check` pass, the decision through the page equals session 5's acceptance result, and `go run ./cmd/dev check` passes.

### Session 7's result (5 December)

**Two fixes from #57 came first**, in their own commits.

- **The review test's member.** `TestAReviewerDecidesAClaimThroughTheWorkflow` no longer runs on dev.sql's SYN-AS-000003, whose ₹1,00,00,000 bonus the wording doesn't allow.
  - Each run writes a fresh policy, year and member as `claims_owner` (`internal/api`'s `freshCover`), from `datagen`'s seed plan for the scenario. The year, sum insured (₹5,00,000), bonus (none) and continuous cover are the spec's, so the ledger never accumulates across runs.
  - Version 1 still pays the eval's ₹1,28,365.25, and version 2 ₹1,01,860.25.
  - SYN-AS-000003 is gone from `dev.sql`, since nothing else used it. A database that loaded it keeps the rows until `dev reset`.
  - The owner's URL reaches the tests as `TEST_OWNER_DATABASE_URL`: `dev test` fills it from `.env`, and CI's Database job sets it. Where `TEST_S3_REQUIRED` is set, a test without it fails rather than skips.
- **The `balance_changed` history.** `TestABalanceChangedClaimGoesBackToAPerson` follows the race test's path on the stack.
  - Two `seeded-surgery-implant-03` claims go on one fresh year, whose opening entry leaves one payable and a half of cover.
  - Both version 1s pay the eval's ₹1,28,365.25.
  - Once the first is paid, the second's finalize routes version 2 (₹60,973.49) with `balance_changed` and pays nothing. Version 2's approval decides it with one `paid` entry.
  - Its history, `single-balance-changed-seeded-surgery-implant-03`, was exported by `go run ./cmd/dev workflow-review -export` from a clean tree at `fa9b085`. That run kept the review's history as it was: the export helper now keeps a committed history and writes only the missing.
  - The replay test pins 19 histories, and all replay.
  - The history and its pin are a second commit, because an export needs the test committed first.

**`listAuditEvents`** is built for reviewers and admins.

- It returns the claim's chain in order, a page at a time (`audit.ListAfter`), behind an opaque cursor.
- Hashes are in hex, the first event has no `prevHash`, and details hold exact integers and strings.
- Tests cover:
  - each role;
  - paging;
  - a 404 for an unknown claim;
  - a 400 for a bad cursor;
  - an amount beyond 2^53 written exactly.
- `streamClaimEvents` is now the only operation answering 501.

**Two additions to the contract,** both optional for a caller, which the plan didn't list:

- `ReviewTask.claimedPaise`, the claim value the queue shows;
- `listReviewTasks`' `claimId` filter.

The queue runs oldest submission first, and test leftovers fill a long-lived stack, so the task a recompute opens is otherwise pages away.

**The review desk** (`web/src/Review.tsx`) is on the same page, with no router and no new package.

- **The token decides the view.** The page reads the role from the token's payload only to choose a view; the API checks every call. A submitter's token shows the form, and a reviewer's or an admin's shows the desk. An admin can't take or decide a task.
- **The token field** moved out of the claim form into the page's state, keeping its label and masked type, so the demo's selectors hold.
- **The queue** shows each task's claim, version, reasons, claimed amount, time waiting and status. It has "Load more" and a claim filter.
- **A task's claim** shows:
  - its reasons and totals;
  - the lines, flagged first: a line is flagged when it has draft flags or an engine flag names it. Each line shows its category, payable, clauses, confidence and flags.
  - the claim-level flags;
  - each adjustment's explanation and clause;
  - the audit trail.
- **The decision form** takes the outcome and the reason codes each outcome allows. It also takes changes by field, with a line picker for line fields, and amounts typed in rupees and sent as paise. It has no input for a total, and the browser test checks that.
- **After a decision,** the page reads the claim's tasks and status every two seconds. It offers "Take version N" when a recompute opens a new task, and shows the claim decided when finalize is done.

**`dev web-test` extends** to the decision. The worker is pinned to `AGENT_MODE=single`, whatever `.env` says, and stays keyless. The claim's member has a fresh year. After the upload, a second Playwright test (serial, with a reviewer's token minted for another subject):

1. checks the queue's first page against the API, then finds the claim by its ID and takes its task;
2. checks the lines in flagged-first order, the adjustments and the audit trail (ending in `review_task.leased`) against the API, and that the form has no total input;
3. overrides the implant line to `road-ambulance` with `wrong_category`;
4. takes version 2, sees the line's new category and payable, and approves it;
5. sees the claim decided.

The Go driver then checks the database against the eval and the engine:

- version 1 pays the eval's figure;
- version 2 pays the engine's on the override;
- the claim is `decided`, with two tasks and version 2's one `paid` entry.

**The result.** `go run ./cmd/dev web-test` passed on 5 December, with otel-lgtm stopped. Both Playwright tests passed, in 35.9 s together, and the Go driver passed in 77 s:

- version 1 pays ₹1,28,365.25 (12836525 paise), the eval's figure;
- version 2 pays ₹1,01,860.25 (10186025 paise), the engine's on the override;
- the claim is `decided`.

These are session 5's acceptance figures. The claim made 15 model requests, every one answered from a committed cassette. `dev web-check` passed, and so did `go run ./cmd/dev check` (vet, lint, the API lint and all 24 test packages, with the stack tests).

The first runs found three things, all fixed:

- **`dev web-test` stops otel-lgtm.** Starting the app's services starts it too, because they depend on it, so the test now stops it after they're up.
- **The keyless wait is now five minutes, up from two.** On this machine a recreated worker took three minutes to reach Temporal.
- **The decision form's Field and Line selects** are named by their captions alone (`aria-labelledby`). A wrapping label had added the selected option's text to the select's name ("Field Line amount (₹)"), which a screen reader would announce and which made the test's `getByLabel("Line")` match both selects.

No model call was made, and `internal/rules`, the rule packs, cassettes, reports, thresholds, truth, golden cases and the existing histories didn't change.

## Not this week

- Weeks 7 and 8, in the order above: prompt v2 (if decided), asking for missing documents with checklist v2, the adversarial set with cross-bill deduplication, degraded scans and two-pass agreement, dashboards and alerts, and the test half once.
- The document viewer beside the lines (it needs page images served to the browser), the live events endpoint, `decided` to `closed` with the letter, and the 15-day timer's escalation.
- The clause table, `get_clause`, `search_clauses` and the MCP server (on architecture.md's cut-first list).
- The "payable within a margin of a limit" routing reason: the engine doesn't report how near a limit it was.
- **Test leftovers on a long-lived stack:** `dev app`'s relay turns the database tests' outbox rows into workflows (week 5, session 4). Session 4's run uses its own task queue to avoid them. A fix, such as tests marking their rows or the relay skipping `test-*` principals, needs its own decision.
- No real documents, ever ([ADR 0006](../adr/0006-synthetic-data-only.md)), and no new Go dependency.

## Done by the end of week 6

- [x] The end-to-end eval counts a wrong payable as caught only by a reason related to its cause, gates that count, and the loop's verdict has been re-applied under it.
- [x] The wrapped fixture passes in both modes, and `seeded-cataract-day-care-05`, `golden-38`, `-43` and `-47` are resolved or explained.
- [x] `dev down` stops everything, the page shows every status, and its status line is visible while a claim moves.
- [x] `ClaimWorkflow` changes are guarded by replay tests on committed histories, and the dev half runs end to end through the workflow.
- [x] A reviewer can lease a task, correct or override an input, approve the recomputed adjudication, and see the claim `decided` with its ledger entries.

## Review notes, 3 December

Changes from Sai's brief and from week 5's lists, and the checks behind them.

| Change | Where | Why |
| --- | --- | --- |
| The stricter measure attributes reasons in the eval, not in `Route` | Decide first item 1; session 1 | The line-level evidence already exists (line flags, confidence, labelled disagreements, engine flags' `LineID`), so no contract, routing or ADR 0022 change is needed to measure |
| A cause must move the payable on its own | Decide first item 1 | Otherwise a difference that moves no money (week 5's EYE DRAPE at ₹0) would count as an error |
| The stricter ceiling starts at its first value | Decide first item 2 | The writer refuses to raise a ceiling and nothing may be lowered to pass, so starting at zero would fail the first honest report |
| The verdict is re-applied by a rule written before the run, both ways | Decide first item 3 | The loop's three condition misses and the single call's two cataract lines may both count, so neither outcome is assumed |
| The no-summary routing rule is offered before prompt v2 | Decide first item 4 | The loop's "no" with no history on the page is the likely cause, a code rule costs no model call, and a prompt never guarantees |
| `cataract-day-care-05`'s refusal is a hypothesis, checked first | Decide first item 5; session 2 | `engineRefusal` maps every `Facts.Lines` refusal to `extraction_check_failed`, including the eye check; whether that is what happened is unverified |
| Re-recording any dev claim needs Sai's written approval to delete cassettes | Decide first items 5 and 13 | Orphaned cassettes fail the replay tests, and rule 9 forbids deleting them without it |
| The timeline's `version` becomes optional | Decide first item 6 | Status-change events carry `from` and `to`, no version, and the contract requires one |
| Versioning moves first among the rest | The order for the rest | The decision and the missing-documents wait are the first long waits, and a deploy can't terminate a waiting claim |
| M3's gate is run through the workflow, and gives the histories | Decide first item 8; session 4 | Architecture.md's gate is 50 claims end to end, and only one packet goes through the stack today |
| A new task for each recomputed version | Decide first item 9 | A person approves the payable they see, and nobody types a total |
| Tasks carry `awaits_decision`, and old ones answer 409 | Decide first item 9; Data | Every claim already `in_review` has a finished workflow, a signal would wake nothing, and the API can't ask Temporal (rule 3) |
| A flip of the default changes `.env.example` too | Decide first item 3 | `.env.example` sets `AGENT_MODE=loop`, and `dev up` never changes a variable an existing `.env` already has |
| An insert-only ledger with an advisory lock | Decide first item 10 | It keeps money insert-only for `claims_app`, and `idempotency_keys` already uses the same lock |
| `balance_changed` routes, never pays a different amount | Decide first item 10 | Architecture.md requires finalize to re-check the cap; a changed payable needs a person |
| The test half waits for week 8 | Decide first item 14 | Any tuning after it would spend the held-out half |

## Sources

Checked in the repo on 3 December 2026, at `18e3fc5`:

- `evals/endtoend/endtoend.go`, `verdict.go` and `thresholds.go` (the silent-error count, the verdict, the ceilings); `evals/reports/endtoend/2026-12-03-5b1fde07d452.md` and `evals/thresholds-endtoend.yaml`;
- `internal/review/route.go` (`Route`, `Input`, the reason codes, `ConditionNeedsJudgment`); `internal/rules/result.go` (`Flag.LineID`); `internal/extraction/classifier.go` (`ClassifiedLine`, `Disagreement`);
- `internal/agent/facts.go` (`engineRefusal`), `internal/rules/check.go` (`checkLines`' eye check);
- `evals/extraction/cassettes/agent_loop` and `line_classifier` (the `pre_existing` counts, by text search);
- `internal/workflow/claim.go` (`agentModeChange`), `go.mod` (`go.temporal.io/sdk` v1.52.0);
- `internal/api/view.go` (`timeline`), `internal/api/server.go` (the five 501 operations), `internal/claims/status.go` and `internal/audit/audit.go` (the status-change details), `api/openapi.yaml` (`ClaimStatusEvent`, `ReviewDecisionRequest`, `InputChange`, `ReviewOutcome`);
- `db/migrations/000004_adjudication_and_review.up.sql` (`review_tasks`), `scripts/db-check.sh` (`audit_events=ra`);
- `cmd/dev/main.go` (`down`, `reset`), `cmd/evalrunner` (no `--release` for `endtoend`), `evals/extraction/split.csv` (57 dev, 55 test).

- [Week 5's plan](week-5.md), its session results and its open items; [week 4's postponed list](week-4.md).
- [Architecture and design plan](architecture.md): the lifecycle, the review UI, the ledger, the evaluation strategy and the milestones.
- [ADR 0016](../adr/0016-gemini-free-tier-for-development.md), [0020](../adr/0020-line-classifier-first-then-the-agent-loop.md), [0021](../adr/0021-web-app-built-in-a-pinned-node-container.md) and [0022](../adr/0022-review-routing-reasons-and-thresholds.md).
