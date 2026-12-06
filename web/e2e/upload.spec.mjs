// One seeded packet through the page (week 5, session 4): fill the form from what
// `datagen claim -json` prints, pick the packet's files in order, upload and submit, then watch
// the claim to in_review and check the page shows what the API holds: the reasons, every
// adjudicated line, the adjustments and the totals. Then (week 6, session 7) a reviewer takes
// it from the review desk: the queue, the claim with its flagged lines first and its audit
// trail, an override of the implant line's category, version 2 and its approval, to decided.
// Run by `go run ./cmd/dev web-test`, which writes claim.json beside the rendered packet and
// serves the model queue from the committed cassettes, so no live model call is made.
import { test, expect } from "@playwright/test";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";

const dir = process.env.PACKET_DIR;
const token = process.env.TOKEN;
const reviewerToken = process.env.REVIEWER_TOKEN;

// The reviewer's test takes the claim the first one submits.
test.describe.configure({ mode: "serial" });

// The page's own formatting of paise, written again here so the test doesn't trust it.
function rupees(paise) {
  const d = String(paise).padStart(3, "0");
  const r = d.slice(0, -2);
  const head = r.slice(0, -3);
  return `₹${head ? `${head.replace(/\B(?=(\d{2})+$)/g, ",")},${r.slice(-3)}` : r}.${d.slice(-2)}`;
}

test("a seeded packet goes from the page's form to in_review, with its reasons and adjudication", async ({ page, request }) => {
  test.setTimeout(25 * 60_000);
  expect(dir, "PACKET_DIR").toBeTruthy();
  expect(token, "TOKEN").toBeTruthy();
  const claim = JSON.parse(readFileSync(path.join(dir, "claim.json"), "utf8"));

  await page.goto("/");
  await page.getByLabel("Bearer token").fill(token);
  await page.getByLabel("Member ID").fill(claim.memberId);
  await page.getByLabel("Admitted on").fill(claim.admittedOn);
  await page.getByLabel("Discharged on").fill(claim.dischargedOn);
  await page.getByLabel("Hospital").fill(claim.hospitalName);
  await page.getByLabel("Claimed amount (₹)").fill(claim.claimedAmount);
  await page.getByLabel("Files").setInputFiles(claim.files.map((f) => path.join(dir, f)));
  await page.getByRole("button", { name: "Upload and submit" }).click();

  // The status line takes focus and stays in the viewport while the claim moves.
  const status = page.getByRole("status");
  await expect(status).toBeFocused();
  await expect(status).toBeInViewport();
  await expect(status).toHaveText(/^Claim status: /, { timeout: 12 * 60_000 });
  await expect(status).toBeInViewport();
  // The packet claims more than ₹1 lakh and prints no KYC form, so the claim is asked for one
  // (ADR 0025) and waits in awaiting_documents: the page names what was asked and when the wait
  // ends, and its form adds a file and submits again.
  await expect(status).toHaveText("Claim status: awaiting_documents", { timeout: 15 * 60_000 });
  const heading = await page.getByRole("heading", { level: 2 }).textContent();
  const claimId = (heading ?? "").replace(/^Claim /, "");
  const auth = { Authorization: `Bearer ${token}` };
  const asked = await (await request.get(`/v1/claims/${claimId}`, { headers: auth })).json();
  expect(asked.documentRequest.types).toEqual(["kyc"]);
  await expect(page.getByRole("heading", { name: "Documents needed" })).toBeVisible();
  await expect(page.getByRole("list", { name: "Documents asked for" }).getByRole("listitem")).toHaveText(["KYC form"]);
  await expect(page.getByRole("region", { name: "Documents needed" }).locator("time")).toHaveAttribute("datetime", asked.documentRequest.dueAt);
  await page.getByLabel("Add files").setInputFiles(path.join(dir, claim.addedFile));
  await page.getByRole("button", { name: "Add and submit again" }).click();

  await expect(status).toHaveText("Claim status: in_review", { timeout: 15 * 60_000 });
  await expect(status).toBeInViewport();
  await expect(page.getByRole("heading", { name: "Documents needed" })).toHaveCount(0);
  writeFileSync(path.join(dir, "result.json"), JSON.stringify({ claimId }) + "\n");

  // What the API holds, which the page must show.
  const got = await request.get(`/v1/claims/${claimId}`, { headers: auth });
  expect(got.status()).toBe(200);
  const c = await got.json();
  expect(c.status).toBe("in_review");
  const adj = await request.get(`/v1/claims/${claimId}/adjudication`, { headers: auth });
  expect(adj.status()).toBe(200);
  const a = await adj.json();

  // The timeline is every status the claim passed through, from its audit events, in order.
  expect(c.timeline.map((e) => e.status)).toEqual([
    "draft", "submitted", "validating", "awaiting_documents", "submitted", "validating", "extracting", "adjudicating", "in_review",
  ]);
  const timeline = page.getByRole("list", { name: "Status timeline" }).getByRole("listitem");
  await expect(timeline).toHaveCount(c.timeline.length);
  for (const [i, e] of c.timeline.entries()) {
    await expect(timeline.nth(i)).toContainText(e.status);
  }

  await expect(page.getByRole("heading", { name: "Proposed: a person decides." })).toBeVisible();
  const reasons = [...new Set([...(c.reviewReasonCodes ?? []), ...a.reasonCodes])].sort();
  expect(reasons.length).toBeGreaterThan(0);
  await expect(page.getByRole("list", { name: "Reasons for review" }).getByRole("listitem")).toHaveText(reasons);

  // Each row: the label as its header, then description, category, billed, payable, clauses.
  const rows = page.getByRole("table", { name: "Lines" }).locator("tbody tr");
  await expect(rows).toHaveCount(a.lineItems.length);
  for (const [i, l] of a.lineItems.entries()) {
    const row = rows.nth(i);
    await expect(row.getByRole("rowheader")).toHaveText(l.label);
    await expect(row.getByRole("cell").nth(1)).toHaveText(l.category);
    await expect(row.getByRole("cell").nth(3)).toHaveText(rupees(l.payablePaise));
    await expect(row.getByRole("cell").nth(4)).toHaveText(l.clauseIds.join(", "));
  }
  await expect(page.getByRole("list", { name: "Adjustments" }).getByRole("listitem")).toHaveCount(a.adjustments.length);

  const totals = page.locator("dl.totals");
  await expect(totals).toContainText(rupees(c.totals.claimedPaise));
  await expect(totals).toContainText(rupees(c.totals.payablePaise));
  expect(c.totals.payablePaise).toBe(a.payablePaise);
});

// The lines in the order the review desk shows them: flagged first, each group in claim order.
// A line is flagged by the draft's flags on it or an engine flag that names it.
function flaggedFirst(a) {
  const flagged = (l) => l.flags.length > 0 || a.flags.some((f) => f.lineLabel === l.label);
  return [...a.lineItems.filter(flagged), ...a.lineItems.filter((l) => !flagged(l))];
}

test("a reviewer overrides a line, approves version 2, and the claim is decided", async ({ page, request }) => {
  test.setTimeout(10 * 60_000);
  expect(reviewerToken, "REVIEWER_TOKEN").toBeTruthy();
  const { claimId } = JSON.parse(readFileSync(path.join(dir, "result.json"), "utf8"));
  const auth = { Authorization: `Bearer ${reviewerToken}` };
  const read = async (p) => {
    const r = await request.get(p, { headers: auth });
    expect(r.status(), p).toBe(200);
    return r.json();
  };

  await page.goto("/");
  await page.getByLabel("Bearer token").fill(reviewerToken);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Review claims");

  // The queue's first page: each task's reasons, claimed amount and time waiting.
  const queue = await read("/v1/review-tasks");
  expect(queue.items.length).toBeGreaterThan(0);
  const queueRows = page.getByRole("table", { name: "Review queue" }).locator("tbody tr");
  await expect(queueRows).toHaveCount(queue.items.length);
  const head = queueRows.first();
  await expect(head.getByRole("rowheader")).toHaveText(queue.items[0].claimId);
  await expect(head.getByRole("cell").nth(1)).toHaveText(queue.items[0].reasonCodes.join(", ") || "none");
  await expect(head.getByRole("cell").nth(2)).toHaveText(rupees(queue.items[0].claimedPaise));
  await expect(head.getByRole("cell").nth(3)).toHaveText(/under a minute|\d+ (min|h|d)/);

  // The claim's task, found by its ID, and taken.
  await page.getByLabel("Claim ID").fill(claimId);
  await page.getByRole("button", { name: "Show tasks" }).click();
  await expect(queueRows).toHaveCount(1);
  await expect(queueRows.first().getByRole("rowheader")).toHaveText(claimId);
  await queueRows.first().getByRole("button", { name: "Take" }).click();
  const status = page.getByRole("status");
  await expect(status).toHaveText(/^You hold the task on claim /);
  await expect(page.getByRole("heading", { name: `Claim ${claimId}` })).toBeVisible();

  // The claim as the API holds it: flagged lines first, each with its category, payable,
  // clauses and confidence; every adjustment; the audit trail, lease included.
  const v1 = await read(`/v1/claims/${claimId}/adjudication`);
  expect(v1.version).toBe(1);
  const lines = page.getByRole("table", { name: /^Lines, flagged first/ }).locator("tbody tr");
  const ordered = flaggedFirst(v1);
  await expect(lines).toHaveCount(ordered.length);
  for (const [i, l] of ordered.entries()) {
    const row = lines.nth(i);
    await expect(row.getByRole("rowheader")).toHaveText(l.label);
    await expect(row.getByRole("cell").nth(1)).toHaveText(l.category);
    await expect(row.getByRole("cell").nth(3)).toHaveText(rupees(l.payablePaise));
    await expect(row.getByRole("cell").nth(4)).toHaveText(l.clauseIds.join(", "));
    await expect(row.getByRole("cell").nth(5)).toHaveText(String(l.confidence));
  }
  await expect(page.getByRole("list", { name: "Adjustments" }).getByRole("listitem")).toHaveCount(v1.adjustments.length);
  const trail = await read(`/v1/claims/${claimId}/audit?limit=100`);
  expect(trail.items.at(-1).action).toBe("review_task.leased");
  const events = page.getByRole("list", { name: "Audit trail" }).getByRole("listitem");
  await expect(events).toHaveCount(trail.items.length);
  for (const [i, e] of trail.items.entries()) await expect(events.nth(i)).toContainText(e.action);

  // The decision form changes inputs and never a total.
  const form = page.getByRole("form", { name: "Decision" });
  for (const name of [/total/i, /payable/i, /deducted/i]) await expect(form.getByLabel(name)).toHaveCount(0);
  await expect(form.locator("input[type=number]")).toHaveCount(0);

  // Override the implant line's category: C.I.1.1(v) limits a road ambulance to ₹2,000.
  const implant = v1.lineItems.find((l) => l.category === "implants-devices");
  expect(implant, "an implants-devices line").toBeTruthy();
  await form.getByLabel("Override").check();
  await form.getByLabel("wrong_category").check();
  await expect(form.getByLabel("verified")).toHaveCount(0);
  await form.getByRole("button", { name: "Add a change" }).click();
  const change = form.getByRole("group", { name: "Change 1" });
  await change.getByLabel("Field", { exact: true }).selectOption("category");
  await change.getByLabel("Line", { exact: true }).selectOption(implant.id);
  await change.getByLabel("New value").fill("road-ambulance");
  await form.getByRole("button", { name: "Record decision" }).click();
  await expect(status).toHaveText("Version 2 is ready for review.", { timeout: 3 * 60_000 });

  // Version 2, on a new task: the engine's figure, with the line's new category.
  await page.getByRole("button", { name: "Take version 2" }).click();
  await expect(status).toHaveText(/^You hold the task on claim .*, version 2,/);
  const v2 = await read(`/v1/claims/${claimId}/adjudication`);
  expect(v2.version).toBe(2);
  expect(v2.payablePaise).toBeLessThan(v1.payablePaise);
  await expect(page.getByRole("heading", { name: /^Lines, flagged first \(version 2\)/ })).toBeVisible();
  const changed = page
    .getByRole("table", { name: /^Lines, flagged first/ })
    .getByRole("row")
    .filter({ has: page.getByRole("rowheader", { name: implant.label, exact: true }) });
  await expect(changed.getByRole("cell").nth(1)).toHaveText("road-ambulance");
  const c2 = await read(`/v1/claims/${claimId}`);
  await expect(page.locator("dl.totals")).toContainText(rupees(v2.payablePaise));
  expect(c2.totals.payablePaise).toBe(v2.payablePaise);

  // Its approval pays version 2.
  await form.getByLabel("Approve").check();
  await form.getByLabel("verified").check();
  await form.getByRole("button", { name: "Record decision" }).click();
  await expect(status).toHaveText("Claim status: decided", { timeout: 3 * 60_000 });
  const decided = await read(`/v1/claims/${claimId}`);
  expect(decided.status).toBe("decided");
  expect(decided.totals.payablePaise).toBe(v2.payablePaise);
  await expect(page.getByRole("heading", { name: `Decided: claim ${claimId}` })).toBeVisible();
  writeFileSync(path.join(dir, "review.json"), JSON.stringify({ claimId, v1: v1.payablePaise, v2: v2.payablePaise }) + "\n");
});
