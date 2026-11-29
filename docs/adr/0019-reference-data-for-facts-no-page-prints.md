# 0019. Take facts no page prints from reference data, and leave condition judgments to the agent and a reviewer

- Status: Proposed
- Date: 2026-11-29

## Context

The engine's input (`rules.Facts` and `rules.Cover`) is broader than what a claim packet prints. Checked against the 100 scenario specs and the generator on 29 November 2026:

- **Differential billing** (C.I.1 Note 3, whether the hospital bills by room category) is printed nowhere. Eighty-eight specs say yes, 11 say no and 1 says unknown, and that one answer decides whether proportionate deduction applies at all.
- **Cover** (sum insured by tranche, continuous-cover dates, cumulative bonus, use by earlier claims this year) is policy data. Architecture.md says it comes from seeded policy tables, never an uploaded schedule. Those tables (`policies`, `policy_periods`, `members`) hold one continuous-cover date per member and a cumulative bonus, but no use from earlier claims. Sixteen specs have a bonus, which the tables hold; five golden specs have earlier use and one has two tranches, which they don't.
- **Pre-existing disease and listed conditions** are judgments. The discharge summary prints a diagnosis and a history ("Known diabetic for nine years"), never "pre-existing" or a listed group. Twenty-two of the 51 dev packets have no discharge summary at all.

The hospital's registration number is printed on every hospital page (`Regd. No. SYN-HR-0038`).

## Decision

**Differential billing comes from a hospital register.** Migration 000003 adds `hospitals` (registration number, name, differential billing), which the app role can only read and the seed fills from the scenarios. The facts job copies the printed registration number. A hospital that isn't found, or a packet that prints no registration, is `unknown`, and the engine's existing flag for it sends the claim to review.

**Cover comes from the policy tables.**

- The seed generator writes the policy, period and member for each scenario whose cover the tables can hold, and lists the rest as skipped, with the reason.
- The engine's `PaidThisYear` and sub-limit use are zero until the ledger (`policy_balances`) arrives with finalizing.
- The end-to-end eval runs in process and takes each packet's cover and register entry from its truth, as reference data. It never treats them as something extraction produced.

**Condition judgments belong to the agent, and always to a reviewer.**

- The facts job copies the diagnosis, procedure and history as printed ([ADR 0015](0015-model-copies-printed-values-code-converts.md)).
- The line classifier, and later the loop, proposes the listed condition and the pre-existing judgment with a confidence, and a code lookup matches the diagnosis against the transcribed Excl02 list ([ADR 0018](0018-hand-checked-wording-lists.md)).
- Either proposal is a routing reason on its own, so a person confirms it, whether or not it would deny the claim.

**Scoring follows what is printed.** Extraction is scored only against values a packet prints, and a truth fact no page shows is counted as "not printed". A packet missing a required document goes to review through the checklist. That reason doesn't excuse its payable: the end-to-end eval reports payable exact match on every packet, and counts silent errors a second time ignoring the incomplete-packet reason.

## Consequences

- No fact that decides money is invented by a model, or guessed from the absence of text.
- The register and the policy tables are now inputs the demo depends on. A wrong seed row moves a payable without any model being involved, so the seed is generated from the specs and safe to re-run.
- Scenarios with earlier use or two tranches can't run through the workflow until the ledger exists. They still run in the in-process end-to-end eval.
- More claims carry a reason: every claim with a condition proposal, and every claim from an unregistered hospital. That's intended while auto-finalizing is off.

## Alternatives considered

- **Print differential billing and the cover on the packets.** It changes the generator's existing templates, which moves every packet's bytes and misses all 433 committed cassettes. And an insurer doesn't take the cover from documents the claimant sends.
- **Default differential billing to yes.** It's the common case in the specs, but wrong for 11 of them, and silently.
- **Ask the facts job for "pre-existing: yes or no".** It's a judgment dressed as a copy. It would tie the facts cassettes to the list, and the answer for a packet with no history would be a guess.
- **A ledger table now.** It's the right end state, but it belongs with finalizing, which is postponed.
