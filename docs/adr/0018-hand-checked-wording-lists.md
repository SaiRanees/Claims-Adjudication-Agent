# 0018. Keep hand-checked transcriptions of the wording's lists beside the rule pack, pinned once checked

- Status: Accepted
- Date: 2026-11-30

## Context

Three judgments the demo makes depend on lists printed in the Go Digit wording (UIN GODHLIP24179V022324):

- **Annexure A,** Lists I to V: items not payable, or folded into room, procedure or treatment costs. Architecture.md runs item matching in code as well as in the agent, because a model that marks a non-payable item payable overpays inside the limits. Where the code lookup marks a line not payable, the agent can't mark it payable.
- **Excl02's listed conditions,** with their 24- and 36-month waits. Matching a diagnosis to one is the model's call, and a reviewer confirms it before any denial.
- **C.I.6's modern treatments,** whose sub-limit a line can be tied to, and to which a road-ambulance line can be tied ([ADR 0012](0012-road-ambulance-limit-before-treatment-limits.md)).

Today the only transcription is a short table in `internal/datagen`, enough for the packets' listed lines, which week 3 called test data and left the full transcription to M3. The published rule pack can't change: its SHA-256 is pinned, and its rules name lists (`list-ii`), not items. The engine never needs the items' text. The lookups and the agent do.

The agent's line classifier (week 5) returns item IDs from these lists, and its request carries them. So the IDs and their text become part of recorded requests, and of stored adjudications, which have to replay.

## Decision

**One transcription file per wording version, beside its rule pack:** `rulepacks/arogya-sanjeevani/godigit-2024-lists.yaml`, embedded and parsed strictly by `rulepacks`, like the pack.

- Each entry has its list, its number within the list, its name exactly as printed, and the wording's page.
- IDs are `<list>/<number>`, such as `list-ii/27`, for Annexure A, and the same form for Excl02's groups and C.I.6. An ID never changes once published.
- The parser requires each list's numbers to run from 1 without a gap, so a skipped or doubled item fails.

**It is checked by hand, then pinned.** As with golden cases (CLAUDE.md, rule 8), the transcription isn't trusted because code wrote it.

- Sai checks every entry against the wording's PDF (SHA-256 `70ec4e51…a75b`).
- Until then the file is unpublished, and no recording may depend on it.
- After the check, its SHA-256 is pinned in `rulepacks_test.go`. A correction after that is a new version in a new file, as for the pack.

**One source.** The code lookups in `internal/policy` and the agent's enums read this file. A test holds the generator's short table to it, name and page, so test data can't drift from the transcription.

## Consequences

- The code-side lookup covers the whole of Annexure A, so the overpayment guard isn't limited to the items the packets happen to use.
- Classifier cassettes depend on the file's content. Sai's check has to finish before the classifier records, or a correction would re-record it, about 57 requests on the free tier.
- Someone has to read about 200 items against five pages of the wording. Mistakes are found in review, not by a test, which can only check the shape.
- A second wording, or a later version of this one, needs its own file and its own check.
- The clause table architecture.md describes (verbatim clause text, for `get_clause`) stays out of the demo. It can follow the same pattern later.

## Alternatives considered

- **Keep the generator's short table, and grow it as packets need.** Then the code lookup only knows items the synthetic data uses, which overstates its coverage and lets an unknown item through as payable.
- **Put the items in the rule pack.** The published pack's SHA-256 is pinned, so this would mean a new pack version for data the engine never reads.
- **Let the model match without a list.** It removes the code-side guard that architecture.md requires, and leaves nothing to check the agent's answer against.
- **Extract the lists from the wording's PDF automatically.** The text layer separates numbers from names in Lists III to V (week 3, session 3), so a parser would still need checking by hand, and the check is the cost that matters.
