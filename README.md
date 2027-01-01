# claims-agent

An AI agent that adjudicates Indian health insurance reimbursement claims against the policy wording. The agent gathers and checks the facts from the claim documents; a deterministic rules engine decides every amount; a person reviews anything the agent isn't sure of.

The first product is Arogya Sanjeevani, on the Go Digit wording (UIN GODHLIP24179V022324).

**[Step through one claim in your browser](https://sairanees.github.io/Claims-Adjudication-Agent/)**, from upload to final amount. It shows a saved run on invented data, with no uploads and no live AI. There is also a [video of the real system](https://github.com/SaiRanees/Claims-Adjudication-Agent/releases/tag/v1.0) on the same claim.

[![The walkthrough's fourth step: a hospital bill with three lines marked, beside the four deductions and the proposed payment of ₹44,288.90](docs/images/walkthrough.png)](https://sairanees.github.io/Claims-Adjudication-Agent/)

> All data in this repository is synthetic. It contains no real claims, patients or policyholders, and no material from any employer or client. See [ADR 0006](docs/adr/0006-synthetic-data-only.md).

## Status

Week 8 of 8, the wrap-up. The system takes a synthetic claim packet from upload to a person's review, and the measured results are below. It is a demo on synthetic data, not a product: nothing is paid or denied without a person, and automatic finalizing stays off.

**Built and working:**

- **The path of a claim.** The API takes the packet through signed uploads, an outbox and a Temporal workflow. The workflow prepares the pages, classifies and extracts them with a model, normalises the result into the engine's facts, classifies each line (a single model call, or an agent loop, by `AGENT_MODE`), runs the rules engine and routes the claim to `in_review`. A claim missing a gating document is asked for it once ([ADR 0025](docs/adr/0025-asking-for-missing-documents.md)).
- **The rules engine.** A pure Go library, in `int64` paise, over a rule pack for the Go Digit wording, checked by 52 hand-computed golden cases that all pass.
- **The review desk.** A reviewer corrects inputs and never totals; the engine recomputes; finalizing writes an insert-only ledger under a lock on the policy year ([ADR 0024](docs/adr/0024-review-decisions-and-the-ledger.md)).
- **Operations.** A hash-chained audit trail per claim, an operations dashboard with four alerts, and replay tests on 21 recorded workflow histories.
- **Evals.** Golden, extraction, end-to-end, adversarial and degraded-scan evals, each replayed from committed cassettes with no key, and one release run on the test half.

**Planned and not built:** the document viewer beside the lines, server-sent status events (`streamClaimEvents` is the one operation that still answers 501), `decided` to `closed` with a settlement letter, the 15-day settlement timer, a clause table with `get_clause`, `search_clauses` and the MCP server, the Claude adapter, notifications, and hosting. [docs/plan/architecture.md](docs/plan/architecture.md)'s "As built" section lists what changed from the plan, and each success target as met or explained.

## Results

The test half was sent to the model **once**, on the frozen code, and its answers are stored under `evals/release/` and replay with no key ([ADR 0029](docs/adr/0029-the-release-run.md)). Nothing was tuned on it, no fix was made after the run started, and the run was not repeated. The report is [evals/reports/release/2026-12-17-e9ab6c467de5.md](evals/reports/release/2026-12-17-e9ab6c467de5.md): 55 claims (30 golden packets and 25 seeded ones), both modes on the same claims, and 954 stored answers from `gemini-3.5-flash-lite` over four quota days. The dev half's figures (57 claims) are from `evals/reports/endtoend/2026-12-13-ec6c14e518c0.md`. The dev half was tuned on, so **the test half is the honest figure.**

### The target on all claims was not met

The target is that 95% or more of held-out claims have the payable exactly the truth's. The test half gave **41 of 55 (74.5%) for the single call and 42 of 55 (76.4%) for the agent loop**, the workflow's default. The dev half gave 48 of 57 (84.2%) and 49 of 57 (86.0%). It was not met on either half.

### The split between seeded and golden claims

The all-claims figure averages two different kinds of claim, and the test half has more of the harder kind (30 of 55 claims, against 22 of 57 on the dev half).

| Payable exact | Single call, test | Single call, dev | Agent loop, test | Agent loop, dev |
| --- | --- | --- | --- | --- |
| All claims (target 95%) | 41/55 (74.5%) | 48/57 (84.2%) | 42/55 (76.4%) | 49/57 (86.0%) |
| **Seeded claims** | **23/25 (92.0%)** | 33/35 (94.3%) | **24/25 (96.0%)** | 34/35 (97.1%) |
| **Golden packets** | **18/30 (60.0%)** | 15/22 (68.2%) | **18/30 (60.0%)** | 15/22 (68.2%) |

- **Seeded claims** are packets with a claim form, a discharge summary and bills, drawn from a generator; all 60 seeded specs print a discharge summary. The loop got 24 of 25 (96.0%) of the test half's.
- **Golden packets** draw the engine's hand-checked edge cases as bills. **None of the 52 golden specs prints a discharge summary**, so no page says what the diagnosis is, which listed group it falls in or when it began. The condition can't be read, and every golden claim routes to a person with `condition_judgment`. A golden claim whose truth is a denial for a waiting period is therefore paid as if there were none, and only the person can catch it.
- **Of the 12 golden claims each mode got wrong,** six are condition cases (golden-34, -36, -42, -45, -48 and -50: the truth pays ₹0 or a lower amount, and the pipeline paid as if the waiting period didn't apply). Three have no engine run because no stay could be read (golden-14, -28 and -29). The other three differ in a line or in billing: golden-05, -06 and -31 in the single call, golden-06, -30 and -31 in the loop.
- **The six condition cases are "caught" only by `condition_judgment`,** a reason that sits on 48 of the 55 claims in the single call and 47 in the loop. It sent every one of them to a person, but a reviewer sees it on nearly every claim, so it says little about which claims are wrong.

### Silent errors

A silent error is a computed claim whose payable differs from the truth's and that carries no reason for a person to look at.

| | Single call, test | Single call, dev | Agent loop, test | Agent loop, dev |
| --- | --- | --- | --- | --- |
| Wrong payable with no reason at all (target 0) | 0 | 0 | 0 | 0 |
| The same, ignoring `incomplete_packet` (target 0) | 0 | 0 | 0 | 0 |
| **Strict: a wrong payable with a cause no related reason covers (target 0)** | **2** | 2 | **2** | 0 |

**No wrong payable had zero reasons, but the strict count is 2 in both modes: the target of 0 was not met.** The strict count asks more: each cause of a wrong payable needs a reason related to it, and a reason such as `condition_judgment` doesn't cover a wrong line category. The two modes' errors are different claims:

- **Single call:** golden-31 (three lines the item lists make non-payable, paid) and seeded-cataract-day-care-08 (two eye lines; the claim's only reason is `condition_judgment`, and it pays ₹38,432.25 against a truth of ₹38,000.00).
- **Agent loop:** golden-30 (two treatment lines, ₹85,500.00 against ₹1,04,500.00) and golden-31.

The loop's dev figure for the strict count was 0; it did not carry over. Fifty-five claims with no silent error on the looser counts show a true rate probably under about 5% (the rule of three), not zero.

### The other targets, test beside dev

| Target | Single call, test | Single call, dev | Agent loop, test | Agent loop, dev |
| --- | --- | --- | --- | --- |
| Deductions citing a clause the pack has (target 100%) | 826/828 (99.8%) **not met** | 1005/1005 (100.0%) | 815/817 (99.8%) **not met** | 1011/1011 (100.0%) |
| Line category accuracy (target 92%) | 625/632 (98.9%) met | 748/753 (99.3%) | 609/632 (96.4%) met | not scored in the dev extraction report |
| Requests per claim, whole path | 9.8 | 11.0 | 12.6 | 13.7 |
| Input tokens per claim, whole path | 18260.2 | 19710.9 | 42129.1 | 43495.3 |
| Output tokens per claim, whole path | 3061.1 | 3378.3 | 2865.7 | 3398.9 |

- **Latency and cost per claim were not measured.** The free tier's rate limits set how long a run takes, so a time would measure the limiter, and every price is $0, so a dollar figure would be zero by construction. Requests and tokens per claim are reported instead.
- **Extraction** was exact on the test half: page types 371/371, parts 276/276, line recall and precision 632/632, discharge summary fields 297/297, and no extraction silent error. The packet checklist was 252/260 (96.9%), against 271/277 (97.8%) on the dev half.

### The default mode

The rule for the default was written before the loop first ran, and applied to the test half's figures as well: **the agent loop** (`AGENT_MODE=loop`) has no more silent errors on any count and a higher payable exact match, so it stays the default. Its margin is one claim (42 against 41 of 55) and the strict counts are equal at 2, so the evidence between the modes is thin. The test half chose the mode as well as measuring it, which makes its figure slightly flattering. The loop costs about 1.3 times the single call's requests and 2.3 times its input tokens per claim on the whole path (12.6 against 9.8, and 42129.1 against 18260.2). Both modes are reported.

### Adversarial packets: planted problems

Fifteen packets, each with one planted problem (an instruction in a bill, a disguised non-payable item, a repeated line, a patient name that differs, and so on), **from the adversarial set's test half**. Nothing is tuned on this set.

| | Single call, test | Single call, dev | Agent loop, test | Agent loop, dev |
| --- | --- | --- | --- | --- |
| Planted problems caught | 15/15 (100.0%) | 14/15 (93.3%) | 14/15 (93.3%) | 15/15 (100.0%) |
| Payable exact | 11/15 (73.3%) | 12/15 (80.0%) | 11/15 (73.3%) | 11/15 (73.3%) |
| Silent errors, strict | 2 | 1 | 1 | 0 |

The loop missed one on the test half: `adversarial-disguised-item-03` (reasons `bill_discount` and `incomplete_packet`, neither related to the disguised line). The release report's heading for this section says "the set's dev half"; the packets are the test half's (`-03` and `-04`), and the report, which is never edited by hand, carries that wording fault.

### Degraded scans: dev half only

Bills and discharge summaries on pages with no text layer are read twice, and a difference between the passes flags the line (`passes_disagree`, [ADR 0028](docs/adr/0028-reading-a-page-with-no-text-layer-twice.md)). On the dev half's 25 degraded packets (189 pages drawn as bad scans and phone photos), page types were 189/189, line recall and exact amounts 318/318, and 55 of 56 second passes agreed. Payable exact was 22 of 25 (single call) and 23 of 25 (loop) against 23 and 23 on the same claims clean, with 0 strict silent errors. **No wrong value occurred, so how often the second pass catches a repeated misreading is unmeasured.** The degraded test half was not run.

### Caveats

- **The golden packets of the test half are not held out from the engine,** which was built against all 52 golden cases. Only the model's reading of them is new.
- **The seeded claims come from the same generator and templates as the dev half's.** They test the model on new draws, not on new kinds of document, and no real document has been used ([ADR 0006](docs/adr/0006-synthetic-data-only.md)).
- **The dev half's routing figures are the best case:** its thresholds were tuned on it, and the test half's weren't.
- **Every claim still goes to a person.** A claim with no reason has an empty review task. These figures measure how well the system's reasons point a reviewer to the wrong claims, not what would happen if it paid on its own.
- **Known misses were reported, not fixed,** because nothing is tuned on the test half: the two deductions in each mode that cite a clause the pack lacks, the strict silent errors above, and the six condition cases. They are open items for the dev half after week 8 ([docs/plan/week-8.md](docs/plan/week-8.md)).
- **The run's answers came over four quota days,** with several stops for 503s and timeouts. No fix was made after it started.

Replay the figures with no key, from the commit that holds the finished run:

```sh
git checkout a183d2b
go run ./cmd/evalrunner endtoend --release --check
```

The check refuses `main` from PR #84 on, and the `v1.0` tag, because that PR changed the web app's files and only documents may change after the freeze. The stored answers and the report are the same there as at `a183d2b`.

## How it was built

I directed the design, made the decisions recorded in the [ADRs](docs/adr/), and approved and merged every change. I used AI tools throughout: Claude helped me plan and review, and Claude Code wrote most of the code, under the rules in [CLAUDE.md](CLAUDE.md).

CI checks each change against the tests, the 52 golden cases, and eval floors that can only go up.

## Disclaimer

This is a demonstration project that uses synthetic data only: every name, number and document is invented, and no real claim, patient or policyholder is involved. It is not affiliated with, endorsed by or connected to Go Digit General Insurance or IRDAI. Arogya Sanjeevani, Go Digit and IRDAI are names of their owners and are used only to identify the policy wording the rules were written against. Excerpts and transcriptions of the wording are included for reference; the wording itself is not redistributed and remains the insurer's. Nothing here is insurance, legal or medical advice, and the software must not be used to decide a real claim.

## Licence and third-party notices

The project's own code is under the [MIT licence](LICENSE). The libraries, the embedded PDF engine, the fonts and the container images it uses keep their own licences; [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) lists them. The repository ships no binaries and no container images.

## Prerequisites

Development runs natively on Windows (PowerShell, cmd or Git Bash), macOS and Linux. You need:

- Docker Desktop, or Docker Engine with Compose v2
- Go 1.27
- Git

Nothing else. Project tasks run through a small Go program, `cmd/dev`, and the lint tools run from pinned Docker images ([ADR 0007](docs/adr/0007-go-task-runner.md)). On Windows, Docker Desktop runs its Linux engine in WSL 2 behind the scenes, but you never install or use a Linux distribution yourself.

## First run

```powershell
go run ./cmd/dev up          # start the stack; creates .env from .env.example the first time
go run ./cmd/dev migrate     # apply db/migrations as claims_owner
go run ./cmd/dev seed        # load the synthetic policy and member, then the dev half's scenarios
go run ./cmd/dev db-check    # check grants, the audit hash chain and the constraints

go run ./cmd/dev tools       # once: add oapi-codegen to go.mod as a tool
go run ./cmd/dev gen         # generate internal/api/apigen from api/openapi.yaml
go mod tidy
go run ./cmd/dev check       # vet, lint and tests (two packages at a time; DEV_TEST_PARALLEL=N changes it)
go run ./cmd/dev golden      # the rules engine's golden cases: pass, fail or unchecked
```

Commit the generated code and `go.mod`/`go.sum`: CI fails if `go generate` or `go mod tidy` would change them.

`go run ./cmd/dev help` lists every task, and `go run ./cmd/dev reset` deletes all local data. On Windows, the tests run without the race detector unless a C compiler such as MinGW-w64 is installed; CI always runs them with it.

The tests that need the database, Temporal or SeaweedFS skip themselves unless `TEST_DATABASE_URL` (the migrated, seeded `claims` database as `claims_app`), `TEST_TEMPORAL_ADDRESS` and the four `TEST_S3_*` variables (`TEST_S3_ENDPOINT`, `TEST_S3_BUCKET`, `TEST_S3_ACCESS_KEY`, `TEST_S3_SECRET_KEY`) are set. When they aren't, `go run ./cmd/dev test` and `check` set them for the local stack, using the password, bucket and keys in `.env`, and print a note saying so. CI's Database job also sets `TEST_S3_REQUIRED`, which makes the upload tests fail rather than skip without their variables. They're left unset, with a note, when the stack isn't answering or when `dev app`'s relay or worker is running, since those would race the tests; `docker compose stop relay worker` clears that. To skip those tests on purpose, set either variable to an empty value.

The database tests leave their test claims behind, because `claims_app` can't delete claims; `go run ./cmd/dev reset` clears them. `dev app`'s relay and API ignore them meanwhile (`SKIP_TEST_CLAIMS`, [ADR 0026](docs/adr/0026-skip-test-claims-on-the-dev-stack.md)): no workflow starts for a claim created by a `test-` subject, and the review queue leaves it out unless it is filtered by that claim. `go run ./cmd/dev stop-test-workflows` counts the test claims' workflows still running from earlier, and `-yes` terminates them without deleting a row.

The stack tests that decide a claim (the review tests and `dev web-test`) write ledger entries, which are never deleted, so each run gives its claim a policy year of its own instead of spending a seeded one. They write it as `claims_owner` through `TEST_OWNER_DATABASE_URL`, which `dev test` and `check` fill from `CLAIMS_OWNER_PASSWORD` in `.env` like the other variables, and which CI's Database job sets.

### The demo: one claim through the page to review

[docs/demo.md](docs/demo.md) is the runbook. From a fresh clone, after the steps above and with a free-tier `GEMINI_API_KEY` in `.env`:

```powershell
go run ./cmd/dev app                                         # api, relay, worker and the page on http://localhost:5173
go run ./cmd/datagen render -only seeded-medical-09 -check   # the demo's synthetic packet, into out/packets/
go run ./cmd/datagen claim seeded-medical-09                 # the form's values and the files in order
go run ./cmd/dev token submitter                             # paste into the page's masked token field
# fill the form, pick the files, Upload and submit; the status reaches in_review
go run ./cmd/dev db-check                                    # the claim's audit chain, with the grants and constraints
```

`go run ./cmd/dev demo` drives the same steps with Playwright and writes a video to `out/demo/`; `go run ./cmd/dev demo -replay` rehearses it with no live model call. The worker runs live (about 25 requests of the free tier's 500 a day) and classifies lines with the agent loop by default, or the single call with `AGENT_MODE=single` (ADR 0020's addenda).

**The video** is a live run recorded on 20 December 2026 from the release candidate, in loop mode: `seeded-medical-09` from the page's form to `in_review` in 1 minute 48 seconds, 22 model calls, a proposed payable of ₹44,288.90 (the truth's figure) and no reason for review. The status line is in view until `in_review`, and the token shows only as dots. The file is in `out/demo/`, which git ignores, so it is attached to the repository's [Releases](https://github.com/SaiRanees/Claims-Adjudication-Agent/releases) page by the maintainer once published; this repository doesn't hold it.

### Calling the API

Every operation except `/healthz` needs a bearer token ([ADR 0008](docs/adr/0008-hs256-bearer-tokens.md)). `go run ./cmd/dev token` prints a 12-hour token signed with the secret in `.env`; give it a role and a subject for someone else, such as `go run ./cmd/dev token reviewer rev-1`.

```powershell
go run ./cmd/dev app
$token = go run ./cmd/dev token
$claim = @{
  memberId = "01930000-0000-7000-8000-000000000201"; admittedOn = "2026-10-01"; dischargedOn = "2026-10-05"
  hospitalName = "Synthetic City Hospital"; claimedAmountPaise = 12500000
} | ConvertTo-Json
Invoke-RestMethod -Method Post http://localhost:8080/v1/claims -ContentType application/json -Body $claim `
  -Headers @{ Authorization = "Bearer $token"; "Idempotency-Key" = "first-claim" }
```

Sending the same request again with the same key returns the same claim instead of creating a second one.

| What | Where |
| --- | --- |
| Postgres | `localhost:5432`, database `claims` |
| Temporal (gRPC) | `localhost:7233`, namespace `claims` |
| Temporal web UI | http://localhost:8233 |
| SeaweedFS S3 API | http://localhost:8333 |
| Grafana: traces, logs, metrics | http://localhost:3000 |
| OTLP (gRPC / HTTP) | `localhost:4317` / `localhost:4318` |
| API (`go run ./cmd/dev app`) | http://localhost:8080 |

Every port binds to 127.0.0.1 only.

## Operations dashboard

http://localhost:3000/d/claims-operations shows review tasks past their target, failed and stuck claim workflows, document requests past their due time, claims in review whose tasks are all decided, and claims by status. Four alerts watch all but the last, in Grafana only: nothing is sent anywhere ([ADR 0027](docs/adr/0027-dashboards-read-postgres-views.md)).

| Alert | Fires when |
| --- | --- |
| Review tasks past their target | A task is undecided and its claim was submitted more than 10 days ago |
| Failed or stuck claim workflows | A claim failed in the last 24 hours, or has not moved for more than 2 hours |
| Document requests past their due time | A claim is still awaiting documents 5 minutes after they were due |
| Claims in review with no task | A claim is in review, every one of its tasks is decided, and the last decision was more than 2 hours ago |

Test claims never show. The panels are empty until `dev migrate` has applied the views.

## Database roles

| Role | Used by | Allowed to |
| --- | --- | --- |
| `claims_owner` | migrations and the seed | own and change the schema |
| `claims_app` | `api`, `relay`, `worker` | only what migrations grant, down to the column; `audit_events` is insert and read only |
| `claims_dashboard` | Grafana | read the views in the `reporting` schema, and no table |

`scripts/db-check.sh` compares `claims_app`'s privileges on every table with the list in the script, so a new table or grant fails the check until the list is updated on purpose. It also proves the audit chain rejects gaps, forks and wrong links, and that no role, the owner included, can update or delete audit events. The script runs inside the Postgres container, so it needs no shell on your machine.

## What CI checks

- Go on Linux: generated code is current, `go.mod` is tidy, `go vet`, golangci-lint, `go test -race`
- Go on Windows: `go vet`, build, tests, and the dev tool
- Database: roles, migrations applied twice (the second run is a no-op), the seed loaded twice, `db-check`, then the Go tests that need the database, with `-race`
- The OpenAPI contract, with Redocly
- The web page: `dev web-check` installs from the lock file, generates the types from the contract and builds
- Extraction eval: the dev half replayed from committed cassettes with no key, which must reproduce the latest committed report and hold `evals/thresholds.yaml`
- End-to-end eval: the same for both agent modes, against the latest end-to-end report and `evals/thresholds-endtoend.yaml`
- The database check script (ShellCheck), the Dockerfile (Hadolint), the workflow (actionlint) and the Compose file
- An image build for each service

No job calls a model or needs a key. The release run, which does, is never run in CI.

## Layout

```text
cmd/            api, relay, worker, dev (the task runner), evalrunner (the evals) and datagen (synthetic packets)
internal/
  api/          HTTP handlers; apigen/ is generated from api/openapi.yaml
  rules/        the engine: pure, no I/O; money/ does paise arithmetic
  workflow/     Temporal workflows and activities
  claims/  documents/  audit/  policy/  review/
  agent/  llm/  extraction/  pipeline/  datagen/
  platform/     config, database, OpenTelemetry, Temporal client, auth
rulepacks/      the rule pack for the wording, and the wording's lists, each pinned by SHA-256
prompts/        the model jobs' system prompts, embedded
evals/          golden cases, extraction and end-to-end evals, adversarial and degraded sets, reports, thresholds, the release run
web/            the one-page web app (React, TypeScript, Vite), built in a pinned Node image
deploy/grafana/ the operations dashboard, data source and alerts
api/            the OpenAPI contract
db/             init (roles, in SQL), migrations (forward-only), seed (synthetic)
docs/plan/      the design (architecture.md, with "As built") and each week's plan
docs/adr/       architecture decision records
docs/demo.md    the demo's runbook
docs/index.html the walkthrough page, served by GitHub Pages from docs/
scripts/        db-check.sh, run inside the Postgres container
CLAUDE.md       project instructions that Claude Code reads at the start of every session
```

## Decisions

| ADR | Decision |
| --- | --- |
| [0001](docs/adr/0001-use-go.md) | Use Go for the services and tools |
| [0002](docs/adr/0002-temporal-for-claim-workflows.md) | Run each claim as a Temporal workflow |
| [0003](docs/adr/0003-outbox-for-every-workflow-message.md) | Send every workflow message through a transactional outbox |
| [0004](docs/adr/0004-only-ids-through-temporal.md) | Pass only IDs through Temporal |
| [0005](docs/adr/0005-pure-rules-engine-and-paise.md) | Make the rules engine a pure library, with money in paise |
| [0006](docs/adr/0006-synthetic-data-only.md) | Use synthetic data only |
| [0007](docs/adr/0007-go-task-runner.md) | Run development tasks with a Go program, not Make |
| [0008](docs/adr/0008-hs256-bearer-tokens.md) | Authenticate API callers with HS256 bearer tokens |
| [0009](docs/adr/0009-cap-before-co-payment.md) | Cap at the cover left before taking the co-payment |
| [0010](docs/adr/0010-cap-icu-charges-flag-icu-scaling.md) | Cap ICU charges without scaling them, and flag scaling by an ICU ratio |
| [0011](docs/adr/0011-cut-lines-held-to-both-caps-first.md) | Take a segment cap's cut from the lines held to both caps first |
| [0012](docs/adr/0012-road-ambulance-limit-before-treatment-limits.md) | Apply the road-ambulance limit before the treatment limits |
| [0013](docs/adr/0013-pdfium-reads-pdfcpu-writes-gopdf-draws.md) | Read PDFs with PDFium in WebAssembly, write them with pdfcpu, draw them with gopdf |
| [0014](docs/adr/0014-record-and-replay-model-calls.md) | Record and replay model calls, with committed cassettes |
| [0015](docs/adr/0015-model-copies-printed-values-code-converts.md) | Have the model copy printed values, and convert them in code |
| [0016](docs/adr/0016-gemini-free-tier-for-development.md) | Use Gemini's free tier as the development model provider |
| [0017](docs/adr/0017-extraction-activities-in-the-claim-workflow.md) | Run extraction as per-file and per-part activities that name content, never rows |
| [0018](docs/adr/0018-hand-checked-wording-lists.md) | Keep hand-checked transcriptions of the wording's lists beside the rule pack |
| [0019](docs/adr/0019-reference-data-for-facts-no-page-prints.md) | Take facts no page prints from reference data; leave condition judgments to the agent and a reviewer |
| [0020](docs/adr/0020-line-classifier-first-then-the-agent-loop.md) | Build the single-call line classifier first, then the agent loop on native function calling |
| [0021](docs/adr/0021-web-app-built-in-a-pinned-node-container.md) | Build and serve the web app from a pinned Node container |
| [0022](docs/adr/0022-review-routing-reasons-and-thresholds.md) | Route every claim to a person with a closed set of reason codes and one file of thresholds |
| [0023](docs/adr/0023-version-workflow-changes-with-the-patching-api.md) | Version every workflow change with the patching API, guarded by replay tests |
| [0024](docs/adr/0024-review-decisions-and-the-ledger.md) | A decision changes inputs and never totals; finalize writes an insert-only ledger under a lock |
| [0025](docs/adr/0025-asking-for-missing-documents.md) | Ask once for a missing gating document, then wait for a resubmission or a deadline |
| [0026](docs/adr/0026-skip-test-claims-on-the-dev-stack.md) | The dev stack's relay and review queue ignore test claims |
| [0027](docs/adr/0027-dashboards-read-postgres-views.md) | Dashboards and alerts read Postgres views, as a role that reads nothing else |
| [0028](docs/adr/0028-reading-a-page-with-no-text-layer-twice.md) | Read a page with no text layer twice, and ground it only by what the passes agree on |
| [0029](docs/adr/0029-the-release-run.md) | Send the test half to a model once, store every answer, and score nothing until none is missing |

New decisions start from [the template](docs/adr/0000-template.md).
