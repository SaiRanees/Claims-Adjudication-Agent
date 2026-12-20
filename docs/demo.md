# The demo: one claim from the page to a person's review

This runbook takes one synthetic claim from a fresh clone to `in_review`: uploaded through the web page, read by the model, adjudicated by the rules engine, routed, and waiting for a person with its proposed payable, its reasons and its audit chain. It's week 5's demo (docs/plan/week-5.md, session 7), followed again from a fresh clone and recorded live on 20 December 2026, in week 8's session 6, on the release candidate. Everything in it is synthetic ([ADR 0006](adr/0006-synthetic-data-only.md)).

The claim is `seeded-medical-09`, chosen by a rule written before any live result: the first of week 4's six new dev packets, in `split.csv` order, that no acceptance test uses and whose end-to-end run computes with no `incomplete_packet` reason.

## What you need

- Windows with Go 1.27 and Docker Desktop. About 8 GB of RAM is enough if `otel-lgtm` is stopped while the browser runs (step 4).
- A Gemini API key from Google AI Studio, on a project with no billing ([ADR 0016](adr/0016-gemini-free-tier-for-development.md)). The run makes about 25 requests on `gemini-3.5-flash-lite`, of the free tier's 500 a day; 45 is the most it should take. Without a key, step 4 has a rehearsal that makes no live call.

## 1. Start the stack

```powershell
git clone https://github.com/SaiRanees/Claims-Adjudication-Agent.git claims-agent
cd claims-agent
go run ./cmd/dev up        # creates .env from .env.example the first time
go run ./cmd/dev migrate
go run ./cmd/dev seed      # the synthetic policy and members, then the dev half's scenarios
```

Put the key in `.env` as `GEMINI_API_KEY=...` with an editor. Never paste it on a command line, where the shell's history would keep it. `.env` is git-ignored.

`dev up` and `dev reset` act on the Compose project `claims-agent` whichever folder they run in, so a second checkout shares the first one's containers and data. `go run ./cmd/dev reset` deletes all of it. On a stack that already has data, `migrate` reports "no change" and `seed` is safe to run again.

## 2. Start the app and the page

```powershell
go run ./cmd/dev app       # api, relay, worker and the web page; lets the page PUT uploads to the bucket
```

The page is at http://localhost:5173. The worker classifies lines in the mode `AGENT_MODE` gives it: `loop` by default (compose.yaml), the verdict of the release run on the test half ([ADR 0020](adr/0020-line-classifier-first-then-the-agent-loop.md)'s addendum of 17 December, which names the loop by one claim); set `AGENT_MODE=single` in `.env` for the single call. An existing `.env` keeps whatever it already says, so one that says `single` stays on `single` until it is edited. The worker's first log lines say which mode it runs (`"agentMode":"loop"`).

On a machine with little free memory, the first build can end with `error reading from server: EOF`. Run it again with `COMPOSE_PARALLEL_LIMIT=1` set (PowerShell: `$env:COMPOSE_PARALLEL_LIMIT = "1"`), which builds one image at a time, and a registry timeout (`failed to resolve source metadata`) is also cleared by running the command again.

## 3. The packet and the form's values

```powershell
go run ./cmd/datagen render -only seeded-medical-09 -check
go run ./cmd/datagen claim seeded-medical-09
```

`render` writes the packet's PDFs to `out/packets/seeded-medical-09/` and reads every page back to check it. `claim` prints what the form takes: the member ID, the admission and discharge dates, the hospital, the claimed amount in rupees (₹51,652.50), and the files in the order to pick them (the claim form, the hospital records, the bills).

## 4. Submit it through the page

```powershell
go run ./cmd/dev token submitter     # a 12-hour bearer token
```

Paste the token into the page's **Bearer token** field (it's masked, and kept in the page's memory only). Fill in the form from step 3, pick the three files in order, and press **Upload and submit**. Don't share a screen while the token is on the clipboard.

The status line below the button stays in view and follows the claim through `validating`, `extracting`, `adjudicating` and `in_review`. The run of 20 December took 1 minute 48 seconds from the claim's creation to `in_review`, with 22 model calls (the day's count went up by 24); a slow minute on the free tier can stretch it.

To record it as a video instead, `go run ./cmd/dev demo` does step 4 with Playwright in its pinned image. It mints its own token and writes `out/demo/seeded-medical-09.webm` (git-ignored), about 2 minutes 20 seconds long. On an 8 GB machine, run `docker compose stop otel-lgtm` first. `go run ./cmd/dev demo -replay` rehearses it with the worker keyless and the model queue served from the committed cassettes. It makes no live call, and its video is `out/demo/seeded-medical-09-rehearsal.webm`. Run the rehearsal first, and the live recording only when it passes.

## 5. What you should see

The page ends at **Claim status: in_review** with:

- the status timeline, read from the audit events: `draft`, `submitted`, `validating`, `extracting`, `adjudicating` and `in_review`, each with its time;
- **Proposed: a person decides.** Nothing is paid or denied without a person;
- the reasons for review, if any. In the end-to-end eval's replay, the loop gave this claim none and the single call `condition_judgment`. The live run of 20 December in loop mode gave none ("None found; a person still reviews every claim."), and a claim with no reason still goes to a person, with an empty task;
- the claimed, deducted and payable totals, then every line with its category, billed and proposed payable and the clauses that applied, and the adjustments.

The run of 20 December proposed **₹44,288.90** of ₹51,652.50 claimed (₹7,363.60 deducted), exactly the truth's figure and the same as the recording of 3 December. The worker runs live, so another run's answers can differ from the recorded ones; show a difference as it is.

## 6. Check the audit chain

```powershell
go run ./cmd/dev db-check
```

It checks the grants, the constraints and every claim's hash-chained audit trail, and ends with `all checks passed`. The recorded claim has 19 events: `claim.created`, each of the three files' `document.registered`, `document.uploaded` and `document.accepted`, `claim.submitted`, `documents.complete`, four `claim.status_changed` (to `validating`, `extracting`, `adjudicating` and `in_review`), `packet.checked`, `adjudication.created` and `review_task.opened`. The claim has no `document_requests` row, because its packet isn't missing a gating document.

## 7. The operations dashboard

With `otel-lgtm` running (stop it for the recording in step 4, and start it again with `docker compose start otel-lgtm`), http://localhost:3000/d/claims-operations shows the operations dashboard, and Grafana's Alerting page its four alert rules ([ADR 0027](adr/0027-dashboards-read-postgres-views.md)). On 20 December it served with no login, and the rules read Postgres as `claims_dashboard`. On a stack with no old claims all four are Normal. On a stack that has kept data from earlier weeks, **Review tasks past their target** fires, because claims submitted more than 10 days ago are still in review; it is the alert working, not a fault. Test claims never show.

## Afterwards

- Run `docker compose stop relay worker` before `go run ./cmd/dev check`: the database tests skip while those run. The tests leave their claims behind, which `dev reset` clears.
- `out/llm-usage.json` holds the day's request count by Pacific date, shared by the worker and the record runs.
- The worker writes no cassette. The figures that gate a change are the replayed ones: `go run ./cmd/evalrunner endtoend --check`, CI's End-to-end eval job.
