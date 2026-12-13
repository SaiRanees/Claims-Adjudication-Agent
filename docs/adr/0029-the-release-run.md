# 0029. The release run: the test half is sent to a model once, every answer is stored, and nothing is scored until nothing is missing

- Status: Accepted, 2026-12-13 (week 8, session 4). Week 8's "Decide first" items 10 and 11 were accepted on 8 December, with Sai's note on item 10 that the rule 9 sentence is approved word for word. Item 13 stands: **the go-ahead to send the test half is Sai's, in writing, in session 5's pull request.** Nothing in this ADR or its code sends a test-half packet to a model.
- Date: 2026-12-13
- Amends [ADR 0014](0014-record-and-replay-model-calls.md) (`live` writes nothing) for this one run, and the code's rule that no cassette is written or read for the test half.

## Context

The dev half has been used to build, tune and gate everything. The test half (49 packets of the 100, plus the adversarial set's 15) has never gone to a model, so its figures are the only honest ones. They can be had once: a second look at the same packets after any change would no longer be a test.

Three things make a single honest run hard:

- The free tier's daily limit (500 requests for the classifier, 20 for the larger model) is less than the run needs, so it takes several days. In `live` mode nothing is kept, so a day's limit would throw away every answer and force the same requests to be asked again.
- A result seen midway invites a change before the rest is asked.
- "Frozen" means nothing without a check that fails, and what a crash allows has to be written before the run, not decided during it.

## Decision

### One command, live only

`go run ./cmd/evalrunner endtoend --release` is the one way to send the test half. `evalrunner extraction --release` is removed, so there is no other. One run covers, from one set of drafts: extraction, the single call, the loop, the engine and routing, and the adversarial set's test half. It runs the worker's models only (the `compare:` variant the dev half also reads is cleared, as the adversarial set clears it).

Its code is `runCore`, the same function the dev replay (`Run`) runs, so the release path and the dev path can't drift apart. The differences are that a release run asks a provider instead of a cassette store, and that it has no fixtures section, no degraded section and no compare variant, because those are dev-half comparisons.

### The store

Each answer goes to `evals/release/cassettes/<job>/<hash>.json`, in the cassette format of ADR 0014, **as it arrives and before it is used**. A request with a stored answer is never asked again.

- A schema failure, a refusal and a `max_tokens` stop are answers and are stored.
- A 429, a 5xx and a timeout are not. The request stays missing, the run is incomplete, and the next run asks for it alone.
- The day's limit (`llm.ErrDailyLimit`), a 429 and the spending cap stop the run with their error. What was answered stays stored.
- Unlike `live` today, the run starts when the day can't cover the whole of it, and stops at the limit. A resume replays what is stored and asks only for the rest.
- One answer is kept for each request hash. Two claims whose requests are identical share the answer (the loop's first turn is identical for every claim), so the store holds each answer once and the run is asked it once.

### The manifest

`evals/release/manifest.json` is written when the run first starts. It holds the release commit and its tree, the generator's version, and the SHA-256 of:

- every prompt `models.yaml` selects (so the rejected v2 prompt files, which no job uses, aren't in it);
- `models.yaml`, `internal/review/routing.yaml`, both `split.csv` files;
- the tools (`internal/agent/tools.go`, `looptools.go`) and every schema in `internal/extraction/schemas`;
- every rule pack and both transcribed lists under `rulepacks/`.

A resume, a replay and `--check` do the same four things:

1. They refuse a commit that isn't the release commit, an amendment's commit, or a descendant of one that changes **only** `evals/release/`, `evals/reports/release/`, `docs/` and the repository root's own `*.md` files. A change to a nested markdown file on the claim's path is not a document change.
2. They compare every frozen file's hash with the manifest's.
3. They rebuild every stored answer's request: the replay rebuilds each request from the code and the packet, and a complete run that leaves a stored answer unused fails with `ErrUnusedAnswers`, since that answer was stored for a request the code no longer builds.
4. They refuse a different generator version.

### The tree

Before the first run the tree must be clean. After it, the only uncommitted files allowed are under `evals/release/` (each day's answers, committed at the end of the day). Anything else is `ErrReleaseDirty`.

### Fixes after the run has started (item 11)

- A bug that **stops** the run may be fixed only if every stored answer still answers a request the run builds, and no dev-half figure moves. `endtoend --release --amend "<why>" --approved-in "<where>"` records `HEAD` and a full snapshot of the frozen files as an amendment in the manifest, and a resume is then held to that commit and those hashes. The amendment needs Sai's written approval, named in `--approved-in`, and the report lists it.
- A bug that doesn't stop the run is not fixed. The report states it, with its effect.
- Anything else (a fix that would change a request, a model withdrawn or renamed, a changed quota) stops the run, and Sai decides. A partial run is never scored.

### No score until the run is complete, and one report

The run returns no figures until no request is missing and every claim has a draft. An incomplete run prints what is missing and how many requests are stored, and nothing else. The report is written once, to `evals/reports/release/` (JSON and Markdown, named by date and commit), outside what CI's dev `--check` and both threshold writers read. **No threshold is ever made from it.** The run refuses to start once a release report exists, and `--check` replays the store and compares the committed report.

The report answers architecture.md's targets: payable exact against 95%, deductions citing a clause the rule pack has against 100% (a new measure, `clause_refs`, added to the dev report by a run beside the fix to every existing key), silent errors on all three counts and categories against 92%. It states **latency and cost as "not measured"** (the free tier's rate limits set the time, and its price is $0) and gives tokens per claim in their place. Each test figure has its dev figure beside it.

### `--estimate`

`endtoend --release --estimate` renders the test packets and prints the requests the run needs (those it can count exactly, and a projection for the loop's turns), the day's count, the days it takes at the quota, and the manifest it would write. It makes no model call and reads no key.

### Protection

CLAUDE.md's rule 9 gets Sai's sentence, word for word: "The files under evals/release/ and evals/reports/release/ change only by a run of `endtoend --release`; never by hand, never deleted, and a release report is never written twice." `evalrunner orphans` refuses a root inside `evals/release/`, so no answer of the run is ever listed for deletion.

### The verdict moves the default (item 12)

The written rule of ADR 0020's addendum is applied to the test half's figures. If it names the other mode, `compose.yaml`, `.env.example` and an addendum to ADR 0020 follow it, noting that the chosen mode's figure is then slightly flattering, since this half chose it. Both modes are frozen and both are reported, so nothing else changes.

## What the proofs show (all at 0 calls, no test-half packet rendered)

The proofs run the release path over the **dev** half, answered by a provider that reads the committed cassettes, into a scratch folder:

- **It reproduces the dev figures.** The claims, both modes, the shared extraction, the misses and the verdict equal the dev replay's, over 782 requests, each asked once and stored once. The adversarial set's dev half, through the same code, scores exactly what its dev replay does.
- **A made daily limit, then a resume, asks only for what is missing.** With a limit smaller than the run, every day stops with `ErrDailyLimit`, returns no figures, and stores more answers; the last day completes. In all, no request is asked twice, the number asked equals the number stored, and the figures equal those of a run that never stopped.
- **A 503 is not an answer.** The run is incomplete and says what is missing, and the next run asks for that request alone.
- **A second complete run is refused.** An existing release report gives `ErrReleaseDone` before a key is read or the tree is looked at.
- **The manifest holds.** A changed frozen file, a commit that isn't a descendant, and a descendant that changes a prompt, the engine or a nested markdown file are refused; a descendant that adds answers and documents is allowed; an amendment moves the base and its hashes.
- **An answer no request uses stops a complete run.**
- **Replay needs no provider,** and a replay from an empty store is incomplete, not a score.

## Consequences

- Session 5 is one command, run day after day and committed each day, until the report is written. Before the first call, session 5's pull request carries `--estimate`'s output and the manifest, and Sai's written go-ahead.
- The release commit is the commit the run first starts on. A squash merge gives `main` a new commit with the same tree; the manifest records the tree as well as the commit, and session 5 starts from the merged commit, so the manifest names a commit that exists on `main`.
- Hydrogen's comparison, the fixtures and the degraded set are dev-half instruments and aren't in the release report.
- The identical first loop request shares one stored answer across claims. In the dev half's committed cassettes the same request was recorded separately for the dev packets and for the adversarial packets, with different answers; a release store holds one, as any cassette store does, and the proofs answer each half from its own directory for that reason.
- A model withdrawn or renamed halfway stops the run, and Sai decides. This is deliberate: nothing about the stored half could then be compared.
- The free tier's limits can change between days. The run reads the quota from `models.yaml`; a changed quota is a manifest difference and stops the run.
