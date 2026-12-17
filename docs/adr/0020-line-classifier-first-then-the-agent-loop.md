# 0020. Build the single-call line classifier first, then the agent loop on native function calling, with tools and turns added to the request hash without moving existing hashes

- Status: Accepted
- Date: 2026-11-30

## Context

Architecture.md's fourth model job is adjudication: an agent loop, hand-written in Go, that reads the normalised claim, calls typed tools and submits a category, decision, clause IDs and confidence for every line. Each model turn and each tool call is an activity, and the conversation lives in Postgres. The evals keep a single-call baseline, so the loop has to earn its extra cost.

Four facts shape how it's built for the demo ([week-4.md](../plan/week-4.md)):

- `internal/llm` today sends one request with content parts and a response schema. It has no tools and no turns. `RequestSummary` encodes every field without `omitempty`, and `HashVersion` is 1. A test pins one request's hash, and 433 cassettes are committed: 341 classification and 92 line-items.
- Every flash-lite job shares 500 requests a day ([ADR 0016](0016-gemini-free-tier-for-development.md)). A single call per claim is about 57 requests on the dev half. The loop is about 285 at five turns, and up to 684 at the 12-turn cap.
- A loop turn resends the conversation. By turn six it carries about 20,000 to 30,000 input tokens, so the free tier's 250,000 tokens a minute limits the loop before its 15 requests a minute.
- The demo has two weeks. The single-call classifier is a JSON job the model layer already supports, so it needs no new capability.

## Decision

**The single-call line classifier comes first** (`line_classifier.v1`, on `gemini-3.5-flash-lite`).

- It takes the normalised draft: descriptions as untrusted, length-capped data, line labels, the stay, the procedure and the history. It never sees an amount or a payable (architecture.md).
- It returns, per line, the category, the Annexure A item ID or none, the treatment tie, the clause IDs and an integer confidence. For the claim, it returns the listed-condition ID or none and the pre-existing judgment with a confidence.
- Code rejects an unknown category, item ID or clause ID (the clause IDs are the rule pack's), with one re-ask, and records every disagreement with the code-side lookups ([ADR 0018](0018-hand-checked-wording-lists.md)) as a routing reason.
- It is the baseline architecture.md requires, and the demo's fallback: if the loop slips, the demo runs on it.

**The loop follows, on Gemini's native function calling**, with strict function declarations and the mode that requires a call on every turn, so every turn ends in a tool call and the loop can only end with `submit_adjudication`, a turn limit or a token budget.

- Tools for the demo: `get_claim_facts`, `lookup_item_list`, `check_waiting_period`, `flag_for_review` and `submit_adjudication`.
- `get_clause` and `search_clauses` wait for the clause table.
- Each model turn and each tool call is an activity on `claims-model`, and the conversation is stored in Postgres by run and turn.

**Tools and turns join the request hash without moving existing hashes.**

- `llm.Request` gains tool declarations and earlier turns (model function calls and tool results). `RequestSummary` gains them as new fields encoded with `omitempty`: each tool by name and the SHA-256 of its declaration's canonical JSON, and each earlier turn by role and the SHA-256 of its canonical content.
- A request with no tools and no turns encodes exactly as today, so `HashVersion` stays 1.
- The pinned request hash, and a replay of every committed cassette, prove it before anything new is recorded.
- A turn's hash covers every earlier turn, so a recording stopped by the daily limit resumes at the next turn the following day, replaying the earlier ones.

**The limiter holds tokens as well as requests.** Before each call it counts the request's estimated input tokens against the minute's limit, so a long conversation waits rather than drawing a 429.

## Consequences

- The demo has an adjudication path after one recorded job of about 57 requests, and the loop is measured against it on the same claims and the same end-to-end metrics.
- Every classifier and loop request carries the normaliser's output and the lists' IDs. A change to either misses those cassettes, so both are frozen and pinned before recording.
- Function calling is Gemini's form of a capability architecture.md expects every adapter to declare (strict tool inputs). A Claude adapter later maps the same `llm.Request` fields to its own tools.
- The loop's recording needs a day of its own at the free tier's limit, two if most claims run long.
- Leaving out empty fields is now part of the hash's contract. A future field must follow it, or bump `HashVersion` deliberately.

## Alternatives considered

- **The loop only, with no single call.** Architecture.md requires the baseline, and the loop is the riskiest piece of a two-week demo.
- **The loop as JSON actions in a response schema,** with no function calling. Our schema subset has no `anyOf`, so one action schema covering five tools would need every argument nullable. It's weaker than strict declarations, and it differs from what a Claude adapter would send.
- **Bump `HashVersion` for the new fields.** Every committed cassette would miss, about 440 requests to re-record (most of a day's quota) for no change in what any existing request asks.
- **Let the agent see the payable.** Architecture.md rules it out: categories shouldn't depend on the payout, and it gives injected text a target.

## Addendum, 3 December 2026: the tool choice is part of the request hash

**Why.** The decision above lists two new fields for `RequestSummary`, the tools and the earlier turns. Session 5 added a third, `ToolChoice`: whether a turn must end in a call. It changes what the model is asked, as a tool or a turn does, so two requests that differ only in it must hash apart.

**Decision.** `tool_choice` joins the hash under the same rule as `tools` and `turns`. It is encoded with `omitempty`, so a request that leaves it at its zero value (no required call, as every job before the loop sends) encodes exactly as before, and `HashVersion` stays 1. `TestToolsAndTurnsJoinTheHash` holds that a change to the tool choice alone moves the hash, and `TestEveryCommittedCassetteStillHashesToItsName` that every committed cassette still hashes to its name.

**Consequences.** "A future field must follow it" (above) now covers three fields, not two. A request's earlier turns must also end in the tools' results: request validation refuses a conversation whose last turn is the model's, since its calls have no answer.

## Addendum, 3 December 2026: the loop is the default, by the end-to-end eval

**Why.** The decision above keeps the single call as the baseline the loop has to beat, and week 5's plan fixed how before the loop ran ("Decide first", accepted 1 December): on the dev half, in the end-to-end report, "the loop becomes the default only if it has **no more silent errors** and a **payable exact match at least the single call's**; a tie goes to the single call, which costs about a fifth of the requests." Silent errors are counted twice, with every reason and ignoring `incomplete_packet`, and the loop must have no more on both counts; an equal payable exact match is the tie. `evals/endtoend`'s `Decide` applies the rule, with a table test, and every end-to-end report records the verdict, which CI compares with the latest committed report.

**Result.** The first end-to-end report (`evals/reports/endtoend/2026-12-03-5b1fde07d452`, on the 57 dev claims, replayed from the committed cassettes, both modes on the same drafts):

| | single call | agent loop |
| --- | --- | --- |
| Payable exact match | 42 of 57 | 44 of 57 |
| Golden packets against `golden-cases.csv` | 15 of 22 | 15 of 22 |
| Line payable exact match | 677 of 753 | 689 of 753 |
| Silent errors, every reason / ignoring `incomplete_packet` | 0 / 0 | 0 / 0 |
| Claims computed | 54 | 53 |
| Share routed (one reason or more) | 56 of 57 | 52 of 57 |
| Requests per claim, whole path / its own step | 11.0 / 1.0 | 13.7 / 3.7 |
| Input tokens per claim, its own step | 7,051 | 30,673 |

**Decision.** The loop has no more silent errors and a higher payable exact match, so it is the default: compose.yaml passes `AGENT_MODE=${AGENT_MODE:-loop}` to the worker, and `.env.example` sets `AGENT_MODE=loop`. The worker's own default when the variable is absent stays `single`, so a worker run outside Compose doesn't change mode silently. `single` remains supported and tested, and `.env` can set it.

**Consequences.**

- A claim costs about 3.7 times the model requests and 4.3 times the input tokens of its own step (13.7 against 11.0 requests over the whole path). On the free tier that is still well inside 500 a day for a demo.
- The loop routes fewer claims and gives fewer `condition_judgment` (23 against 46) and `low_confidence` (10 against 40) reasons. Its two silent-error counts are zero on the dev half, but three of its wrong payables (`golden-38`, `-43` and `-47`) reach a person only through reasons unrelated to that error (`incomplete_packet`, `differential_billing_unknown`, `stay_inferred`). The routing thresholds were tuned on this dev half, so these figures are the best case; the honest comparison is a `--release` run on the test half, after the demo and with Sai's go-ahead, and the verdict is revisited then.
- The wrapped-description fixture has no loop cassettes: its loop line in the report fails as "not recorded". The instruction fixture's loop line is the injection run and its control, on the truth-copied bill.

## Addendum, 3 December 2026 (week 6, session 1): the single call is the default again, by the stricter count

**Why.** Week 6's plan ("Decide first" items 1 to 3, accepted 3 December, before the stricter count's first run) adds a third silent-error count. A wrong payable is caught only if every cause has a related reason. A cause is a field of the engine's input that differs from the truth's and moves the payable when the truth's value is put in on its own. A line cause needs a reason on that line, and a condition cause needs `condition_judgment`. The rule gains one condition: the loop stays the default only if, besides the rule above, it has no more silent errors on the stricter count than the single call. The default follows the latest result, in `compose.yaml` and `.env.example` together.

**Result.** Report `evals/reports/endtoend/2026-12-03-cd412ea52718`, on the same cassettes as the addendum above:

| | single call | agent loop |
| --- | --- | --- |
| Payable exact match | 42 of 57 | 44 of 57 |
| Silent errors, every reason / ignoring `incomplete_packet` | 0 / 0 | 0 / 0 |
| Silent errors, strict | 2 | 7 |

- **The single call's two** are `seeded-cataract-day-care-02` and `-05`. The pharmacy bill's eye drops aren't tied to the cataract, and those lines carry no reason of their own.
- **The loop's seven:**
  - `golden-38`, `-43` and `-47`: a condition cause with no `condition_judgment`. The loop answered pre-existing "no" (and accident "no") with confidence 90 to 100 on packets that print no discharge summary.
  - `seeded-icu-step-down-03`, `-04`, `-06` and `-09`: "Equipment Charges" (`B1-L003`) read as `icu-charges`, with no reason on that line. The single call misreads the same line on six ICU claims, but flags it each time (`line_flagged` and `low_confidence`).

**Decision.** The loop has more silent errors on the stricter count, so the single call is the default:

- compose.yaml passes `AGENT_MODE=${AGENT_MODE:-single}` to the worker;
- `.env.example` sets `AGENT_MODE=single`;
- `loop` remains supported and tested.

**Consequences.**

- **An existing `.env` keeps `AGENT_MODE=loop`.** `dev up` adds only variables that are new in `.env.example`, so a developer edits `.env` to follow the default.
- **Four of the loop's seven rest on a truth that will change.** Sai decided ICU equipment by reading (a) on 3 December: Definition 24's "monitoring devices" make it `icu-charges`. The truth is corrected in week 7, day 1, with prompt v2. After that the four ICU claims are no longer wrong payables, and the verdict is re-applied on that report.
- **Session 2 adds a rule for the three golden claims.** Its no-summary routing rule (ADR 0022's amendment) adds `condition_judgment` to them. The verdict is re-applied on session 2's report by the same rule.

## Addendum, 6 December 2026 (week 7, session 1): the loop is the default again, on the corrected truth

**Why.** The week 6 addendum above left two things to re-apply: four of the loop's seven strict silent errors rested on the ICU equipment truth, which week 7 corrected under reading (a) (Definition 24's "monitoring devices"), and session 2's no-summary rule had since added `condition_judgment` to the three golden claims. The rule is unchanged, and applied as written: the loop becomes the default only if it has no more silent errors than the single call on every count (every reason, ignoring `incomplete_packet`, and strict) and a payable exact match above the single call's (a tie goes to the single call).

**Prompt v2 was measured and rejected.** Week 7's day 1 recorded a v2 of both prompts (Definition 24's monitoring devices and eye preparations on a cataract claim's pharmacy bill) and Sai decided on 6 December not to adopt it for either job: the classifier lost category floors and made three confident golden errors (`golden-52` and `golden-32`), and the loop failed the injection fixture, hit its token budget on three claims and dropped four floors. `models.yaml` is back on v1 for both jobs, the 270 v2 cassettes are deleted and no v1 cassette was touched. This result is therefore **report B**, v1 on the corrected truth: `evals/reports/endtoend/2026-12-06-dbdd5180a3ec`, which equals report A (`2026-12-06-46e0f49bb3ed`) in every figure, and the extraction report `2026-12-06-8c01135c7e85` equals `2026-12-06-5ce02d23bd4e`.

**Result.** On the 57 dev claims, both modes on the same drafts, replayed from the committed cassettes:

| | single call | agent loop |
| --- | --- | --- |
| Payable exact match | 48 of 57 | 49 of 57 |
| Golden packets against `golden-cases.csv` | 15 of 22 | 15 of 22 |
| Lines | 719 of 753 | 731 of 753 |
| Silent errors, every reason / ignoring `incomplete_packet` | 0 / 0 | 0 / 0 |
| Silent errors, strict | 2 | 0 |
| Claims computed / routed | 54 / 56 | 54 / 52 |
| Requests, whole path / its own step | 627 / 58 | 780 / 211 |

The single call's two strict errors are `seeded-cataract-day-care-02` and `-05`: the pharmacy bill's eye drops aren't tied to the cataract, and those lines carry no reason of their own. That miss stays open for the single call only.

**Decision.** The loop has no more silent errors on any count and a higher payable exact match (49 against 48), so it is the default:

- `compose.yaml` passes `AGENT_MODE=${AGENT_MODE:-loop}` to the worker;
- `.env.example` sets `AGENT_MODE=loop`;
- the worker's own default when the variable is absent stays `single`, and `single` remains supported and tested.

**Consequences.**

- **An existing `.env` keeps its value.** `dev up` adds only variables that are new in `.env.example`, so a developer whose `.env` says `AGENT_MODE=single` edits it to follow the default.
- **Cost.** The loop's own step takes about 3.7 requests a claim against 1.0, so a claim is 13.7 requests over the whole path against 11.0. That is still well inside 500 a day for a demo.
- **Routing.** The loop routes four claims fewer (52 of 57 against 56), so five claims carry no routing reason (the single call has one). They still reach a person as an empty review task. A person still sees every claim (ADR 0022), and a denial is always a person's.
- **Dev half only.** The routing thresholds and the prompts were tuned on this half, so these figures are the best case. The honest comparison is a `--release` run on the test half, with Sai's go-ahead, and the verdict is revisited then.

## Addendum, 17 December 2026 (week 8, session 5): the test half's verdict, and the default stays the loop

**Why.** The paragraph above says the verdict is revisited on the test half. The release run (ADR 0029) sent it once, on Sai's written go-ahead in #77, and wrote one report: `evals/reports/release/2026-12-17-e9ab6c467de5`. Its 954 stored answers replay with no key and reproduce it. No fix was made after the run started, and nothing was tuned on this half.

**Result.** On the 55 test claims (30 of them golden packets), both modes on the same drafts, the dev half's figure beside each:

| | single call, test | single call, dev | agent loop, test | agent loop, dev |
| --- | --- | --- | --- | --- |
| Payable exact match | 41 of 55 | 48 of 57 | 42 of 55 | 49 of 57 |
| Golden packets / seeded claims | 18 of 30 / 23 of 25 | 15 of 22 / 33 of 35 | 18 of 30 / 24 of 25 | 15 of 22 / 34 of 35 |
| Silent errors, every reason / ignoring `incomplete_packet` | 0 / 0 | 0 / 0 | 0 / 0 | 0 / 0 |
| Silent errors, strict | 2 | 2 | 2 | 0 |
| Deductions citing a clause the pack has | 826 of 828 | 1005 of 1005 | 815 of 817 | 1011 of 1011 |
| Claims computed / routed | 52 / 55 | 54 / 56 | 51 / 53 | 54 / 52 |
| Requests per claim, whole path | 9.8 | 11.0 | 12.6 | 13.7 |
| Input tokens per claim, whole path | 18,260 | 19,711 | 42,129 | 43,495 |

**Decision.** The rule written before the loop ran, applied as written: the loop has no more silent errors than the single call on any of the three counts (0 and 0, and 2 against 2 strict) and a higher payable exact match (42 against 41), so it is the default. It already is, so `compose.yaml`, `.env.example` and the worker's own default are unchanged. Because the default didn't move, this half chose nothing and the figure isn't flattered by the choice.

**What the figures say, stated plainly.**

- **The margin is one claim.** The loop's lead rests on 42 against 41, and the dev half's strict advantage (0 against 2) did not hold: both modes have 2 strict silent errors on the test half. The loop costs about 2.3 times the input tokens a claim and 12.6 requests against 9.8.
- **The 95% payable target isn't met** in either mode (74.5% and 76.4%), nor is the 100% clause-reference target (99.8% in both: two deductions in each mode cite a clause the pack lacks). Categories meet their 92% target (98.9% and 96.4%).
- **Both modes' wrong payables are listed in the report with their causes.** Six of the loop's nine are condition cases (a listed group or an onset the draft reads differently from the truth), each routed with `condition_judgment`; the other three are `golden-06` (differential billing, routed), `golden-30` (two treatment lines with no reason related to them) and `golden-31` (three item-list lines, no related reason). `golden-30` and `golden-31` are the loop's two strict silent errors; the single call's are `golden-31` and `seeded-cataract-day-care-08`.
- **Every claim still goes to a person.** A silent error here is a wrong payable with no reason to look at it; none occurred on the first two counts.
- **What might improve these figures** is open work for the dev half after week 8, not for this half.
