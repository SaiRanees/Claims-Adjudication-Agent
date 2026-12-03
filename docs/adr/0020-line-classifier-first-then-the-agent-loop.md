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
