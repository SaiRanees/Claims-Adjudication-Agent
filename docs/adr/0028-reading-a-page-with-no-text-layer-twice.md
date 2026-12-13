# 0028. A page with no text layer is read twice, and what the passes agree on is the only grounding it gets

- Status: Accepted, 2026-12-13, with the findings of the full dev-half recording (below). Week 8's "Decide first" items 5, 6 and 7 were accepted on 8 December, with Sai's note on item 6: session 3's one live packet must show whether two passes of the same request can differ. This ADR is the detail those items call for. Sai decided on 13 December to keep the second pass after the first packet's three byte-identical pairs. **Sai decided again on 13 December, after the full dev half (the "Decision after the dev half" section below):** the second pass stays, `passes_disagree` is untested against a repeated misreading, and an independent second reading is future work.
- Date: 2026-12-13

## Context

A bill's or discharge summary's page with a text layer is grounded in its own text. The line's amount and unit price must be numbers printed on the page, and on the same text row as the line's description. A copied string must be in the page's text, a stay row's label and dates on one text line, and the instruction scan reads the text for phrases that talk to a model.

A page with no text layer, a scan or a photo, has none of that. The model is given the page as a PDF and reads it, and the checks that need text record `not_checked`. The claim routes with `page_without_text_layer` (ADR 0022), so a person sees it. But nothing says whether the model read the page right, and the review desk has no sign of which values are likelier to be wrong.

No packet in any set has such a page, so nothing about it has been measured. [ADR 0014](0014-record-and-replay-model-calls.md) already gives `llm.Request` a `Sample` index for a step that asks the same question more than once. It joins the request hash and is never sent to the model. No temperature is set on any request, so whether two requests that differ only in `Sample` can come back different is not known; it depends on the provider's sampling.

## Decision

### When a second pass is made

A request for a range of a bill, or for a discharge summary, that includes **at least one page with no text layer** is made twice: the request, then the same request with `Sample` 1. Every other request is made once, as today, so **no existing request hash changes**, and a test holds that for every committed dev-half request.

Nothing else is read twice: not page classification, not the line classifier, not the agent loop. Those read the page images or the draft, and nothing here says they need a second look.

### What the second pass repeats

The unit is the bill's own range (`BillInput.Ranges()`, up to four pages), however the first pass split it.

- The second pass repeats the bill's **final** first-pass extraction over the ranges that include a page with no text layer: the first extraction, or the totals re-extraction when it ran, with that re-extraction's note. It uses the same machinery: a `max_tokens` stop splits the range, and a schema failure gets one re-ask.
- It never starts a re-extraction of its own, and its totals are never checked against its lines. The bill's checks are the first pass's.
- A discharge summary is one request, with its one re-ask, repeated at `Sample` 1.
- The second pass's rows are stored like any request's, one `extractions` row for each request hash, and never counted as the rows that built a result.

### What a disagreement is

Values are compared as the code reads them, not as printed: `1,200.00` and `1200.00` are the same amount, and `3` and `3.0` the same quantity. A value neither pass can be parsed from is compared as text.

For a bill, per range:

- **The header's printed values:** bill number, date, patient, hospital, and any total (gross, discount, net) either pass prints.
- **Each line, paired by position** in page order, when both passes returned the same number of lines in the range: the page, the normalised description, the service date, the quantity, the unit price and the amount.
- **A different number of lines** in a range, which no pairing can resolve: every line of the range is a disagreement, and so is the bill.
- **A second pass that failed** (a schema failure after its re-ask, a stop other than the end, or a page that alone ran out of output tokens): the range is unconfirmed, and counts as a disagreement. A cassette miss or a rate limit is the client's, as always, and fails nothing.

For a discharge summary: every copied field, including each stay row's label and dates.

Item 6 of the plan listed an amount, quantity, unit price or date, or a line only one pass has. This adds the line's page and description, and the header's values, because a description is what the line classifier reads, a bill's discount is subtracted from the payable, and the dates are the engine's inputs. That is the conservative direction: it adds a flag and moves no money. Sai may take them out.

### What happens on a disagreement

The first pass's values are kept. Nothing is averaged, nothing is chosen between the passes, and the second pass moves no money.

- A line that disagrees is flagged `passes_disagree`.
- The draft is flagged `passes_disagree` too, once, when anything in the bill or the summary disagrees.
- Routing maps the flag to a reason of the same name, a new member of ADR 0022's closed set (the amendment is in that ADR).

Agreement flags nothing. Every claim with a page of no text layer still routes with `page_without_text_layer`.

### What agreement does and doesn't prove

**It proves that the model, asked twice, read the same thing. It doesn't prove the reading is right.** Two passes are one model, one prompt and one picture, not two readers. A misreading the model makes the same way twice passes, and the report counts those: the wrong values both passes agreed on, per value, so the weakness is a figure and not a footnote.

What a scan can still be held to, by the code, is what needs no text:

- each line's quantity times unit price is its amount;
- the lines add up to the bill's gross total, and the gross less the discount is the net;
- each range that prints totals prints the same ones.

Those checks stay as they are, and they catch a misreading that breaks the arithmetic. Grounding in the page's text (the amount on the page, on the line's row, a copied string in the page) stays `not_checked`.

**The instruction scan stays blind on a scan.** `ScanInstructionLike` reads text, and there is none. The only guard is the model's own `instruction_like_text`, which a planted instruction can talk past. Even with a text layer, week 7's adversarial set had the code's scan catch 2 of its 8 instruction plants (week 8's plan, item 9). Every claim with a scanned page goes to a person, which is the safeguard here, and this ADR doesn't claim another.

### Whether two passes can differ

No temperature is set, so a second pass may come back identical to the first every time. Session 3's one live packet, with a scanned page in each of a bill and a discharge summary, shows whether it does.

- If the passes **differ** on that packet, `passes_disagree` has something to catch, and the report counts it.
- If they **never differ**, this ADR says so, in the section below, and `passes_disagree` is **reported as untested, not as a safeguard**: the second pass then costs requests and checks nothing, and nobody should read the absence of a flag as agreement of two independent readings.

*What the first live packet showed (13 December, `seeded-medical-09`, a blurred scan, recorded by `dev record-degraded seeded-medical-09`):* both of its bill ranges and its discharge summary were read twice, and in all three pairs the two raw answers were **byte-identical**, so nothing differed and `passes_disagree` was never raised. 25 requests were made (15 page classifications, 4 line-item, 2 claim-facts, 1 line classifier and 3 loop turns); the largest input was 8,728 tokens (a loop turn) and an image page cost 1,208, so the 15-requests-a-minute limit bound the run (a 429 stopped the first of three runs; one second-pass bill request also went unanswered in the second and was recorded in the third), never the token limit. Every answer fit its schema. One packet and three pairs show that two passes can agree byte for byte, not that they always do; whether the second pass stays is Sai's decision.

*What the full dev half showed (13 December, 25 packets in both modes, 381 cassettes in all, the first packet's and four runs', none recorded by hand; report `2026-12-13-4960ff80bff2`, the degraded section):*

- **The passes are not always identical.** 56 ranges were read twice (bills and summaries). Their raw answers were byte-identical in 52 and different in 4. As the code reads values, 55 ranges agreed and 1 differed (a gross and a net total on one bill of `seeded-cataract-day-care-03`, whose lines were all right and whose payable is exact); none was unconfirmed. So the second pass can differ, and `passes_disagree` was raised once, on that claim in both modes. It also routed on `page_without_text_layer`, as every claim here does.
- **Whether it catches a repeated misreading is not measured.** The first pass read every one of the 189 pages' types right and all 318 lines of the 25 packets' bills, with every amount exact, so **there was no wrong value for either pass to agree on** (0 of 318). The set shows that two passes of one request can differ in bytes and in a total; it doesn't show what happens when the model misreads a line twice. That the second pass catches nothing the first got wrong is a fact about this set, not a property of the check, and the weakness the section above names, one model with one prompt and one picture, is untested here, not removed. The second pass remains a check on whether the model reads the same thing twice, not on whether it is right; an independent second reading (a re-rendered page, or one page a request) stays future work.
- **Claims.** Payable exact: single call 22 of 25 (the same scenarios drawn clean: 23 of 25), agent loop 23 of 25 (clean 23 of 25). Computed: 23 of 25 in both modes and clean. Strict silent errors: 0 in both modes (clean 0). The one claim the single call got wrong, `seeded-icu-step-down-09`, was computed and routed (`line_flagged`, `lookup_disagreement`, `low_confidence`, `ungrounded`, and the rest): a line classified differently from the clean packet's, from lines the extraction read exactly. The two claims not computed, `golden-15-no-room-charge` and `golden-32-package-cataract`, are not computed on the clean packets either.
- **Cost.** The 25 packets are 381 requests, recorded inside one quota day; the per-minute limit, never the token limit, was the binding one (one run stopped on a 429 and the next replayed what existed). Every existing key in the end-to-end report equals the 8 December report's; the degraded keys were new and reported only. They are held from week 8's session 4: `evals/thresholds-endtoend.yaml` pins the set's packets, pages and denominators, floors its scores and each mode's degraded computed and payable counts, and caps its wrong amounts, silent errors and misses, each at the value this report has.

### Decision after the dev half

*Sai, 13 December 2026, on the findings above:*

- **The second pass stays.** It is kept on every request that includes a page with no text layer, as above.
- **`passes_disagree` is untested against a repeated misreading.** The dev half had no wrong value (0 of 318 amounts), so it never had to catch one. Until a set has wrong values for two passes to agree on, the flag is a check that the model reads the same thing twice, and no one should read an absence of it as a second independent reading. The report, the README and every figure that quotes it say "untested", not "safeguard".
- **An independent second reading is future work:** a re-rendered page, or one page a request. It isn't built in week 8, and the degraded test half isn't run (item 5), so nothing in the freeze measures it either.

### The degraded set

[Week 8's plan](../plan/week-8.md) measures this on a set of its own, `evals/extraction/degraded/`, as the adversarial set is: 25 dev and 25 test packets, each a degraded rendering of a scenario from the same half, chosen by a rule written before any result. The truth is the scenario's. Only the dev half is recorded and scored in week 8, and nothing is tuned on it. The degradations are made by our own Go code from PDFium's rendering, in integer arithmetic only, so the bytes are the same on Linux and Windows: rotation, skew, blur, noise and low contrast, written as image-only PDFs, and a few as JPEG photos so the photo path is measured too. No existing packet's hash moves.

## Consequences

- A scanned bill or summary costs twice the requests. At the dev half's averages, the plan's budget for the 25 packets in both modes is about 405 requests (one quota day) and at worst about 970 (two days).
- No migration. A second request is another `extractions` row, as a re-ask is, and the claim's workflow is unchanged: the second pass is inside `ExtractBill` and `ExtractFacts`, so the 21 recorded histories replay.
- A new `Attempt` field, `sample`, records which request was the second pass. It is omitted when it is 0, so every stored attempt keeps its bytes.
- The draft's flag set grows by one (`passes_disagree`), which `extraction.DraftFlags` lists and routing's table maps, so a test fails if either is forgotten.
- The strict silent-error count is this set's measure. Every scanned claim routes with `page_without_text_layer`, so the two looser counts are 0 by construction, and the report says so. `page_without_text_layer` stays out of the reasons `causes.go` relates to a line's values, or the strict count would be 0 by construction too. `passes_disagree` is among them.
- A person reading the desk sees a value kept from the first pass, and the line flagged where the passes differ. The second pass's value is in the stored extraction, not on the line.

## Alternatives considered

- **A second pass that differs in what it sees:** a re-rendered page, or one page a request. It is more independent, and also a second input path to build and get right. It stays a possible later step.
- **A different model for the second pass.** [ADR 0016](0016-gemini-free-tier-for-development.md) puts every job on one model, on a free tier whose quota is one count for everything.
- **A temperature above zero, set explicitly.** It would change every request's hash and re-record the whole dev half to change a setting no scan needs.
- **Reading every page twice.** A page with a text layer has its own text to be held to, and doubling the requests would move every cassette's name.
- **Taking the second pass's value on a disagreement,** or the one that matches the bill's totals. That is a model choosing a figure. A person decides.

## Not decided here

- Whether the degraded test half is ever run. Week 8 doesn't (item 5).
- Whether a page with no text layer should stop routing on that reason alone, once a few releases have shown what the passes catch. It routes today, and nothing here changes it.
