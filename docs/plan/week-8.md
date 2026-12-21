# Week 8 · Dashboards, degraded scans, the freeze, the test half once and the wrap-up

By the end of week 7, a claim missing a document is asked for it, lines repeated across bills are caught, the adversarial set's dev half is recorded and scored, and test claims no longer fill a long-lived stack. Every figure so far comes from the half the project was tuned on. Week 8 adds the operator's view (dashboards and alerts), settles what week 7's figures left open, reads degraded scans if the quota allows, freezes everything, runs the test half once, and writes down what it found.

Drafted 8 December 2026 against the repo at `e98f07f` (main after #67; see "Review notes"). Sai merged it as #68 and **accepted the "Decide first" items as written on 8 December**, with the notes marked "Sai, 8 December" beside items 2, 5, 6, 8, 10 and 13.

## Where the week starts

Checked in the repo on 8 December, at `e98f07f`:

- **The latest reports,** both on the dev half.
  - End-to-end `2026-12-08-88b8cc9ce793`: payable exact is 48/57 for the single call and 49/57 for the loop (15/22 golden packets each). Lines are 719 and 731 of 753. Silent errors are 0 on both looser counts, and strict 2 and 0. Both compute 54 claims and route 56 and 52. Requests per claim are 11.0 and 13.7. The verdict is the loop.
  - Extraction `2026-12-06-404d67b809bc`: 437/437 pages, 326/326 parts, checklist 271/277, `checklist_v2` 440/487, and the classifier's categories 748/753.
  - The adversarial set's dev half: caught 14/15 and 15/15, payable exact 12 and 11, strict silent errors 1 and 0.
- **The test half is untouched.** No model has seen it. It is 55 synthetic claims (30 golden, 25 seeded) and 15 adversarial ones.
- **Running it isn't built.**
  - `evalrunner endtoend` has no `--half` or `--release`: it replays the dev half only.
  - `evalrunner extraction` accepts `--half test --release`, only in `live` mode, which **writes nothing**. It refuses to start when the run needs more calls than the day has left, and a run stopped midway keeps no answer.
  - `endtoend.LatestReport` takes no half, so a test-half report in `evals/reports/endtoend/` would become what CI compares the dev replay with.
- **Metrics and alerts.**
  - The services export traces only: no Go code records an OpenTelemetry metric.
  - `grafana/otel-lgtm:0.41.2` holds Grafana 13.3.1, with the PostgreSQL data source bundled and provisioning folders for data sources, dashboards and alerting under `/otel-lgtm/grafana/conf/provisioning/`. Nothing of ours is provisioned.
  - `review_tasks` has `created_at` and no due time. No target for a review task exists anywhere, and the 15-day settlement timer isn't built.
  - A claim whose step gives up is `failed`, with the reason code in its `claim.status_changed` event. A document request has its `due_at` (migration 000008).
  - Roles are created by `db/init/01-roles.sql`, which Postgres runs only on an empty volume.
- **`checklist_v2` would ask 51 of the 57 dev claims,** against 31 for today's gating list.
  - Items iii (admission advice or prescription) and xi (bank details) are asked of 51 each, vii (investigation report) of 33, and i, ii and vi of the 22 golden packets.
  - **Only the 12 seeded `-09` and `-10` specs print bank details, an admission advice, a prescription or an investigation report,** six of them dev. So the 51 measures what the generator prints, not what a submitter forgot.
  - By `scoreChecklistV2`, a miss can only be a requirement the packet derives differently from the truth, because presence comes from page types, all 437 right. The packet derives no investigation requirement and judges KYC by the claimed amount.
- **The confidence floor is 90 in both modes, and a line at 90 isn't flagged.** In the dev half's committed classifier answers, 273 of 755 lines carry exactly 90 (58 cassettes, one claim re-asked and so counted twice). The report puts 704 right and 8 wrong in the 90 to 100 band and doesn't split 90 from the rest. The adversarial set's one miss, `disguised-item-01` in the single call, sat at 90.
- **Pages with no text layer** are read (the model gets the page as a PDF), but nothing can ground them: the amount, row and facts checks record "not checked", the claim routes with `page_without_text_layer`, and the code's instruction scan sees nothing. No packet in any set has such a page. `llm.Request` already has a `Sample` index, which changes the request hash and is never sent to the model ([ADR 0014](../adr/0014-record-and-replay-model-calls.md)). No temperature is set.
- **The documents to bring up to date.** The README's Status section still says "Week 1". [docs/demo.md](../demo.md) says the page's timeline shows two entries, which week 6's session 3 changed. The demo video was recorded before the status line stayed in view.
- **The latest** migration is 000008 and the latest ADR is 0026. 21 workflow histories replay.

## The week's scope

**In Sai's order, 8 December:**

1. Dashboards and alerts: review tasks past their target, failed workflows, and document asks past their due time. No model calls (session 1).
2. Decisions from week 7's data: whether `checklist_v2` gates the ask, and the confidence floor's boundary recorded as an open question (session 2).
3. Degraded scans and two-pass agreement, with their own ADR (session 3). **The first thing cut if quota days run short.**
4. The freeze, with `endtoend --release` built (session 4).
5. The test half, once, and the honest report (session 5).
6. The wrap-up: the README's results, architecture.md's "as built" section, a re-recorded demo and a current runbook (session 6).

**Every session:**

- Synthetic data only.
- Golden cases, specs, the generator's truth, cassettes, reports, thresholds and histories change only as rules 8 to 10 allow.
- Any schema change is a new migration.
- The worker is stopped during any recording and during the test-half run.
- No test-half packet is sent to a model before session 5.
- `go run ./cmd/dev check` passes.

**Cuts, in this order, if the week runs long:**

1. Session 3, whole (item 8).
2. Session 1's alert rules. The dashboard and its views stay.
3. Session 6's new video. The README, the "as built" section and the runbook stay, and the README says the video predates the freeze.

Never the freeze, the test half or the honest report ([architecture.md](architecture.md), "Never cut").

## Decide first

- [x] **1. The dashboards read Postgres, through a role of their own.** Recommended, as ADR 0027:
  - A role `claims_dashboard` that can `SELECT` from a few views and nothing else. The views hold IDs, statuses, reason codes and times: no name, no amount, no document text.
  - Grafana's bundled PostgreSQL data source, one dashboard and the alert rules, all provisioned from files in the repo. Each file is mounted on its own, so the image's own provisioning stays.
  - `db/init/01-roles.sql` creates the role on a fresh volume and in CI, and `dev up` creates it, idempotently, on a volume that already exists. Migration 000009 adds the views and grants, and `db-check` gains them. The password is `CLAIMS_DASHBOARD_PASSWORD`, in `.env.example`.
  - **No new Go dependency,** and the figures are the system of record's own.

  The alternative is OpenTelemetry metrics, as architecture.md's pipeline describes: it needs the metric SDK and the OTLP metric exporter (two new modules, so Sai's approval), plus a periodic query in one service to feed the gauges.
- [x] **2. The three targets are product choices, so Sai sets them.** Proposed:

  | Alert | Proposed rule | Why |
  | --- | --- | --- |
  | A review task past its target | Undecided, and its claim was submitted more than 10 days ago | The wording settles within 15 days of submission, so this leaves five. Which time that counts from is open ([ADR 0025](../adr/0025-asking-for-missing-documents.md)); `submitted_at` is the earlier, so it warns sooner |
  | A failed or stuck workflow | A claim that became `failed` in the last 24 hours, or one in `submitted`, `validating`, `extracting` or `adjudicating` unchanged for over 2 hours | `failed` has no way out in the status chain, so without a window one failure would hold the alert on for good; the dashboard still lists every failed claim. A rate-limited step gives up after an hour without progress. A workflow that breaks without moving its claim shows only as stuck |
  | An ask past its due time | Still `awaiting_documents` 5 minutes after `due_at` | The workflow's timer moves the claim on, so one that stays is a stuck workflow |

  - Every view leaves out test claims (`created_by` starting `test-`, [ADR 0026](../adr/0026-skip-test-claims-on-the-dev-stack.md)). Without that, this machine's leftovers would hold every alert on.
  - Alerts show in Grafana only. Nothing sends an email or a message anywhere.

  **Sai, 8 December:** the proposed targets: 10 days, 24 hours / 2 hours, 5 minutes.
- [x] **3. `checklist_v2` doesn't gate the ask.** Recommended, because the dev figures can't support it:
  - its 90.3% is lowered by conditions that aren't known before extraction, and the ask comes before extraction;
  - what it would add to the ask is mostly items iii and xi, which only six dev packets print, and ii, which no golden packet prints. The 51 of 57 says nothing about how often asking would be right;
  - bank details are for paying a claim, not for adjudicating it.

  It stays scored, and ADR 0025 gains an addendum saying so. The alternative is to add ii, iii and xi to the gating list, on the ground that the wording requires them: then at least 51 of 57 claims wait, and the stack runs, the page test and the demo change with it, before the freeze.
- [x] **4. The floor stays at 90 through the release.** Session 2 records the boundary as an open question and changes nothing. Only dev-half evidence may decide it, after week 8: how many lines at exactly 90 are wrong against those above, and how many more claims a floor of 91 would send for `low_confidence`. Never the adversarial set, and never the test half. Recommended, because moving it now would be moving it on one miss from a set nothing is tuned on.
- [x] **5. The degraded set is a set of its own,** as the adversarial one is: `evals/extraction/degraded/`, with its list of packets, its own append-only `split.csv`, its cassettes, and its own report keys. Adding to the dev half would move `claims: 57`, which both writers refuse.
  - 25 dev and 25 test, each a degraded rendering of a scenario from the same half, chosen by a rule written before any result. The truth is the base scenario's.
  - **Rule 9** needs a sentence. Proposed: "The cassettes under evals/extraction/degraded/cassettes/ change only by a run of `dev record-degraded`, from a clean tree; never by hand, never deleted without Sai's written approval in the PR."
  - **The degraded test half isn't run in week 8.** The brief's test run is 55 synthetic and 15 adversarial claims. The README says the degraded figures are dev-half ones. The alternative adds 25 packets to session 5, about 400 calls and one more day.

  **Sai, 8 December:** the rule 9 sentence is approved word for word. Session 3 adds it to CLAUDE.md.
- [x] **6. The second pass is the same request with `Sample` 1.** Recommended, as ADR 0028: only a page range with a page that has no text layer is extracted twice, so no text-layer request changes.
  - **What it measures is the model's own variance, not an independent reading.** A misreading the model repeats passes. The report counts the wrong values both passes agreed on, so the weakness is a figure and not a footnote.
  - **A disagreement** (an amount, quantity, unit price or date that differs, or a line only one pass has) keeps the first pass's value and flags the line `passes_disagree`, a new reason (an ADR 0022 amendment). Nothing is averaged, and the second pass moves no money.

  The alternative is a second pass that differs in what it sees, a re-rendered page or one page a request. That is more independent, and also a second input path to build and to get right.

  **Sai, 8 December:** session 3's one live packet must also show whether two passes of the same request can differ, since no temperature is set. If they never differ, ADR 0028 says so, and `passes_disagree` is reported as untested, not as a safeguard.
- [x] **7. Degradations are drawn by our own Go code,** from PDFium's rendering: rotation, skew, blur, noise and low contrast, in integer arithmetic so the bytes are the same on Linux and Windows. Most become image-only PDFs written by gopdf (pdfcpu stamps the time into what it writes), and a few JPEG photos, so the photo path is measured too. **No new dependency** (`golang.org/x/image` is only indirect today). Existing packets' pinned hashes don't move.
- [x] **8. When session 3 is cut.** Proposed: it is cut, whole, if Sai can't give it two quota days **beyond** session 5's five and session 6's one, or if its recording isn't complete after two. Cut means nothing of its code merges, because the freeze must not hold an unmeasured path; the ADR stays as proposed, and the README says degraded scans weren't built.

  **Sai, 8 December:** keep session 3, with the two-day cap.
- [x] **9. The freeze takes the project as it is.** Recommended: no last round of tuning. The known misses stay and are reported:
  - the single call doesn't tie two cataract claims' eye drops to the operation;
  - "Equipment Charges" in an ICU stay was missed on two adversarial claims;
  - disguised non-payable items are paid, mostly with the line marked for a person;
  - the code's instruction scan catches 2 of the 8 instruction plants.

  The alternative is one more prompt change on the dev half. It costs a re-record (about a day), and week 7's v2 shows it can lose more than it gains.
- [x] **10. The test half's answers are stored, committed and final,** as ADR 0029. It amends ADR 0014 (`live` writes nothing) and the code's rule that no cassette is written or read for the test half. Without a store, a day's limit would throw away every answer and force a second asking.
  - Each answer goes to `evals/release/cassettes/<job>/<hash>.json` as it arrives, and is never asked again: a schema failure, a refusal and a `max_tokens` stop are answers. A 429, a 5xx and a timeout are not.
  - **Rule 9** needs a sentence. Proposed: "The files under evals/release/ and evals/reports/release/ change only by a run of `endtoend --release`; never by hand, never deleted, and a release report is never written twice."
  - The report goes to `evals/reports/release/`, outside what CI's dev `--check` and both threshold writers read. No threshold is ever made from it.
  - `evalrunner extraction --release` is removed, so there is one way to send the test half.

  The alternative keeps the answers under git-ignored `out/`. Nobody could then replay the honest figures, and a cleanup could lose them midway.

  **Sai, 8 December:** the rule 9 sentence is approved word for word. Session 4 adds it to CLAUDE.md.
- [x] **11. What may be fixed once the test half has started.** Proposed:
  - A bug that **stops** the run may be fixed only if every stored answer still answers a request the run builds, and no dev-half figure moves. The fix goes into the manifest as an amendment, with its commit and Sai's written approval, and the report lists it.
  - A bug that doesn't stop it is not fixed. The report states it, with its effect.
  - Anything else (a fix that would change a request, a model withdrawn or renamed, a changed quota) stops the run, and Sai decides. A partial run is never scored.
- [x] **12. The verdict on the test half moves the default.** Recommended, because [ADR 0020](../adr/0020-line-classifier-first-then-the-agent-loop.md) already says "the verdict is revisited then": the written rule is applied to the test half's figures, and if it names the other mode, `compose.yaml`, `.env.example` and an ADR 0020 addendum follow it. Both modes are frozen and both are reported, so nothing else changes. The addendum notes that the chosen mode's figure is then slightly flattering, since this half chose it. The alternative is to report the test verdict and keep the dev half's default.
- [x] **13. The go-ahead for the test half is Sai's, in writing,** in session 5's pull request, after the estimate and the manifest are posted there. ADR 0020 asks for it.

  **Sai, 8 December:** the written go-ahead comes in session 5's pull request. It isn't given yet.
- [x] **14. Two actions outside the repository.**
  - **The video:** `out/` is git-ignored. Recommended: Sai attaches it to a GitHub release, and the README links it. Claude doesn't publish it.
  - **The fresh-clone run** needs `dev reset`, which deletes this stack's data (the Compose project is shared between checkouts). Session 6 asks before running it.

## Model-call budget, by day

Every job runs on `gemini-3.5-flash-lite`: 15 requests and 250,000 input tokens a minute, **500 a day**, one quota for everything ([ADR 0016](../adr/0016-gemini-free-tier-for-development.md)). A day is a Pacific date, which resets at 13:30 IST in December. At about 3,200 input tokens a request on the dev half, the request limit binds, not the token one; session 3 checks that for image pages on its first packet.

**Session 3,** the 25 degraded dev packets in both modes. The typical figures use the dev half's averages (7.7 pages, 1.8 bills and 2.7 loop turns a packet), with bills and summaries read twice:

| What | Typical | Worst |
| --- | --- | --- |
| Pages | 190 | 380 |
| Bills, two passes | 90 | 180 |
| Discharge summaries, two passes | 30 | 60 |
| Line classifier | 25 | 50 |
| Agent loop | 70 | 300 |
| **In all** | **about 405: one day** | **about 970: two days** |

Week 7 sketched about 600. The difference is that only extraction is read twice, and no prompt is iterated.

**Session 5,** the test half, asked in this order, so a partial run is always the same part:

| What | Typical |
| --- | --- |
| 55 synthetic claims: extraction, once, shared by both modes | about 550 |
| 55 synthetic claims: the single call and the loop | about 210 |
| 15 adversarial claims, both modes (the dev 15 took 255) | about 255 |
| **In all** | **about 1,015: three days** (worst about 2,100: five days) |

**Week 8 by day:**

| Day | Session | Calls, typical |
| --- | --- | --- |
| any | 1, 2 and 4 | 0 |
| 1 (and 2 in the worst case) | 3 | about 405 |
| the next 3 (up to 5) | 5 | about 1,015 |
| after session 5 | 6: the demo, live | about 25, at most 45 |
| **Week 8** | | **five quota days; eight in the worst case** |

The demo never shares a day with the test half: it writes to the same usage file, and the worker must be stopped for the test run.

**If a day's limit is hit midway, in session 3:**

- The recorder stops at the local count of 500 (`out/llm-usage.json`) or at Google's daily 429. Every answer received is a cassette, committed as it stands.
- After the reset the same command is run again, and asks only for what has no cassette. A 503 is handled the same way.
- The branch isn't rebased onto a main that changes a prompt, `models.yaml`, a schema, a tool or the classifier's projection.
- The PR isn't opened while a recording is incomplete.
- After two days without finishing, item 8 cuts the session.

**If a day's limit is hit midway, in session 5:**

- `endtoend --release` stops cleanly and prints only counts: answers stored and answers still missing. **It scores nothing and prints no result until none is missing,** so there is nothing to react to between days.
- The stored answers are committed on the run's branch the same day.
- After the reset the same command, from the same checkout, asks only for what is missing. The loop replays its stored turns.
- Between days nothing changes but `evals/release/` and documents. The run refuses to resume if a hash in the manifest differs, or a stored answer no longer answers a request it builds. The one exception is a fix under item 11, recorded in the manifest first.
- Nothing is skipped, sampled or substituted to finish sooner. The days are as many as it takes.

## How a claim moves

The claim's steps don't change in week 8. Session 3, if it runs, changes what happens inside `ExtractBill` and `ExtractFacts` for a range with a page that has no text layer (a second request, then a comparison). The workflow's commands are the same, so no `GetVersion` marker is needed, and the 21 histories replay.

## Data

| Change | When | Holds | Key rule |
| --- | --- | --- | --- |
| Reporting views and the role `claims_dashboard` | Migration 000009, session 1 | IDs, statuses, reason codes and times | `SELECT` on the views only; test claims left out; `db-check` holds the list |
| A second pass's extraction rows | Session 3, no migration expected | One `extractions` row a request, as today | The two requests differ in `Sample`, so their hashes differ |

## Session 1: dashboards and alerts

**Files:**

- Docs: `docs/adr/0027-…`, the README, and CLAUDE.md's local addresses and database conventions.
- The schema: `db/init/01-roles.sql`, `db/migrations/000009_reporting.up.sql` and `scripts/db-check.sh`.
- Grafana: a new folder `deploy/grafana/` (the data source, the dashboard and the alert rules), mounted by `compose.yaml`'s `otel-lgtm` service.
- The settings: `.env.example`, `cmd/dev` (`up` creates the role on an existing volume) and CI's role step.

- [x] **ADR 0027** (items 1 and 2), with Sai's targets.
- [x] **A proof first:** the pinned image loads a provisioned PostgreSQL data source and one alert rule from mounted files, and reaches Postgres on the Compose network. If it can't, the session stops and reports.
- [x] **The role, the views and db-check,** in one commit, tried on a fresh volume and on this long-lived one.
- [x] **Tests for each view,** at the database, in a transaction that is rolled back, so no row is left for the relay: a task just inside and just past its target, a decided task, each stuck status, a `failed` claim inside and outside the window, an ask before and after its due time, and a test claim that appears in none. The cases that must appear need a principal without the `test-` prefix, an exception to CLAUDE.md's rule that holds only inside the rolled-back transaction, and the test says so.
- [x] **The dashboard:** one page with a count and a list (claim ID, status, age, reason codes) for each of the three, and claims by status.
- [x] **The three alert rules,** each shown to fire and to clear on the running stack, with its screenshot in the PR. The cases are bare rows written as `claims_owner` (a claim, and its task or document request, with no outbox row and no audit event) and deleted afterwards. A claim made through the API can't be removed, because its audit events can't be.

Done when:

- on the long-lived stack, the dashboard shows no test claim, and each alert fires for a made case and clears;
- `dev up` on an existing volume and on an empty one both give a working data source;
- `dev db-check` and `go run ./cmd/dev check` pass.

Result, 8 December:

- **The proof passed** before anything was built: a mounted data source answered `Database Connection OK` over the Compose network, and a mounted rule evaluated. Mail is off in the image and no contact point exists.
- **The role, views and checks** are migration 000009 and `db/init/dashboard/role.sql`. `db-check` passes 187 of 187 on this stack and on an empty volume (170 before). `TestReportingViews` puts 26 cases in a rolled-back transaction, each also as a test claim.
- **The three alerts** each fired for a made case (bare rows under `created_by = 'alert-proof'`, since deleted) and returned to normal. Screenshots: `docs/images/week-8-alerts/`. On this stack the dashboard showed only the made cases and the non-test claims, none of its test claims.
- **An empty volume** was tried as a separate Compose project, so this stack's data was never deleted.
- **One gap,** recorded in ADR 0027: a claim whose task is decided but whose recompute or finalize stops without moving it stays `in_review` with no open task, and no view shows it.
- No model call was made.

## Session 2: decisions from week 7's data

**Files:** `docs/adr/0025-…` and `docs/adr/0022-…` (an addendum each), and this plan's result. No committed code, no model call and no report.

- [x] **Split `checklist_v2`'s 47 misses by item and cause,** from the committed cassettes with a throwaway test, as week 7's first step did. The finding goes in this plan.
- [x] **The gate** (item 3), as an ADR 0025 addendum with the figures.
- [x] **The floor** (item 4), as an ADR 0022 addendum: an open question, the dev half's right and wrong lines at exactly 90 and above it in each mode, how many more claims a floor of 91 would route, and what would decide it. The adversarial miss is mentioned as what raised the question, and as no evidence for the answer.

Result, 8 December:

- **The 47 misses** are all a requirement judged differently from the truth; no item's presence is wrong.
  - vii, investigation report: 39 (35 seeded, 4 golden). The requirement needs the line classifier. The report is absent in 33 and present in 6.
  - viii, OT notes: 6, golden packets that print no procedure.
  - xii, KYC: 2 (`golden-07`, `seeded-long-pharmacy-07`), where the claimed amount is over ₹1 lakh and the payable isn't.
- **The floor,** at exactly 90 against above it, wrong of all lines: single 7 of 271 against 1 of 441; loop 2 of 262 against 4 of 478. A floor of 91 would give `low_confidence` to 16 more claims (single) and 30 more (loop), and route 1 more and 4 more.
- **Method:** the dev half replayed from the committed cassettes at `2390634` with no key, through `scoreChecklistV2`'s own comparison and `AdjudicateMode`. A line is judged as the report judges it, from each claim's deciding classification, and routing's comparison is `confidence < floor`. A cause is which side of the requirement differed. The test was deleted, and no report was written.

Done when:

- both addenda are accepted by Sai and rest only on dev-half figures;
- `routing.yaml`, the checklist and every report are unchanged.

## Session 3: degraded scans and two-pass agreement

**The first thing cut** (item 8).

**Files:**

- Docs: `docs/adr/0028-…` (reading and grounding a page with no text layer), ADR 0022's amendment (`passes_disagree`), and CLAUDE.md's rule 9 with Sai's sentence.
- The generator: the degradations in `internal/datagen`, and `cmd/datagen` (`degraded`, which writes the set's list once).
- The pipeline: `internal/extraction` (the second pass, the comparison and the draft flag) and `internal/review/route.go`.
- The evals: `evals/extraction/degraded/`, and `evals/endtoend` (the set's keys, and `passes_disagree` among the reasons related to a line's values in `causes.go`).
- The recorder: `cmd/dev` (`record-degraded`) and its test.
- Written only by recorders and runs: the set's dev cassettes, the reports and the thresholds.

- [x] **ADR 0028** (item 6), before any code (proposed; Sai accepts it after the recording). It says what grounding a scan can and can't prove: two agreeing passes, the bill's own totals and each line's arithmetic. The instruction scan stays blind on a scan, and the ADR says so.
- [x] **The proof, at 0 calls:** every dev-half request hash is unchanged (`go test ./evals/...` passes with the second pass in), both `--check` runs and both `thresholds --check` runs reproduce, and no pinned PDF or truth hash moves.
- [x] **The degradations** (item 7): `internal/datagen/degrade.go`, integer arithmetic only, with a test that renders the same bytes twice. Two packets are pinned (`TestPinnedDegradedPacketHashes`); the Linux half of that pin is CI's to confirm.
- [x] **The second pass and the comparison,** with table tests: agreeing passes, each field disagreeing, a line in one pass only, and a text-layer range that is read once.
- [x] **The degraded set and its recorder** (item 5): `evals/extraction/degraded/split.csv` (25 dev, 25 test, picked by the rule in `degraded.go`, written once by `datagen degraded`), `dev record-degraded [packet ...]`, and a replay test that passes with no cassette (189 pages, 189 requests without one). The packets keep their scenario's ID and truth under the degraded group; a photo is turned into a PDF and named by its own SHA-256, as the worker does.
- [x] **One packet live first,** counted in the day, to check that image pages stay within the token limit and the schema holds. It must also show whether two passes of the same request can differ (item 6, Sai, 8 December): if they never differ, ADR 0028 says so and `passes_disagree` is reported as untested.
- [x] **The recording** of the 25 dev packets in both modes, from a clean tree with the worker stopped. No prompt changes. 381 cassettes, no miss.
- [x] **The scoring and a fresh report by runs** (`2026-12-13-4960ff80bff2`; the set's keys are reported, not held, so `thresholds` didn't change):** page types, line recall and exact amounts, wrong values both passes agreed on, payable exact and silent errors per mode, each beside the same scenarios' clean figures. **The strict count is this set's silent-error figure.** Every scanned claim already routes with `page_without_text_layer`, so both looser counts are 0 by construction, and the report says so. That reason stays out of `causes.go`'s related ones, or the strict count would be 0 by construction too.

**Session 3, so far (13 December), run Docker-light** (Sai's laptop is short on disk): everything above was done and checked with Docker Desktop stopped, with `go test -p 1` on the changed packages only, and CI (Go, Database stack tests, both evals, Web, Windows) is the gate in place of the local stack checks. `workflow-dev-half both`, `web-test` and `demo -replay` are **deferred to session 4's freeze gates**. Done at 0 calls: the two small fixes (a `reporting.in_review_without_task` view and a fourth alert, migration 000010, db-check 188; CI's Temporal and SeaweedFS images aligned to compose, with `TestCIImagesMatchCompose`), ADR 0028 and ADR 0022's `passes_disagree` amendment, the degradations, the second pass, the degraded set and its recorder. The first live packet, the 25-packet recording, the scoring and a fresh end-to-end report are done (13 December); ADR 0028 is accepted with their findings: 52 of 56 answer pairs byte-identical, 55 of 56 ranges agreed as the code reads values, no wrong value to agree on. Still deferred to session 4's freeze gates: `workflow-dev-half both`, `web-test`, `demo -replay`, and `dev check` on a machine with Docker.

Done when:

- no figure outside the degraded keys moved;
- the set's dev half is recorded in both modes with no miss, and scored;
- `go run ./cmd/dev check`, `dev workflow-dev-half both` and `dev web-test` pass.

## Session 4: the freeze

**Files:**

- Docs: `docs/adr/0029-…` (the release run), and CLAUDE.md's rule 9 with Sai's sentence and its commands table.
- The command: `cmd/evalrunner` (`endtoend --release` and `--estimate`; `extraction --release` removed) and `evals/endtoend` (the release store, the manifest, the report).
- The measure: the share of deductions carrying a clause ID that the rule pack has.
- `cmd/evalrunner orphans`: `evals/release/` is protected, so the run's answers are never listed for deletion.
- Written only by runs: a fresh dev end-to-end report and its thresholds.

- [x] **Everything tuned is settled first:** items 3, 4 and 9, and session 3 merged or cut. After this session's merge, no prompt, model setting, schema, tool, rule, list, threshold, routing value or code on the claim's path changes before session 5 ends.
- [x] **ADR 0029** (items 10 and 11).
- [x] **The manifest,** written when the run first starts: the release commit, and the SHA-256 of every prompt in use, `models.yaml`, the schemas, the tools, `routing.yaml`, the rule pack, both transcribed lists, both `split.csv` files and the generator's version. A resume checks those hashes, rebuilds every stored answer's request and compares its hash, and refuses a commit other than the release commit or a recorded amendment's (commits that touch only `evals/release/` and documents aside).
- [x] **`endtoend --release`, live only:**
  - one run covers extraction, both modes and the adversarial test half, from one set of drafts;
  - it stores each answer before using it, and resumes;
  - it prints no score until nothing is missing;
  - it refuses a dirty tree, and refuses to start once a release report exists;
  - `--estimate` renders the test packets and prints the calls needed, with no model call;
  - unlike `live` today, it starts when the day can't cover the whole run, and stops at the limit.
- [x] **The targets the report must answer,** from architecture.md. The clause-reference share is built here, and a fresh dev report and thresholds by runs add it, with every existing key unchanged, so each test figure has a dev one beside it. Latency and cost have no honest measure on the free tier, so the report says "not measured" and gives tokens per claim.
- [x] **Proofs at 0 calls:**
  - the release path, run over the **dev** half and answered from the committed cassettes into a scratch folder, gives the latest dev reports' figures exactly;
  - a provider that stops at a made daily limit, then a resume, asks only for what is missing;
  - a second complete run is refused.
- [x] **The gates, all at 0 calls:** `dev check`, both `--check` runs, both `thresholds --check` runs, `workflow-dev-half both`, `workflow-review`, `web-test` and `demo -replay`.

Done when:

- the release path reproduces the dev figures, stops, resumes and refuses a second run;
- every gate passes on the commit that is merged, and that commit is the release candidate;
- no test-half packet has been sent to a model.

**Session 4, done (13 December).** At 0 calls, with no test-half packet sent to a model (the 392 requests the day's count shows were made before this session):

- **Two first commits:** the degraded figures are gated (`thresholds-endtoend.yaml` gained keys only), and ADR 0028 records Sai's decision (keep the second pass; `passes_disagree` is untested against a repeated misreading; an independent second reading is future work).
- **ADR 0029 and the release run:** `endtoend --release` (live only, stores each answer before using it, resumes, prints no score until nothing is missing, refuses a dirty tree and a second run), `--estimate`, `--check` and `--amend`; `extraction --release` is removed; `orphans` refuses `evals/release/`; the manifest is built and checked. The dev replay and the release path share one function (`runCore`).
- **The proofs** (`evals/endtoend/release_test.go`): the release path over the dev half, answered from the committed cassettes, gives the dev replay's figures exactly (782 requests, each asked once and stored once); the adversarial dev half through the same code scores what its replay does; a made daily limit of 150 stretches the run over six days, the first five stopping with the limit and returning no figures, and the resumes ask 782 requests in all, none twice; a 503 leaves the run incomplete and is asked once more; an unused stored answer stops a complete run; a second run is refused; the manifest holds (a changed frozen file, a commit that isn't a descendant, a prompt, the engine or a nested markdown file are refused; answers and documents are allowed; an amendment moves the base).
- **The clause-reference share** (`clause_refs`): a fresh dev report by a run, `2026-12-13-ec6c14e518c0`, differs from the last only in that key (loop 1011 of 1011, single call 1005 of 1005) and the run's info, and `thresholds --eval endtoend` added its keys (33 pinned, 26 floors, 21 ceilings).
- **The gates:** `dev check`, `extraction --check`, `endtoend --check`, both `thresholds --check` runs, `workflow-dev-half both` (57 of 57 in each mode), `workflow-review` (four tests), `web-test` (four tests; version 1 pays ₹1,28,365.25 and version 2 ₹1,01,860.25, 20 requests all from cassettes) and `demo -replay` passed.
- **`--estimate`:** 55 test claims and 15 adversarial test claims. Exactly 688 requests for pages, bill ranges and discharge summaries and 70 for the line classifier; the loop is projected at 259 (3.70 a claim, the dev half's average) and at most 840 (the turn limit). In all about 1,017 requests (3 quota days), at most about 1,598 (4 quota days), with re-asks and re-extractions on top.
- **Two things to know.** The release commit is the commit the first run starts on, since a squash merge gives `main` a new commit with this tree; the manifest records the tree as well. And the dev half's committed cassettes hold two separate answers for the loop's identical first request (one for the dev packets, one for the adversarial ones), which a single store can't, so the proofs answer each half from its own directory.


## Session 5: the test half, once

**Files:** written only by the run: `evals/release/` (the manifest and the answers) and `evals/reports/release/`. Then ADR 0020's addendum, with `compose.yaml` and `.env.example` only if the default changes (item 12).

The budget's table uses dev averages, and 30 of the 55 test claims are golden packets, which are small. `--estimate`'s figures replace it before the go-ahead.

- [x] **Before the first call:** a draft PR with the manifest and `--estimate`'s output; the day's count at zero; the worker stopped; one checkout for the whole run; and **Sai's go-ahead in the PR** (item 13).
- [x] **The run,** day after day until nothing is missing, committing each day's answers.
- [x] **The honest report,** written once by the run, with for each mode:
  - payable exact on all 55, and seeded and golden apart, against the 95% target;
  - silent errors on all three counts, strict first;
  - lines, categories against the 92% target, page types, fields and the checklist;
  - routed claims and their reasons, requests and tokens per claim;
  - the clause-reference share against 100%, and "not measured" for latency and cost;
  - the adversarial test half: caught, payable exact, silent errors, and each plant missed;
  - the dev half's figure beside every test figure;
  - **every wrong payable listed,** with its amount and cause.
- [x] **What the report must say about itself:**
  - 55 claims with no silent error would show a true rate probably under about 5% (the rule of three), not zero;
  - the 30 golden packets are not held out from the engine, which was built against all 52 golden cases;
  - the seeded claims come from the same generator and templates as the dev half;
  - the four test ICU specs' truth was corrected on 6 December, before any model saw them;
  - every claim still goes to a person; nothing is auto-finalized;
  - the model versions that answered, and the days it ran.
- [x] **The verdict rule applied** (item 12), and recorded: ADR 0020's addendum of 17 December. The loop, which is already the default, so nothing else changed.
- [x] **The check:** a replay from `evals/release/`, with no key, reproduces the report (`endtoend --release --check`: 954 stored answers, exit 0).

Done when:

- every test request has one stored answer, and none was asked twice;
- the report is committed, replays, and states both modes, the verdict and each target;
- nothing frozen changed, and the PR lists any fix made under item 11 (none is the aim).

**Never re-run to improve a number.** A poor figure is the result. It goes in the report and the README, and what might fix it goes under open items, to be tried on the dev half after week 8.

**Session 5, done (17 December).** The test half ran once, on Sai's written go-ahead in #77 (confirmed by Sai on 14 December), and the report is `evals/reports/release/2026-12-17-e9ab6c467de5`:

- **The run.** 954 answers stored under `evals/release/`, on 13, 14, 15 and 17 December (103, 394, 251 and 206), committed each day on `week-8-session-5` (draft PR #78; #77 had been merged before the first call, carrying only the empty opening commit). The release commit is `70bb28e`, so #78 is merged with a merge commit and nothing that touches code or dependencies goes into `main` before it. No fix was made after the run started, and no amendment. The keyless replay reproduces the report.
- **Stops along the way.** The 13th and 14th ended at the day's limit. On the 15th and the 17th the run stopped incomplete again and again with quota left, because many requests got an error instead of an answer (a 503 or a timeout is not stored): from about a third of a stretch's requests on the 15th to three quarters late on the 17th. One resume died on a network error and one on a local PDF-reading deadline (`pdf is unreadable: deadline`, on a machine with under 1 GB of free memory); neither stored a wrong answer, and each was resumed. No quota day was run on 16 December.
- **The figures** are in ADR 0020's addendum of 17 December and the report: payable exact 41 of 55 (single call) and 42 of 55 (loop) against the 95% target, not met; silent errors 0 and 0 on the first two counts and 2 strict in both modes; clause references 99.8% in both against 100%; categories 98.9% and 96.4% against 92%; the adversarial test half caught 15 of 15 (single) and 14 of 15 (loop), payable exact 11 of 15 in both. The verdict rule names the loop, the default already, by one claim.
- **Open items, for the dev half after week 8** (none tried on the test half): the two deductions in each mode that cite a clause the pack lacks; the loop's two strict silent errors (`golden-30`'s treatment lines, `golden-31`'s item-list lines) and the single call's (`golden-31`, `seeded-cataract-day-care-08`'s eye lines); and the six condition cases in which a listed group or an onset is read differently from the truth, caught only by `condition_judgment`.

## Session 6: the wrap-up

**Files:** `README.md`, `docs/plan/architecture.md`, `docs/demo.md`, CLAUDE.md's status, and this plan's results. No code on the claim's path.

- [x] **The README's results section,** from the release report: the headline table for both modes, test beside dev, the adversarial set, the caveats above, and a link to the report. Every figure is the report's; none is rounded kinder. The Status section is brought up to date.
- [x] **architecture.md, "As built":** a table of what changed from the plan, why, and the ADR (the model provider, PDF handling, record and replay, the classifier before the loop, the one-page web app, routing, versioning, the ledger, the ask, dashboards, scans, the release run). Then what was planned and not built, and each success target met or explained (M5's gate). The "This week's tasks" line goes.
- [x] **The runbook,** followed from a fresh clone (item 14) and corrected where it is wrong: the timeline, the status line, the default mode, the dashboard.
- [x] **The video,** re-recorded live with `dev demo` on the release candidate and the default mode of item 12, after `demo -replay` passes. Checked on a sample: 12 of 25 sampled frames were checked, and in them the status line is visible through to `in_review` and no token, key or signed URL appears. About 25 calls. A live answer that differs from the eval's is shown as it is. It is recorded again only for a fault in the recording itself, never for a better-looking figure, and the plan's result says if it was.

Done when:

- the README's figures match the release report;
- the runbook works from a fresh clone to `in_review`;
- the video shows the status line, and Sai has it;
- `dev check` and `dev db-check` pass.

**Session 6, done (20 December), except that Sai doesn't yet have the video.** It is in `out/demo/` on this machine, which git ignores, and item 14 has Sai attach it to a release.

- **The README and "As built"** are written from the release report `2026-12-17-e9ab6c467de5`, with the dev half's `2026-12-13-ec6c14e518c0` beside it. The README shows the seeded and golden split, states that the 95% target (76.4% for the loop, 74.5% for the single call) and the clause target (99.8%) were not met, and gives the strict silent errors as 2 in both modes, on different claims. Two points about the sources, neither edited, since a report changes only by a run (rule 9): the release report's adversarial section says "the set's dev half" but holds the test half's packets (`-03` and `-04`), and commit `040e141`'s subject says 953 stored answers where the report says 954 (the report is quoted).
- **The runbook** was followed from a fresh clone of `main` at `a183d2b`, in `fresh-s6` beside this checkout, **with no `dev reset`**: Sai chose to keep the stack's data, so `migrate` reported no change at version 10, and the fresh-from-empty-volume path wasn't exercised. Steps 1 to 3, the token, `dev app`, `demo -replay`, the live `dev demo`, `db-check` and the dashboard all ran. Faults found, all in the runbook and now corrected there: the first `dev app` build died with `error reading from server: EOF` on this 8 GB machine (rerun with `COMPOSE_PARALLEL_LIMIT=1`), the first `dev demo` failed on a registry timeout before any model call, the timeline and audit-event text was out of date (19 events, not 18), and the dashboard wasn't covered. **On the kept data, "Review tasks past their target" fires,** as it should for claims in review past 10 days; the other three alerts were Normal.
- **The video** is the live run at the second attempt, in loop mode: `seeded-medical-09` to `in_review` in 1 minute 48 seconds with 22 model calls (the day's count rose by 24), a payable of ₹44,288.90, exactly the truth's, and no reason for review, which matches the end-to-end replay for the loop. It was recorded once successfully and not again. Twelve of 25 frames, one every six seconds, were looked at: the status line is in view through `in_review`, then the page scrolls to the result and its full timeline; the token is dots in every frame, and no key or signed URL appears. This was a sampled check, not every one of its 3,480 frames.
- **`dev check`** passed on this branch and **`dev db-check`** passed 188 of 188. No cassette, report, threshold, history or golden file changed, and no part of the test half was sent to a model.

## Not this week

- **No tuning on the test half, then or later,** and no second release run of this release candidate.
- The degraded test half (item 5), and a decision on the confidence floor (item 4).
- **Still unbuilt from earlier weeks,** and listed as such in "As built":
  - the document viewer beside the lines;
  - `streamClaimEvents`, the only 501;
  - `decided` to `closed` with the letter;
  - the 15-day settlement timer and its escalation;
  - the clause table, `get_clause`, `search_clauses` and the MCP server;
  - the "payable within a margin of a limit" reason;
  - the Claude adapter, which waits for a budget.
- Notifications, a second ask for documents, and hosting a demo.
- No real documents, ever ([ADR 0006](../adr/0006-synthetic-data-only.md)), and no new Go or npm dependency.

## Done by the end of week 8

- [x] An operator sees review tasks past their target, failed and stuck workflows, and overdue asks, and is alerted to each.
- [x] Whether `checklist_v2` gates the ask is decided, and the floor's boundary is written down as open.
- [x] Degraded scans are read twice, grounded by agreement and scored on the dev half, or the README says they were cut.
- [x] The test half ran once, and its report is committed, replayable and quoted as it came out.
- [x] The README, the architecture's "as built" section, the runbook and the video describe the system that was measured.

## Review notes, 8 December

Changes from Sai's brief and from week 7's sketch, and the checks behind them.

| Change | Where | Why |
| --- | --- | --- |
| The test half's answers are stored | Decide first item 10; session 4 | `live` writes nothing, so a run across days would have to ask everything again |
| The release report has a folder of its own | Decide first item 10 | `endtoend.LatestReport` reads the newest report in its folder, whichever half it is |
| `extraction --release` is removed | Decide first item 10 | It would be a second way to send the test half, keeping no answer |
| No score until the run is complete | The budget; session 4 | A result seen midway invites a change before the rest is asked |
| A manifest, and a rule for fixes | Decide first item 11; session 4 | "Frozen" needs a check that fails, and what a crash allows is written beforehand |
| Dashboards read Postgres | Decide first item 1 | The services emit no metrics, and metrics would need two new modules |
| "Past target" had no definition | Decide first item 2 | `review_tasks` has no due time, and the settlement timer isn't built |
| An overdue ask means a stuck workflow | Decide first item 2 | The workflow's own timer closes an ask |
| `checklist_v2`'s 51 of 57 is read as generator coverage | Where the week starts; item 3 | Only the `-09` and `-10` specs print the documents it adds most |
| The second pass is called a variance check | Decide first item 6 | The same request sampled twice isn't an independent reading, though architecture.md calls for one |
| The degraded test half isn't run | Decide first item 5 | The brief's test run is the 55 synthetic and 15 adversarial claims |
| Latency and cost are reported as not measured | Session 4 | The free tier's rate limits set the time, and its price is $0 |

## Sources

Checked in the repo on 8 December 2026, at `e98f07f`:

- `cmd/evalrunner/extraction.go` and `endtoend.go` (the flags, `live`'s daily-limit refusal), `evals/endtoend/report.go` (`LatestReport`), `evals/extraction/pipeline.go` (`ErrTestHalf`), `evals/extraction/split.csv` and `adversarial/split.csv` (the halves);
- `evals/reports/endtoend/2026-12-08-88b8cc9ce793` and `evals/reports/extraction/2026-12-06-404d67b809bc` (the figures, the confidence bands, `asked` and `asked_v2`); `evals/extraction/normalize.go` (`scoreChecklistV2`); the seeded specs' document types;
- the committed classifier cassettes (lines at confidence 90) and `internal/review/routing.yaml`;
- `internal/documents/pages.go` (`TextLayerMinChars`), `internal/extraction/checks.go` and `factscheck.go` (not checked without a text layer), `internal/llm/llm.go` (`Sample`);
- `compose.yaml`, `db/init/01-roles.sql`, `db/migrations/000004_adjudication_and_review.up.sql` and `000008_document_requests.up.sql`, `internal/claims/status.go`; the `grafana/otel-lgtm:0.41.2` image's folders and bundled plugins;
- `README.md` and `docs/demo.md`.

- [Week 7's plan](week-7.md), its decisions and session results.
- [Architecture and design plan](architecture.md): success targets, evaluation datasets, observability and the build plan's cuts.
- [ADR 0014](../adr/0014-record-and-replay-model-calls.md), [0016](../adr/0016-gemini-free-tier-for-development.md), [0020](../adr/0020-line-classifier-first-then-the-agent-loop.md), [0022](../adr/0022-review-routing-reasons-and-thresholds.md), [0025](../adr/0025-asking-for-missing-documents.md) and [0026](../adr/0026-skip-test-claims-on-the-dev-stack.md).
