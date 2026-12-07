# 0026. The dev stack's relay and review queue ignore test claims, under a setting that is off by default

- Status: Accepted, 2026-12-07. Sai accepted week 7's "Decide first" item 12 on 6 December, choosing option (b).
- Date: 2026-12-07

## Context

The database and stack tests run as `claims_app`, which can't delete claims, so their claims stay behind. On a long-lived stack that has two effects:

1. **Undelivered outbox rows.** `dev app`'s relay delivers every due row, so it starts a workflow for each claim a database test left (week 5, session 4: 7,146 rows and 2,882 workflows).
2. **Open review tasks.** The stack tests reach `in_review` through workers of their own, and their tasks fill the reviewer's queue (M3's gate leaves 114 a run). Skipping rows in the relay doesn't touch these.

Every test principal's subject already starts with `test-` (CLAUDE.md's database conventions), and `claims.created_by` records it.

## Decision

A claim whose `created_by` starts with `test-` (`platform.TestPrincipalPrefix`) is a **test claim**. `SKIP_TEST_CLAIMS` is `true` or `false`, anything else stops the service, and **the default is off**. With it on:

- **The relay** never picks a test claim's outbox row. The row stays unpublished, with no attempt counted; `dev reset` clears it. Other claims' rows go out as before, in each claim's order, under `FOR UPDATE … SKIP LOCKED`.
- **`listReviewTasks`** leaves test claims out, unless the caller filters by `claimId`, as every test that reads the queue does. The other review operations are unchanged: a task's ID still works.

Only `compose.yaml`'s `api` and `relay` services set it, to `true` unless `.env` says `false`. The relays and API servers that tests run in-process don't, so a stack test still delivers its own claim's rows and sees its own tasks.

`go run ./cmd/dev stop-test-workflows` counts the running `ClaimWorkflow`s of test claims, reading their IDs from Postgres and the running workflows from Temporal; with `-yes` it terminates them. It deletes no row. It is for the workflows a stack already has.

## Consequences

- A long-lived stack can run `dev test` and then `dev app` without test claims starting workflows or filling the queue. It also covers the rows already there, with no backfill.
- **The setting must stay off outside development.** With it on, a submitter whose subject starts with `test-` would hide their own claims: no workflow would start, and no reviewer's queue would show them. A deployment that never sets it treats such a subject like any other.
- The subjects the browser runs use (`web-test`, `web-test-reviewer`, `demo` and `dev token`'s `dev-<role>`) must not start with `test-`, which a `cmd/dev` test holds.
- Skipped rows stay unpublished, so the relay passes over them on every poll. On a development database with some thousands this costs little; `dev reset` removes them.
- A claim a developer makes with a `test-` subject through `dev app` sits at `draft` with its start undelivered. That is the setting working.

## Alternatives considered

- **(a) Tests mark their own rows:** a migration adds a marker, tests set it, or withdraw their tasks at clean-up through a new task status. It is explicit, but needs a migration, an API path for stack tests to set the mark, a store method only tests call, and a backfill for the rows already there.
- **Delete test data:** `claims_app` has no right to, and `audit_events` and the ledger are append-only by design.
- **A database of their own for the tests:** it would end the leftovers, but the browser runs and the stack tests share one stack on this machine, and a second Postgres and Temporal namespace is more to run for the same effect.
