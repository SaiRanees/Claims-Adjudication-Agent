# 0025. A claim missing a gating document is asked for it once, after grouping, and waits for a resubmission or a deadline

- Status: Accepted, 2026-12-06. Sai accepted week 7's "Decide first" items 7, 8 and 9 on 6 December, approved the transcribed list of claim documents (`rulepacks/arogya-sanjeevani/godigit-2024-documents.yaml`) with four mapping changes, and ruled on the KYC threshold. This ADR records them with the details the schema and the workflow need.
- Amended 2026-12-08, week 8, session 2: `checklist_v2` doesn't gate the ask (addendum below).
- Date: 2026-12-06

## Context

Until week 7 a packet that lacks a document goes the whole way through extraction, and then reaches a person with the reason `incomplete_packet` (ADR 0022). Architecture.md's order is different: after grouping, the claim is checked against what the wording requires and the submitter is asked for what is missing. The status chain already has `validating → awaiting_documents`, and architecture.md says "nothing closes or rejects it automatically".

The wording lists the documents a reimbursement claim is supported with in clause 28.2(b), items i to xiv, all on page 18, under a lead-in sentence and followed by three notes. The transcription is checked by hand and pinned (ADR 0018's method), and maps each item to the page types that show it, or marks it "not checkable by page type" (items x, xiii and xiv).

Two limits matter to the wait, and the wording is the source of neither as a *rule* of this system:

- A claim for hospitalisation, day care or pre-hospitalisation expenses is to be submitted within fifteen days of discharge, and one for post-hospitalisation expenses within fifteen days of completing the treatment (clause 28.2's table, page 17).
- The company settles or rejects a claim within 15 days from submission of claim (clause 16, page 15, and clause 28.d, page 18).

## Decision

### The gating list, and where the ask comes

The ask is made in `validating`, **after `GroupClaim` and before any extraction call**. It uses only what page types decide, so it needs no model call and no draft. It asks for the items of the transcribed list that are always required or decided by the claim's own amount:

| Item | Page types that show it | When |
| --- | --- | --- |
| i. claim form | `claim_form` | always |
| iv. original bills | `hospital_bill` or `pharmacy_bill` | always |
| v. payment receipts | `payment_receipt` | always |
| vi. discharge summary | `discharge_summary` | always |
| xii. KYC | `kyc` | when the claimed amount is over ₹1 lakh |

An item with two page types is shown by either, and when it is asked for, the request names the first (`hospital_bill`). OT notes (viii), the implant invoice (ix) and an investigation report (vii) need the extracted draft, so they keep routing with `incomplete_packet` as before. A claim is asked at most once.

### KYC: a proxy before extraction, the payable in the score

The wording asks for KYC "where claim liability is above Rs 1 Lakh". Before extraction there is no liability, so **the ask uses the claimed amount above ₹1 lakh as a conservative proxy: it can over-ask and never miss** (`seeded-long-pharmacy-07` is claimed at ₹1,00,024 and is asked). `checklist_v2`'s scoring uses the **computed payable** above ₹1 lakh, where the engine has computed one. A claim the engine can't compute has no payable, and is scored on the claimed amount, as the ask does. Both are recorded here so a reader of the report knows which measure each figure uses.

### The request

One row of `document_requests` per claim (a UNIQUE `claim_id`), insert-only: the claim, the requested page types (from the closed list), `wait_seconds`, the time of the ask and the due time. The `RequestDocuments` activity writes the row, a `documents.requested` audit event and the move to `awaiting_documents` **in one transaction** under the claim's lock. It returns the wait in seconds and the types, small values only (rule 4). The workflow sets a timer on that number, so replay is deterministic. A retried activity finds the row and returns the stored wait.

### The wait

`DOCUMENTS_WAIT` is read by the worker, as a whole number of seconds or a Go duration, and **defaults to 15 days**. That is a product choice that matches the wording's fifteen-day limit for submitting a claim (page 17), not a rule of the wording. A `Pipeline` with no wait is an error, not a default, so a test that forgets to set one fails instead of waiting 15 days. Tests and stack runs set seconds.

### Resubmission

While the claim is `awaiting_documents`, registering and completing files work as in `draft`. `submitClaim` then accepts the claim from its submitter (another submitter gets 404, as for any claim that is not theirs, and a caller who is not a submitter 403) under the claim's lock, with the same checks as the first submission (an accepted file, none still `uploaded`, at most 300 pages). It moves the claim `awaiting_documents → submitted`, with a `claim.submitted` event and the `submitted` signal; `submitted_at` keeps its first value.

The workflow moves the claim to `validating`, prepares and classifies the files that have no stored pages (stored calls are reused, so no model request is repeated), groups again, and goes on **without a second ask**. Grouping writes parts only for files that have none (`SaveParts`), and a file's stored parts are never rewritten. Anything still missing routes with `incomplete_packet`.

### The deadline

When the timer fires the workflow closes the wait in this order, because a file completed as the timer fires must not be lost:

1. It moves the claim `awaiting_documents → validating` under the claim's lock. That closes uploads: registering and completing refuse a claim in any other status.
2. It reads the signals still waiting and waits for the checks they started.
3. It prepares, classifies and groups every accepted file that has no parts: a file uploaded during the wait and never resubmitted is part of the packet.
4. It goes on to extraction.

A person sees the claim with `incomplete_packet`. Nothing is closed or rejected. A file still `uploaded` when the status moves is left out of the packet.

### When a claim's documents became complete

`claims.documents_complete_at`, beside `submitted_at`, is set once, to the time the gating list was first found satisfied: at the first look (nothing to ask), after a resubmission, or at the deadline when the files read then satisfy it. It stays empty when the deadline passes with a document missing. The wording's 15-day settlement counts "from submission of claim", and which of `submitted_at` and `documents_complete_at` that means is left to the settlement timer's own decision (not built).

### checklist_v2

The extraction report gains `checklist_v2` beside v1's `checklist`: every checkable item of the transcribed list that the truth requires, scored as v1 is (present or not, and a requirement the packet doesn't derive is a miss). The conditions come from the claim's context: a surgical case (viii), an implant billed (ix), the claim's bills charging for an investigation or diagnostic test, meaning a line the engine categorises as `diagnostics` (vii), and KYC by the measure above (xii). Before the line classifier runs, the code can derive the first two only, so the extraction eval's v2 derives no investigation requirement, as v1 derives none that needs classification; the end-to-end eval records, per claim and mode, what the ask would request (`asked`) and what `checklist_v2` would request with the classifier's categories and the computed payable (`asked_v2`), with the counts `asked_claims` and `asked_v2_claims`. On the dev half the ask would request something of 31 of 57 claims, and v2 of 51; neither gates anything. The extraction report's v2 is 440 of 487 items (90.3%) against v1's 271 of 277. v1's keys and pins don't change. **v2 doesn't gate the ask in week 7.** It gates only after its dev-half figures are known (week 8 at the earliest). Week 8 decided that it doesn't gate (addendum below).

### Versioning

Everything above sits behind `GetVersion("missing-documents")` (ADR 0023, rule 10). The 19 histories committed before this change keep replaying on the old path, which goes from `GroupClaim` straight to extraction. Two new histories, the resubmission and the deadline of `seeded-medical-09` with its claim form withheld, were exported by a run from a clean tree, so the replay test pins and replays 21.

## Consequences

- Of the 57 dev claims, 31 would be asked (22 golden packets, which print no claim form and no discharge summary, and nine seeded claims over ₹1 lakh with no KYC); the stack tests, `web-test` and M3's gate that use them set `DOCUMENTS_WAIT` in seconds, or stub the ask.
- The page shows a claim in `awaiting_documents` with the types and the due time, and lets its submitter add files and resubmit.
- `claim_drafts`, keyed by claim, is still written once, after the wait. No extraction request is spent on a packet that may be abandoned.

## Not decided here

- A second ask, and notifications by email or SMS.
- Whether `checklist_v2` gates the ask (decided on 8 December: it doesn't; see the addendum).
- Which of `submitted_at` and `documents_complete_at` the settlement timer counts from.

## Addendum, 2026-12-08: `checklist_v2` doesn't gate the ask

Sai accepted week 8's "Decide first" item 3 on 8 December. `checklist_v2` stays scored and gates nothing. The gating list is unchanged.

The dev-half figures can't support gating:

- **Its 440 of 487 is lowered by what isn't known when the ask is made.** All 47 misses are a requirement that the packet judges differently from the truth. No item's presence is wrong.

  | Item | Misses | Cause |
  | --- | --- | --- |
  | vii, investigation report | 39 | An investigation is billed, and saying so takes the line classifier, which runs after the ask. The packet lacks the report in 33 claims and has it in 6. |
  | viii, OT notes | 6 | Surgery isn't derived: six golden packets print no procedure on any page. |
  | xii, KYC | 2 | The claimed amount is over ₹1 lakh and the truth's payable isn't: `golden-07` claims ₹1,02,000 and pays ₹95,000, and `seeded-long-pharmacy-07` claims ₹1,00,024.20 and pays ₹94,660.74. |

- **The 51 of 57 measures what the generator prints.** v2 would ask 51 dev claims against the gating list's 31. What it would add is mostly items iii and xi, which only six dev packets print, and ii, which no golden packet prints. It says nothing about how often asking would be right.
- **Bank details are for paying a claim, not for adjudicating it.**

The alternative was to add ii, iii and xi to the gating list because the wording requires them. It wasn't taken: at least 51 of 57 claims would then wait.

The totals are from extraction report `2026-12-06-404d67b809bc` and end-to-end report `2026-12-08-88b8cc9ce793`. The split by item is from a replay of the committed dev-half cassettes at `2390634` by a throwaway test, which isn't committed.
