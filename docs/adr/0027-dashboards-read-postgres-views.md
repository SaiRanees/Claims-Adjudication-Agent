# 0027. Dashboards and alerts read Postgres through views, as a role that can read nothing else

- Status: Accepted, 2026-12-08. Sai accepted week 8's "Decide first" items 1 and 2, with the proposed targets: 10 days, 24 hours and 2 hours, and 5 minutes.
- Amended 2026-12-13, week 8, session 3: a fourth view and alert closes "One gap" (addendum below). Its target is proposed, for Sai to set.
- Date: 2026-12-08

## Context

An operator has no view of three things that need a person: review tasks nobody has decided, claims whose workflow failed or stopped moving, and document requests past their due time. The services export traces only, and no Go code records an OpenTelemetry metric. `review_tasks` has no due time, and the wording's 15-day settlement timer isn't built, so "overdue" had no definition.

Postgres already holds all of it. The pinned `grafana/otel-lgtm:0.41.2` image holds Grafana 13.3.1 with its PostgreSQL data source bundled, and reads provisioning files from `/otel-lgtm/grafana/conf/provisioning/`. A proof before this ADR mounted one data source and one alert rule from files: the data source connected over the Compose network, and the rule evaluated.

## Decision

### The role

`claims_dashboard` is a third login role. It can connect to `claims`, use the schema `reporting`, and `SELECT` from that schema's views, and has no privilege on any table. Its sessions are read-only by default, with a 10-second statement timeout and at most 10 connections. `scripts/db-check.sh` holds its privileges and the views' columns, and fails on any difference.

`db/init/dashboard/role.sql` is its one definition, and is safe to run again. `01-roles.sql` includes it on an empty volume and in CI. On a volume that already exists, `dev up` and `dev migrate` run it, so migration 000009 never meets a database without the role. The password is `CLAIMS_DASHBOARD_PASSWORD`, read from the container's environment, so it is never an argument on a command line.

### The views

Migration 000009 creates them in `reporting`. They hold IDs, statuses, reason codes and times: no name, no amount, no document text. Each leaves out test claims (`created_by` starting `test-`, [ADR 0026](0026-skip-test-claims-on-the-dev-stack.md)). A view reads its tables as its owner, which is why the role needs no grant on them.

| View | Shows | Alerts on |
| --- | --- | --- |
| `review_tasks_past_target` | An undecided task whose claim was submitted more than **10 days** ago | Every row |
| `failed_and_stuck_claims` | Every `failed` claim, and every claim in `submitted`, `validating`, `extracting` or `adjudicating` unchanged for more than **2 hours** | Stuck claims, and claims that failed in the last **24 hours** (the `alerting` column) |
| `overdue_document_requests` | A claim still `awaiting_documents` more than **5 minutes** after its request's `due_at` | Every row |
| `claims_by_status` | The number of claims in each status | Nothing |

Why these targets:

- The wording settles within 15 days of submission, so 10 days leaves five. Which time that counts from is still open ([ADR 0025](0025-asking-for-missing-documents.md)); `submitted_at` is the earlier, so it warns sooner.
- `failed` has no way out in the status chain, so without a window one failure would hold the alert on for good. The dashboard still lists every failed claim.
- A rate-limited step gives up after an hour without progress, so two hours without a change is not a healthy wait.
- The workflow's own timer closes a request, so one that stays open is a stuck workflow.

"Unchanged" and "became failed" are read from `claims.updated_at`, which a trigger sets on every update. A failed claim's reason code comes from its `claim.status_changed` audit event.

### Grafana

One data source (uid `claims-postgres`), one dashboard and three alert rules, all from files in `deploy/grafana/`, each mounted on its own so the image's own provisioning stays. Alerts show in Grafana only: no contact point is provisioned, the default policy's receiver is `empty`, and mail is off in the image.

## Consequences

- No new Go or npm dependency, and the figures are the system of record's own.
- A target is part of a view, so changing one is a new migration, reviewed like any other.
- The image gives anonymous visitors Grafana's Admin role, so anyone who reaches port 3000 can query as `claims_dashboard`. That is only the views, and the port is bound to 127.0.0.1. A deployment would need Grafana's own authentication.
- **One gap** (closed by the addendum below). A claim whose task is decided but whose recompute or finalize stops without moving it stays `in_review` with no open task, and no view shows it. A step that gives up moves its claim to `failed`, which does show.
- A claim made through the API by any subject without the `test-` prefix, such as `demo` or `web-test`, shows like a real one. A `demo` claim left in review will fire the task alert ten days later.
- A new view or column is a change to `db-check`'s lists.

## Alternatives considered

- **OpenTelemetry metrics,** as architecture.md's pipeline describes. It needs the metric SDK and the OTLP metric exporter, two new modules, and a periodic query in one service to feed the gauges.
- **Grant the role `SELECT` on the tables.** A dashboard query could then read names, amounts and document text, and anonymous Grafana visitors with it.
- **Views in `public` beside the tables.** A schema of its own keeps the role's list short and makes an accidental grant stand out.

## Addendum, 2026-12-13: a claim in review with no task to act on

**Proposed.** The target below is a product choice, so it is Sai's to set, as the first three were.

The gap in "Consequences" is closed by a fourth view, `reporting.in_review_without_task` (migration 000010), and a fourth alert on it.

- **What it shows.** A claim that is `in_review` and has no task that isn't decided. A decision marks its task decided, and the workflow then opens the next version's task (`RecomputeClaim`) or moves the claim to `decided` (`FinalizeClaim`), both within seconds. A claim that stays in this state has had its decision recorded and nothing done with it, and no person has a task to open. `failed_and_stuck_claims` can't show it, because `in_review` is a status that waits for a person.
- **The target is 2 hours,** the stuck-claim rule's, counted from the claim's last decision (`review_tasks.decided_at`), or from its last change if it has no task at all. A claim with a later task open is not shown, however old its earlier decisions.
- **Its columns** are the claim's ID and status, the last decision's outcome (`approve`, `correct` or `override`, never a figure), the time it counts from and its age. Test claims are left out, as in every view.
- **The dashboard** gains a count and a list beside the others, and the alert is a count of the view's rows, firing on any, like the other three.
- **What it doesn't see.** A claim with an open task whose workflow is gone shows as an open task, and so under the first alert once it is ten days old. Nothing here watches a Temporal workflow itself.

Shown firing and clearing on the running stack: not yet. This was written with Docker stopped (week 8, session 3), so the view's cases are a database test that CI's Database job runs, and the screenshots wait for the stack, with the session 4 freeze gates.
