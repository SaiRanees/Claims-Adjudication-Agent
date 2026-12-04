# 0024. A reviewer's decision changes inputs and never totals, and finalize writes an insert-only ledger under the policy year's lock

- Status: Accepted, 2026-12-04. Sai accepted week 6's "Decide first" items 9 (what a decision does) and 10 (the ledger, and finalize) on 3 December. This ADR records them, with the details the contract and the schema need.
- Date: 2026-12-04

## Context

Since week 5, every claim ends its workflow at `in_review` with an open review task (ADR 0022). The engine computes the payable from the draft and the classification. Nobody can act on the task yet: `listReviewTasks`, `claimReviewTask` and `decideReviewTask` answer 501, and nothing records what a claim has spent from its policy year.

Architecture.md's data model keeps a balance row per policy year, locked and updated on every payment. Two things in this project argue against an updated money row:

- `claims_app` has no `UPDATE` on any money column, and every table that holds an amount is insert-only (migration 000004). An updated balance would be the first exception.
- The balance has to be checked again at the moment of payment, because another claim on the same policy year may have been paid while this one waited for a person.

Rule 6 of CLAUDE.md holds throughout: models never produce amounts, and a denial always goes to a person.

## Decision

### The lease

A reviewer takes a task with `claimReviewTask` for **30 minutes**. Taking it again while holding it renews the lease. The task is then `leased`, with the reviewer as `assignee` and `lease_expires_at` set.

- Another reviewer gets `409 task_leased` while the lease runs.
- An expired lease frees the task: the next reviewer to take it gets it. Nothing sweeps expired leases; the time is compared when the task is taken or decided.
- A decided task can't be taken (`409 task_decided`).
- Nobody reviews a claim they created: a reviewer whose subject is the claim's submitter gets `403 own_claim`.
- Only a reviewer leases and decides. An admin can list the queue but neither lease nor decide. A submitter can do none of the three.

### The decision

`decideReviewTask` takes an outcome, reason codes from a closed list, the claim's version, the changes, and a note. The caller must hold an unexpired lease on the task.

| Outcome | Changes | Reason codes |
| --- | --- | --- |
| `approve` | None | `verified`, `denial_confirmed` |
| `correct` | A misread input: `amountPaise`, `quantity`, `unitPricePaise`, `serviceDate` (each on a line) | `misread_amount`, `misread_quantity`, `misread_unit_price`, `misread_date` |
| `override` | A judgment: `category`, `itemList`, `treatment`, `eye` (on a line); `preExisting`, `listedGroup`, `accident` (claim-level). An override may also carry corrections | Any of `correct`'s, and `wrong_category`, `wrong_item_list`, `wrong_treatment`, `wrong_eye`, `wrong_condition` |

- **`approve` accepts the adjudication version the task shows.** On a ₹0 proposal with `proposed_denial`, that approval is the person's denial. A task with no adjudication (the engine couldn't run) can't be approved (`409 nothing_to_approve`): a person corrects or overrides the input that stopped it.
- **The claim's version is checked.** The request carries `claimVersion`, the version `getClaim` showed. A claim that has moved since is `409 stale_version`. Recompute and finalize both update the claim's row, so its version moves with every new adjudication.
- **Each change is checked against the closed list and the stored draft.** A field outside the list is refused by the contract's `InputField` enum before the handler runs (`400 validation_failed`). These are `422`, with a pointer to the offending change or reason code:
  - a field the outcome doesn't allow, or a reason code outside the outcome's list;
  - a line the claim doesn't have;
  - a line-level field without a line, or a claim-level field with one;
  - a value in the wrong format.

  Values are strings in the field's own format:
  - paise and quantities as integers;
  - a date as `YYYY-MM-DD`;
  - an enum as its value;
  - `true` or `false`;
  - the empty string for "none" (no item list, no treatment, no eye, no listed group).
- **A change never overwrites what the model said.** `input_changes` stores the field, the line and the new value. The draft and the classification are never changed, so the model's value is always there to read beside the change. Each row also copies it as `model_value`: a misread input as the extraction read it, and a line's judgment as version 1 ran it (the classifier's answer with the code-side rules). The claim-level judgments' `model_value` is left empty: no stored row holds the condition as the engine ran it, and the classification beside the change does.
- **Rules 3 and 4 hold.** These commit in one transaction under the claim's lock:
  - the decision and its changes;
  - the task's move to `decided`;
  - the audit event `review.decided`;
  - a `reviewDecided` outbox row, which carries the decision's ID only.

### Recompute

On `correct` or `override`, the workflow runs `RecomputeClaim` with the decision's ID. It makes no model call:

1. It makes the engine's facts from the stored draft and classification (`agent.Facts`, as `AdjudicateClaim` does).
2. It applies **every change of every decision on the claim, in the order they were decided**. A later change to the same input wins.
3. It runs the engine and routing on the result.

- The new adjudication is version N + 1, or version 1 if the engine couldn't run before. Its lines record what the engine ran on, so an overridden category shows as the person's.
- A new task opens for the new version. The claim stays `in_review`, and the workflow waits again, so **a person approves the payable they actually see**. Nobody types a total.
- Routing runs on the same draft and classification as before, so a reason a model's answer raised stays on the new task. The engine's own reasons follow the new facts.
- Recompute is idempotent. The task it opens records the decision that caused it (`review_tasks.decision_id`, unique), and a retry finds that task and returns it.

### What a workflow waits for

`ClaimWorkflow` waits for a decision under the change ID `review-decision` (ADR 0023). The marker sits before `AdjudicateClaim`, which is told whether its workflow will wait. A task whose workflow waits is inserted with `review_tasks.awaits_decision` set, and the column is never updated.

Every claim that reached `in_review` before this change ended its workflow there:

- a signal to it would wake nothing;
- the relay would retry that signal every 5 minutes, for ever;
- the API never calls Temporal (rule 3), so it can't check.

`decideReviewTask` therefore answers `409 no_waiting_workflow` for a task without `awaits_decision`. Those claims are dev and test data, and `dev reset` clears them.

### The ledger

`ledger_entries` is insert-only: `claims_app` gets `SELECT` and `INSERT`, never `UPDATE` or `DELETE`. Each row is one amount, in paise and above zero, of one kind:

| Kind | What it holds | Balance it counts against |
| --- | --- | --- |
| `paid` | The payable: the sum insured and cumulative bonus the claim consumes (`rules.Ledger.Paid`; Definition 10, the co-payment doesn't reduce the sum insured) | The policy year |
| `cataract_left`, `cataract_right` | What the claim's cataract lines were admitted at, per eye, before the co-payment | The policy year and the member |
| `modern_treatment` | What the claim's C.I.6 lines were admitted at, before the co-payment | The policy year and the member |

The engine caps a claim at the sum insured and the bonus together (ADR 0009), so the two aren't split: one `paid` figure is what the engine reads back as `Cover.PaidThisYear`.

- **A balance is a sum.** `claims.Store.Cover` reads `PaidThisYear` as the policy year's `paid` entries. It reads `CataractUsed` and `ModernTreatmentUsed` as the member's entries in that year. The sum insured lives on the policy year (`policy_periods`), so on a floater the members share the year's `paid`, as the wording intends.
- **A finalized claim writes its entries once.** A unique index allows one entry of each kind per claim. A kind with nothing used writes no row, so a ₹0 approval writes no entry but is still `decided`.
- **Earlier use from before the system is an `opening` entry.** It names the policy year and the member, but no claim or adjudication, and a CHECK ties the missing claim to the `opening` source. Only the seed writes one. `golden-07`'s earlier use this year is seeded that way, so it no longer has to be skipped.

### Finalize

On `approve`, the workflow runs `FinalizeClaim` with the decision's ID. In one transaction:

1. It locks the claim, then takes a transaction-scoped advisory lock keyed on the policy year (`pg_advisory_xact_lock`, as `idempotency_keys` does). Two claims on one policy year finalize one after the other; claims on different years don't wait for each other.
2. It reads the cover **inside that transaction, after the lock**, so it sees every entry committed before it.
3. It reruns the engine against that cover, on the approved version's inputs: the stored draft and classification, and every change up to and including the approved decision.
4. **If the rerun's payable, each line's payable and each adjustment equal the approved version's,** the ledger effects are the same too, and it does three things:
   - writes the entries;
   - moves the claim to `decided`, with `decided_at`;
   - appends `ledger.written`, `claim.decided` and `claim.status_changed`.
5. **If they changed,** because another claim spent the cover in between, it writes version N + 1 with a new task. That version is routed with **`balance_changed`** (ADR 0022, amended) beside its other reasons, and the workflow waits again. **A different amount is never paid without a person.**

Finalize is idempotent. A claim already `decided` returns as it is. A `balance_changed` version is found by the decision that caused it, as recompute's is.

## Consequences

- A reviewer's whole job happens on inputs. Every total on a decided claim was computed by the engine on inputs a person approved, and the model's own values stay beside each change.
- A claim with N corrections has N + 1 adjudication versions and N + 1 tasks. The audit chain shows each decision, recompute and finalize.
- Money never sits in an updated row. A balance is a sum over insert-only entries, and the only lock is an advisory one, so `claims_app` still has no `UPDATE` on an amount.
- This departs from architecture.md's locked balance row, and architecture.md's data-model row points here.
- A claim that reached `in_review` before this change can't be decided. It has no workflow waiting, and the API says so.
- The engine runs inside finalize's transaction, holding the policy year's lock while it runs. The engine is pure and takes milliseconds, so the lock is short.

## Alternatives considered

- **Architecture.md's balance row, locked and updated.** It needs `UPDATE` on a money column, and each write loses the row's history. The sum over entries gives the same balance, and each entry names the claim and version that spent it.
- **Letting a reviewer edit the total.** That would put a person's arithmetic where the engine's goes. Rule 6 keeps every amount the engine's.
- **Signalling every `in_review` claim, old ones included.** A finished workflow can't take a signal, and the relay would retry it for ever. Restarting old claims' workflows would need the API to call Temporal, which rule 3 forbids.
- **Recompute applying only the latest decision's changes.** A second override would then undo the first. Applying every decision in order keeps each person's change until a later one replaces it.
