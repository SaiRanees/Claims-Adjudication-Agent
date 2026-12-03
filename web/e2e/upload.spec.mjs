// One seeded packet through the page (week 5, session 4): fill the form from what
// `datagen claim -json` prints, pick the packet's files in order, upload and submit, then watch
// the claim to in_review and check the page shows what the API holds: the reasons, every
// adjudicated line, the adjustments and the totals. Run by `go run ./cmd/dev web-test`, which
// writes claim.json beside the rendered packet and serves the model queue from the committed
// cassettes, so no live model call is made.
import { test, expect } from "@playwright/test";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";

const dir = process.env.PACKET_DIR;
const token = process.env.TOKEN;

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
  await expect(status).toHaveText("Claim status: in_review", { timeout: 15 * 60_000 });
  await expect(status).toBeInViewport();
  const heading = await page.getByRole("heading", { level: 2 }).textContent();
  const claimId = (heading ?? "").replace(/^Claim /, "");
  writeFileSync(path.join(dir, "result.json"), JSON.stringify({ claimId }) + "\n");

  // What the API holds, which the page must show.
  const auth = { Authorization: `Bearer ${token}` };
  const got = await request.get(`/v1/claims/${claimId}`, { headers: auth });
  expect(got.status()).toBe(200);
  const c = await got.json();
  expect(c.status).toBe("in_review");
  const adj = await request.get(`/v1/claims/${claimId}/adjudication`, { headers: auth });
  expect(adj.status()).toBe(200);
  const a = await adj.json();

  // The timeline is every status the claim passed through, from its audit events, in order.
  expect(c.timeline.map((e) => e.status)).toEqual(["draft", "submitted", "validating", "extracting", "adjudicating", "in_review"]);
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
