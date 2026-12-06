# The demo: one claim from the page to a person's review

This runbook takes one synthetic claim from a fresh clone to `in_review`: uploaded through the web page, read by the model, adjudicated by the rules engine, routed, and waiting for a person with its proposed payable, its reasons and its audit chain. It's week 5's demo (docs/plan/week-5.md, session 7). Everything in it is synthetic ([ADR 0006](adr/0006-synthetic-data-only.md)).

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

`dev up` and `dev reset` act on the Compose project `claims-agent` whichever folder they run in, so a second checkout shares the first one's containers and data. `go run ./cmd/dev reset` deletes all of it.

## 2. Start the app and the page

```powershell
go run ./cmd/dev app       # api, relay, worker and the web page; lets the page PUT uploads to the bucket
```

The page is at http://localhost:5173. The worker classifies lines in the mode `AGENT_MODE` gives it: `loop` by default (compose.yaml), the end-to-end eval's latest verdict ([ADR 0020](adr/0020-line-classifier-first-then-the-agent-loop.md)'s addendum of week 7, session 1); set `AGENT_MODE=single` in `.env` for the single call. An existing `.env` keeps whatever it already says, so one that says `single` stays on `single` until it is edited.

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

The status line follows the claim through `submitted`, `validating`, `extracting`, `adjudicating` and `in_review`. The recorded run took just over two minutes from the claim's creation to `in_review`, with 22 requests; a slow minute on the free tier can stretch it.

To record it as a video instead, `go run ./cmd/dev demo` does step 4 with Playwright in its pinned image. It mints its own token and writes `out/demo/seeded-medical-09.webm` (git-ignored). On an 8 GB machine, run `docker compose stop otel-lgtm` first. `go run ./cmd/dev demo -replay` rehearses it with the worker keyless and the model queue served from the committed cassettes. It makes no live call, and its video is `out/demo/seeded-medical-09-rehearsal.webm`.

## 5. What you should see

The page ends at **Claim status: in_review** with:

- the status timeline: when the claim was created and its current status (the API shows those two; every status change in between is in the audit chain, step 6);
- **Proposed: a person decides.** Nothing is paid or denied without a person;
- the reasons for review, if any. In the end-to-end eval's replay, the loop gave this claim none and the single call `condition_judgment`; a live run may differ. A claim with no reason still goes to a person, with an empty task;
- every line with its category, billed and proposed payable and the clauses that applied, then the adjustments and the totals.

These are the shape, not exact figures: the worker runs live, so the model's answers can differ from the recorded ones.

## 6. Check the audit chain

```powershell
go run ./cmd/dev db-check
```

It checks the grants, the constraints and every claim's hash-chained audit trail. The recorded claim has 18 events: `claim.created`, each file's `document.registered`, `document.uploaded` and `document.accepted`, `claim.submitted`, a `claim.status_changed` for each step, `packet.checked`, `adjudication.created` and `review_task.opened`.

## Afterwards

- Run `docker compose stop relay worker` before `go run ./cmd/dev check`: the database tests skip while those run. The tests leave their claims behind, which `dev reset` clears.
- `out/llm-usage.json` holds the day's request count by Pacific date, shared by the worker and the record runs.
- The worker writes no cassette. The figures that gate a change are the replayed ones: `go run ./cmd/evalrunner endtoend --check`, CI's End-to-end eval job.
