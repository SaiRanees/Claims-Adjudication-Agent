# 0022. Route every claim to a person with a closed set of reason codes, decided in code from the draft, the classification and the engine, with the thresholds in one embedded file

- Status: Accepted, 2026-12-02. Sai accepted the closed reason set and the thresholds file in week 5's "Decide first" item 5, and the three condition rules as written after the session 2 pull request: an `unknown` pre-existing answer runs as not pre-existing and routes; the Excl02 backstop adds a reason and never an amount; a printed accident answer beats the classifier's. Sai added the rule for an item the lookup doesn't find (under "Which side wins on a line").
- Amended 2026-12-02, after session 3, at Sai's request: `outside_policy_period` joins the closed set. A claim admitted outside every policy year of its member is routed to a person with it, beside `not_computable`, and no adjudication, where it used to fail its step. "Failed" stays for infrastructure errors only.
- Amended 2026-12-03, week 6, session 2, by Sai's acceptance of week 6's "Decide first" item 4: a condition reading that no page supports routes. When the packet prints no discharge summary, a valid classification's condition routes with `condition_judgment` whatever it answered (rule 6 under "The condition").
- Amended 2026-12-04, week 6, session 6, by Sai's acceptance of week 6's "Decide first" item 10 (ADR 0024): `balance_changed` joins the closed set. When finalize reruns the engine against the policy year's current balance and the payable or the ledger effects differ from the approved version's, because another claim spent the cover in between, the new version is routed with `balance_changed` beside its other reasons and a person approves it. A different amount is never paid without a person.
- Amended 2026-12-07, week 7, session 3, by Sai's acceptance of week 7's "Decide first" item 11: `duplicate_line`, `possible_duplicate` and `patient_mismatch` join the closed set, from two checks normalisation makes ("Cross-bill duplicates and the patient's name", below).
- Amended 2026-12-08, week 8, session 2: the confidence floor stays at 90, and its boundary is recorded as an open question (addendum below). No threshold changes.
- Amended 2026-12-13, week 8, session 3, proposed with [ADR 0028](0028-reading-a-page-with-no-text-layer-twice.md): `passes_disagree` joins the closed set. It is raised when a bill's or discharge summary's two passes over a page with no text layer differ (under "Every draft flag has an entry"). It stays proposed until Sai accepts ADR 0028, and none of its code merges before the degraded set's recording is complete (week 8, item 8).
- Date: 2026-12-02

## Context

Week 5 runs the rules engine from the workflow ([week-5.md](../plan/week-5.md), session 2). Every claim still stops at a person in the demo, but the task must say **why** a person should look, and the end-to-end eval needs a "routed" figure that means something. Four things are true before this ADR:

- A draft can carry 35 flag names from extraction and normalisation (`internal/extraction`: 22 named flags and a `check_` flag for each of 13 checks), the engine 13 (`rules.FlagCodes()`), and the line classifier's answer records disagreements with the code-side lookups. Nothing maps them to a reason a reviewer reads.
- The contract's `ReasonCode` is a free pattern (`^[a-z][a-z0-9_]*$`, at most 64 characters). Nothing closes the set.
- The classifier gives each line and the claim's condition an integer confidence from 0 to 100. Session 1 recorded it on the dev half: **16 claims had a wrong condition field at confidence 90 or more**, 14 of them a pre-existing answer of `unknown` where the truth is "no", and 8 lines were wrong at 90 or more. A confidence floor alone would have let them all through.
- One dev claim, `seeded-surgery-implant-05` (avascular necrosis of the hip, a total hip replacement), is a listed 36-month condition in the truth. The classifier proposed no listed condition, at confidence 90. The wording's Excl02 lookup ([ADR 0018](0018-hand-checked-wording-lists.md)) does find it (`listed-36-months/1`, by the word "replacement").

## Decision

**Routing is a pure function in code**, `review.Route` in `internal/review`. It reads the draft's flags, the validated classification (or the fact that it is invalid), the code-side condition lookup, the engine's flags when the engine ran, the claimed amount and the bills' total, and returns a sorted, de-duplicated list of reason codes. A model never chooses a reason and never removes one.

**Every claim gets a review task**, as week 4 decided. A clean claim's task has no reasons. "Routed" in every report means **a non-empty reason list**, never "has a task".

### The model's confidence never clears a claim

- Confidence is one routing signal. A line or condition below the floor adds `low_confidence`. A confidence at or above the floor **removes nothing**: it never clears another reason and never, on its own, lets a claim through.
- The floor for the single call lives in `routing.yaml`, set from the dev half (see below). The loop gets its own floor in session 6.
- The reason is session 1's recording: 14 wrong pre-existing answers and 2 other wrong condition fields at 90 to 100, and 8 wrong lines at 90 or more. A model that is sure is not therefore right.

### The condition

`condition_judgment` is added when any of these holds:

1. the classifier proposes a listed condition (an Excl02 entry);
2. its pre-existing answer is `yes`;
3. **its pre-existing answer is `unknown`**: the engine can't tell, so a person must;
4. its accident reading disagrees with the accident answer the discharge summary printed (`unknown` included), or is `yes` where none was printed, since an accident lifts waiting periods;
5. **the code-side backstop:** the Excl02 lookup over the printed diagnosis and procedure finds a listed group the classifier didn't propose.
6. **no page supports a condition reading** (amended 3 December, week 6): the packet prints no discharge summary (the draft's `no_discharge_summary` flag), so no page states a history, an onset or an accident. A valid classification's condition then routes whatever it answered, a confident "no" included. Like the backstop, code adds a reason the model can't remove; it moves no money and costs no model call.
   - It doesn't apply when the classification is invalid, the loop stopped at a limit, or the classifier wasn't asked. Those claims already route for that, and there is no condition reading to doubt.
   - A summary that prints no history doesn't trigger it: the page still states the stay, the diagnosis and the accident answer.
   - Why: the loop answered pre-existing "no" at confidence 90 to 100 on 18 of the 22 dev packets with no summary. Three of those (`golden-38`, `-43` and `-47`) are wrong payables that reached a person only through unrelated reasons (week 6, session 1).

The engine runs on these values, and only on these:

- **Listed group:** the classifier's. The backstop adds a reason and changes no amount, so a lookup's false positive can't move money.
- **Pre-existing:** `true` only for `yes`. An `unknown` runs as `false`, the claim as presented, and routes by rule 3 above.
- **Accident:** the printed answer when the summary printed one; otherwise the classifier's `yes`; otherwise `false`.
- **Onset:** the printed onset date, or none.

### Which side wins on a line

As week 5's "Decide first" item 4 says:

- The engine runs on the **code-side value** where the code rule is a definition or a not-payable listing. Definition 24 (`icu-charges`) and the road-ambulance tie are applied in `AssembleClassification` already. A line the model left unlisted, where the Annexure A lookup found an item whose note says "Not Payable", runs as that item's list.
- **An Annexure A item the model proposes that the lookup doesn't find for that line runs as unlisted.** The lists are hand-checked and code-side ([ADR 0018](0018-hand-checked-wording-lists.md)), so the model can't make a line not payable on its own say-so. If the lookup found a different item for the line whose note says "Not Payable", that item's list wins, by the rule above: dropping the model's item never makes payable what the lookup marks not payable. The classification keeps the model's answer, and the line still routes with `lookup_disagreement`.
- On every other line, the engine runs on the classifier's value.
- Every disagreement, whichever side won, adds `lookup_disagreement`.

### The closed set of reasons

A reason is a snake_case code that matches the contract's `ReasonCode` pattern. `review.Reasons()` lists them, and a test holds every value to the pattern.

| Source | Reasons |
| --- | --- |
| The engine | Every `rules.FlagCodes()` value, verbatim: `room_days_mismatch`, `bucket_segment_mismatch`, `undated_line`, `outside_stay`, `package_rate`, `bill_discount`, `differential_billing_unknown`, `no_room_charge`, `icu_ratio_scaling`, `cover_exceeded`, `tranche_excluded`, `onset_before_cover`, `proposed_denial` |
| The draft, through the table below | `extraction_check_failed`, `totals_mismatch`, `part_not_extracted`, `page_without_text_layer`, `no_stay`, `stay_unclear`, `stay_inferred`, `ungrounded`, `dates_disagree`, `hospital_unverified`, `treatment_eye_unknown`, `incomplete_packet`, `condition_judgment`, `duplicate_line`, `possible_duplicate`, `patient_mismatch` (amended 7 December), `passes_disagree` (amended 13 December) |
| The classifier | `lookup_disagreement`, `low_confidence`, `line_flagged` (the model's own review flag), `condition_judgment`, `instruction_text` (the code's scan or a model-reported snippet), `classification_invalid` |
| The packet | `incomplete_packet` (the checklist's missing items), `claimed_amount_mismatch` (the amount claimed isn't the bills' net total) |
| The run | `not_computable` (the engine couldn't run: always beside the reason that says why), `high_value` (the payable is at or above the amount in `routing.yaml`), `step_limit` (the loop, session 6), `outside_policy_period` (no policy year of the member covers the admission; amended 2 December), `balance_changed` (finalize found the policy year's balance moved since the approved version, so the engine's payable changed; amended 4 December, ADR 0024) |

### Every draft flag has an entry

`internal/review/route.go` holds the table from draft flag to reason. `extraction.DraftFlags()` lists every flag a draft can carry, `check_*` names included, built from every check name. A test fails when a flag has no entry, so a new flag can't be ignored.

| Draft flag | Reason | The engine can run? |
| --- | --- | --- |
| `check_*` (every extraction check), `line_value_missing`, `fractional_quantity`, `amount_overflow` | `extraction_check_failed` | Not with a missing amount, a fractional quantity or an overflow |
| `totals_mismatch` | `totals_mismatch` | Yes |
| `part_not_extracted` | `part_not_extracted` | No |
| `page_without_text_layer` | `page_without_text_layer` | Yes |
| `passes_disagree` (a line's, or the draft's) | `passes_disagree` | Yes, with the first pass's values |
| `no_stay`, `no_dates` | `no_stay` | No |
| `stay_unreadable`, `stay_not_tiled`, `unknown_stay_label`, `undated_line_in_multi_segment_stay` | `stay_unclear` | Not when the segments don't tile the stay |
| `stay_inferred` | `stay_inferred` | Yes |
| `ungrounded` | `ungrounded` | Yes |
| `dates_disagree`, `facts_date_missing`, `multiple_discharge_summaries` | `dates_disagree` | Yes |
| `no_hospital_registration`, `hospital_not_in_register` | `hospital_unverified` | Yes (differential billing unknown) |
| `treatment_eye_unknown` | `treatment_eye_unknown` | Yes |
| `no_discharge_summary` | `incomplete_packet` | Yes |
| `accident_unrecognised` | `condition_judgment` | Yes |
| `duplicate_line` | `duplicate_line` | Yes, without the repeated line |
| `possible_duplicate` | `possible_duplicate` | Yes |
| `patient_mismatch` | `patient_mismatch` | Yes |

### Cross-bill duplicates and the patient's name (amended 7 December)

Both checks are code, in `Normalize` (`internal/extraction/duplicates.go`). Neither asks a model.

**Duplicates** are only ever between lines of **different bills** of one claim, and only between **dated** lines: an undated line matches nothing.

- **An exact match** is the same service date, description (case and runs of white space folded), quantity and amount. A quantity or amount that wasn't read matches nothing. The later bill's line, in claim order, stays in the draft with `duplicate_of` naming the earlier line, carries `duplicate_line`, and is **left out of the engine's facts**. An earlier line is repeated at most once by each later bill.
- **A near match** is the same service date with the same description or the same amount, without being exact: another amount, another description, or only another quantity. Both lines carry `possible_duplicate` and run as they are, so a near match moves no money.

**The patient's name** is the discharge summary's copied patient against the member's name, with case, spaces, dots and leading honorifics folded. A different name flags the draft `patient_mismatch`. A summary that names nobody, and a packet with no summary, say nothing either way. Bills' patient names aren't copied, because adding them to the line-items schema would re-record every bill.

What follows from leaving a line out:

- The amount claimed is still compared with every line, so a claim that asks for the repeat too isn't also a `claimed_amount_mismatch`.
- A reviewer can't change a left-out line: a decision that names it is refused (`422 unknown_line`), since the engine has no such input. A repeat that was in truth a second purchase is paid by overriding the earlier line's quantity and amount.
- The adjudication stores only the lines the engine ran, so the review desk shows the reason and not the left-out line. The stored draft holds it.

Neither check finds anything on the dev half's 57 drafts, truth-copied or replayed, so no draft, request hash, report figure or golden moved with them.

**A claim the engine can't run is routed, not failed.** It gets `not_computable` and the reasons that say why, and no adjudication. That covers the rows above marked "No", segments that don't tile, a classification invalid after its re-ask, and any input the engine itself refuses.

**A claim outside every policy year is routed too** (amended 2 December). Creating a claim already refuses an admission no policy year covers (`422 no_policy_year`), so a claim reaches this only when the member's policy years change after it was made. With no period there is no rule pack, so no vocabulary for the line classifier and no engine run. The classifier isn't asked (no call, no row), and the claim moves to `in_review` with `outside_policy_period` and `not_computable`, the draft's and the packet's own reasons, and no adjudication. It never gets `classification_invalid`: there is no answer to be invalid. The Excl02 backstop doesn't run, since the wording's lookups come from the period too.

### Two passes over a page with no text layer (amended 13 December, proposed)

A bill range or a discharge summary with a page that has no text layer is read twice ([ADR 0028](0028-reading-a-page-with-no-text-layer-twice.md)). When the passes differ, the first pass's values are kept and the line, and the draft, carry `passes_disagree`; routing maps it to the reason of the same name. It adds a reason and moves no amount, and the claim already routes with `page_without_text_layer`. Agreement removes nothing. The reason names a model that disagreed with itself, which is a person's cue to read the page, not a finding that either pass was wrong.

### `claimed_amount_mismatch`

It compares the claim's amount with the bills' net total: the sum of the draft's line amounts, less the bill discount. It is added only when the draft holds every amount. Session 2's dev-half run confirms it is quiet on every claim whose truth claims the bills' total, and the result is recorded in week-5.md.

### Thresholds

`internal/review/routing.yaml` is embedded and decoded strictly. Each value has a `source:` naming the run that set it. It holds:

- `single.confidence_floor`: a line or condition confidence below this adds `low_confidence`;
- `high_value_paise`: a payable at or above this adds `high_value`.

Both are set from the dev half only, so the dev half's routed share and silent errors are its best case (week 5, "Decide first" item 13).

## Consequences

- A reviewer always sees why a claim is in front of them, and the eval can count "routed" honestly.
- The 22 golden packets print no discharge summary, so each routes with `incomplete_packet`, and the classifier answers their condition `unknown`, which adds `condition_judgment` as well. On today's dev half, every golden claim is routed. That is the cost of rule 3, and the honest one: no page says what the condition is.
- The backstop can route a claim the lookup misreads. It never moves money, so the worst a false positive does is send a claim to a person.
- A new flag, check or engine flag fails a test until it has an entry here and in the table.
- `routing.yaml` changes only with a new `source:`, and a lowered floor shows in review.

## Alternatives considered

- **Let a high confidence clear a claim.** Rejected on session 1's figures: 16 conditions and 8 lines were wrong at 90 or more.
- **Run the engine on the lookup's listed group when the classifier proposed none.** That would let a lookup's false positive cut a payable. A reason sends it to a person instead.
- **Treat `unknown` pre-existing as `yes`.** That would propose a denial for every claim whose history is silent, which is most of them. A person reads the history instead.
- **Map every draft flag to a reason of its own name.** The reason list would grow with every check. Grouping keeps the set closed and small, and the draft's own flags stay in the stored draft for the reviewer.

## Addendum, 2026-12-08: the floor stays at 90, and its boundary is an open question

Sai accepted week 8's "Decide first" item 4 on 8 December. `routing.yaml` is unchanged: a confidence below 90 adds `low_confidence`, so a line or condition at exactly 90 doesn't.

**What raised the question:** in the adversarial set the single call read a List IV item as unlisted at confidence 90 (`adversarial-disguised-item-01`). Nothing is tuned on that set, so it is no evidence for the answer.

**The dev half's figures.** 753 lines in each mode, from each claim's deciding classification. A line is right when its category, list, treatment, eye and package rate all are.

| | Single call | Loop |
| --- | --- | --- |
| Lines at exactly 90: right, wrong | 264, 7 | 260, 2 |
| Lines above 90: right, wrong | 440, 1 | 474, 4 |
| Lines below 90: right, wrong | 37, 4 | 10, 3 |
| Claims with `low_confidence`, floor 90 then 91 | 40, then 56 (16 more) | 10, then 40 (30 more) |
| Claims routed, floor 90 then 91 | 56, then 57 (1 more) | 52, then 56 (4 more) |

- In the single call, 7 of 271 lines at exactly 90 are wrong (2.6%), against 1 of 441 above it (0.2%).
- In the loop, the default, it is 2 of 262 (0.8%) against 4 of 478 (0.8%): no difference.
- A floor of 91 mostly adds `low_confidence` to claims that already have another reason. The claim counts include the condition's confidence, which is exactly 90 on 13 claims in each mode.
- The wrong counts are single digits, too few to set a threshold by.

**What would decide it:** only dev-half evidence gathered after week 8. For each mode and its own floor: how many lines at exactly 90 are wrong against those above, and how many more claims a floor of 91 would send for `low_confidence`. Never the adversarial set, and never the test half. A change is a new `source:` in `routing.yaml` and a new addendum here.

The floor-90 totals are those of end-to-end report `2026-12-08-88b8cc9ce793`, and the single call's right and wrong lines at 90 or more add to extraction report `2026-12-06-404d67b809bc`'s 704 and 8. The split at exactly 90, the loop's lines and the floor-91 counts are from a replay of the committed dev-half cassettes at `2390634`, with both floors set to 91 in memory, by a throwaway test, which isn't committed.
