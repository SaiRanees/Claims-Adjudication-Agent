# 0023. Version every change to the claim workflow with the patching API, and guard it with replay tests on committed histories

- Status: Accepted, 2026-12-04. Sai accepted week 6's "Decide first" item 7 on 3 December: the patching API, and the CLAUDE.md wording below word for word.
- Date: 2026-12-04

## Context

`ClaimWorkflow` (`internal/workflow/claim.go`) is about to keep claims open for days. Until week 6, every workflow ends at `in_review` (ADR 0022), so a deploy could terminate whatever was running and nothing was lost but a retry. Session 5 adds a wait for a reviewer's decision, and week 7 adds a wait for missing documents. A claim waiting there can't be terminated by a deploy: the new worker has to carry on the workflow the old worker started.

Temporal replays a workflow's history through the current code every time a worker picks it up. If the code now issues different commands in a different order from the ones recorded, the replay fails with a nondeterminism error and the claim is stuck. Two things are true before this ADR:

- `ClaimWorkflow` has one version marker, `agent-mode` (`workflow.GetVersion`), added in week 5 when the agent loop arrived.
- No test replays a recorded history, so nothing would catch the next change made without a marker.

The Temporal Go SDK (v1.52.0) offers two ways to change a running workflow safely:

- **The patching API:** `workflow.GetVersion(ctx, changeID, minSupported, maxSupported)` records a marker the first time a workflow passes it. A history recorded before the change has no marker and gets `DefaultVersion`, so the old branch runs. A new history gets the new version.
- **Worker deployment versioning:** each worker build gets a version, and the server pins each workflow to the build that started it, so old and new workers run side by side until the old workflows drain.

## Decision

**Every change to `ClaimWorkflow`'s commands goes behind `workflow.GetVersion`.** A command is anything that writes an event to the history: starting an activity or a timer, waiting on a signal channel in a new place, changing an activity's options in a way the history records, or changing the order of any of these. A change ID names the change (`agent-mode`, then `review-decision` for session 5's wait, and so on) and is never reused. A branch is removed only when no history that needs it can still be running, and its removal is a change of its own.

**Committed histories guard it.** `internal/workflow/replay_test.go` replays every history under `internal/workflow/testdata/histories/` through the current `ClaimWorkflow`, with the production worker's interceptor (Temporal's tracing interceptor), in CI's Go job with no stack. A change without a marker fails it. The test also pins the list of history files, so a deleted history fails it too, and decodes every payload in every history into its known Go type, so a history holds IDs, counts and enums only (ADR 0004).

**Histories are exported by a Go helper through the Temporal client, never by hand.** `workflow.HistoryExporter` reads a completed workflow's history with `client.GetWorkflowHistory` and writes it with `temporalproto.CustomJSONMarshalOptions`, the format `client.HistoryFromJSON` reads. It writes only a file that doesn't exist yet, refuses a dirty tree, and refuses any history that contains the machine's host name or the user's home folder. The stack tests that run the export dial Temporal with a fixed identity, and an export run turns sticky execution off (a sticky task queue is named after the host), so no host name is recorded. The export runs only when `TEST_EXPORT_HISTORIES` is set, never in an ordinary `dev test`.

**The rule, in CLAUDE.md, in the wording Sai approved:** "Recorded workflow histories under internal/workflow/testdata/histories change only by an export run, from a clean tree. Never edited, re-exported or deleted to make a replay test pass; a failing replay is fixed with a version marker."

### A worked example: session 5's review wait

Session 5 makes `ClaimWorkflow` wait for a `reviewDecided` signal after `AdjudicateClaim`. Without a marker, a history recorded before session 5 ends with `AdjudicateClaim` completed and the workflow completed. Replaying it through the new code, the workflow would block on the signal where the history says it completed, and the replay test fails.

With the wait behind `GetVersion(ctx, "review-decision", DefaultVersion, 1)`:

- the committed histories, recorded before the marker existed, get `DefaultVersion`, end at `in_review` as they did, and replay;
- a workflow started after the deploy gets version 1 and waits for a decision;
- the new branch's own histories are exported once session 5 runs it, and from then on guard it too.

## Consequences

- A deploy no longer has to terminate running claims, which the review and missing-documents waits need.
- Every change to the workflow costs a marker and, for a new branch, an export run. Each marker stays until no history that needs it can still be running.
- The committed histories are test fixtures with the same standing as cassettes (ADR 0014): they change only through their own tool.
- The replay test runs with no stack, so CI's Go job catches a change without a marker on every pull request.
- The workflow's code keeps every old branch it still needs, so it grows with each change until old branches are retired.

## Alternatives considered

- **Worker deployment versioning.** It needs more than one worker build running at once, each polling with its own build ID, and a server-side routing configuration. Compose runs one worker, and the demo and the tests would need two. It suits a larger deployment, and this ADR can be superseded if the project gets one.
- **Terminate and restart running workflows on every deploy.** Fine while every workflow ends at `in_review`, but not once a claim waits for a reviewer or for documents: its wait and its place in the process would be lost.
- **A new workflow type per change (`ClaimWorkflowV2`).** Old workflows keep running on the old type, so no marker is needed. But both types must be registered and maintained until the old ones drain, the relay must know which type a claim's messages go to, and the API's outbox rows name the type (`claims.WorkflowType`).
- **No committed histories, only careful review.** A missing marker is easy to overlook, and the failure shows only when a long-waiting workflow is replayed in production.
