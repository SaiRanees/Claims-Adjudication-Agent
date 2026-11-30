# 0017. Run preparation, classification and extraction as per-file and per-part activities that name content, never rows

- Status: Accepted
- Date: 2026-11-30

## Context

Week 3 built preparation, page classification, grouping and line-item extraction, and runs them only in the eval harness, on generated packets, against committed cassettes. Week 4 moves them into each claim's workflow ([week-4.md](../plan/week-4.md)). Four constraints meet there:

- **Temporal's limits.** Only IDs pass through Temporal ([ADR 0004](0004-only-ids-through-temporal.md)), and a workflow's history is capped (50 MB and about 50,000 events, [Temporal docs](https://docs.temporal.io/best-practices/worker)). A claim may hold 50 files of up to 500 pages each, so an activity per page could reach tens of thousands of activities.
- **Idempotency.** Every activity is idempotent, and a retried activity must not pay for a model call twice (architecture.md). `model_calls` is unique on (claim, step, request hash) for that purpose. But Temporal can start a retry while a timed-out attempt is still running, so a `started` row alone can't tell a live call from a dead one.
- **Record and replay** ([ADR 0014](0014-record-and-replay-model-calls.md)). Cassettes are keyed by the request hash. If anything from the database (a UUIDv7, a timestamp, the order rows came back in) reached a request, the workflow's requests would never match the eval's cassettes. Then the workflow couldn't be tested against recorded answers, and a retry that re-inserted rows would hash differently and call again.
- **Rate limits.** The free tier allows 15 requests a minute and 500 a day per project ([ADR 0016](0016-gemini-free-tier-for-development.md)), and architecture.md already puts model calls on their own task queue.

## Decision

**Activities follow files and parts, not pages:**

- `PrepareFile`, one per accepted file, on `claims`;
- `ClassifyFile`, one per file, on `claims-model`, classifying each page that has no stored answer and heartbeating;
- `GroupClaim`, once, on `claims`;
- `ExtractBill`, one per bill part, and `ExtractFacts`, one per discharge-summary part, on `claims-model`;
- `NormalizeClaim`, then `CheckPacket` (the checklist), once each, on `claims`.

Each commits its results as they land, so a retry resumes where the last attempt stopped. A claim's history therefore grows with its files and parts, about a hundred activities at most, whatever its page count. Submit also refuses a packet over 300 pages in all. That limit is about quota, not history: one 300-page claim takes 60% of a day's 500 classifications, which the dev tool's recordings share.

The checklist runs after `NormalizeClaim`, not at grouping, because two of its conditions need extracted facts: surgery (the copied procedure) and an implant billed (the normaliser's candidate, or an implant invoice among the parts).

**Requests name content, never rows.** A model request built in an activity is byte-for-byte the request the eval builds for the same packet:

- a page or page range is named by its file's SHA-256, its page numbers and its derivation version (ADR 0014);
- lines are labelled in claim order (`B1-L007`);
- nothing in a request comes from a database ID, a timestamp or the order of a query's rows.

Activities map labels to row IDs after the call. The same functions build requests in the eval and in the activities.

**Results live in Postgres, insert-only:**

- `document_pages` (unique per file and page);
- `document_parts` (ranges in a file don't overlap);
- `extractions` (one model answer per claim, job and request hash, with its checks), so a re-ask or re-extraction adds a row.

Page text and copied fields never reach logs, traces, audit events or Temporal.

**A call is claimed before it is made.** An activity inserts its `model_calls` row as `started` before calling.

- If a `succeeded` row exists, it reuses the stored response from the object store.
- If a `started` row is older than the attempt's timeout, the next attempt takes it over by raising `attempts` under an optimistic check (`WHERE attempts = $n`), and calls again. A call can therefore be paid twice only when an attempt timed out mid-call, and its `attempts` records it.

**Model calls run on `claims-model`,** with a concurrency cap and Temporal's per-queue activity rate set under the free tier's requests a minute. The client-side limiter still holds the day's count, in the same bind-mounted file the dev tool's record runs use; record runs and the app's worker never run at the same time. A 429 or 503 retries with backoff for about an hour; after that the claim is `failed`, for an operator.

**Tests use the same activities on a replay client.** The worker binary stays `live` only (ADR 0014). Acceptance tests build the activities themselves with a replay client over the eval's committed cassettes. A test on one dev packet checks three things: every request hash the activities make equals the eval's; the stored extractions equal the eval's results; and killing an activity between a call and its commit doesn't call again.

## Consequences

- The committed cassettes test the workflow, not only the eval, with no key in CI.
- A claim's history grows with its files and parts, not its pages.
- Two extra tables of document content in Postgres, readable by the app role, with no `UPDATE` grant.
- A call can be paid twice after a timeout. On the free tier that costs quota, not money, and `attempts` shows it.
- A classification over a large file takes minutes at 15 a minute, so `ClassifyFile` needs heartbeats and a long start-to-close timeout.
- Workflow versioning still waits. Until it lands, dev workflows are terminated when `ClaimWorkflow` changes.

## Alternatives considered

- **One activity per page.** Simplest to write, but a 500-page file alone would add thousands of events, and 50 such files would pass the history limit.
- **One activity for the whole packet.** A crash would redo everything not yet committed, one timeout would govern every call, and the step would make no progress visible.
- **Database IDs in prompts,** for example to name a line. It makes every workflow request miss the cassettes, and turns a retried insert into a new paid call.
- **A child workflow per file.** It bounds each history, but adds a second workflow type, its own versioning and its own signals, for what activities with committed results already give.
