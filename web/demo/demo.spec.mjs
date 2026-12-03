// Week 5's demo (session 7), recorded as a video: seeded-medical-09 goes from the page's form to
// in_review, with the worker live. Run by `go run ./cmd/dev demo`, which writes claim.json beside
// the rendered packet. The bearer token goes into the page's masked field and nowhere else: this
// test makes no API request of its own, so no Authorization header is built here, and it logs
// nothing it reads from the page.
import { test, expect } from "@playwright/test";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";

const dir = process.env.PACKET_DIR;
const token = process.env.TOKEN;

// pause lets the viewer read what has just appeared.
const pause = (page, ms) => page.waitForTimeout(ms);

test("seeded-medical-09 from the page's form to in_review", async ({ page }) => {
  test.setTimeout(30 * 60_000);
  expect(dir, "PACKET_DIR").toBeTruthy();
  expect(token, "TOKEN").toBeTruthy();
  const claim = JSON.parse(readFileSync(path.join(dir, "claim.json"), "utf8"));

  await page.goto("/");
  await pause(page, 1500);
  const tokenField = page.getByLabel("Bearer token");
  await expect(tokenField).toHaveAttribute("type", "password");
  await tokenField.fill(token);
  await page.getByLabel("Member ID").pressSequentially(claim.memberId, { delay: 40 });
  await page.getByLabel("Admitted on").fill(claim.admittedOn);
  await page.getByLabel("Discharged on").fill(claim.dischargedOn);
  await page.getByLabel("Hospital").pressSequentially(claim.hospitalName, { delay: 30 });
  await page.getByLabel("Claimed amount (₹)").pressSequentially(claim.claimedAmount, { delay: 40 });
  await page.getByLabel("Files").setInputFiles(claim.files.map((f) => path.join(dir, f)));
  await pause(page, 2000);
  await page.getByRole("button", { name: "Upload and submit" }).click();

  // The status line takes focus and stays in the viewport while the claim moves.
  const status = page.getByRole("status");
  await expect(status).toBeFocused();
  await expect(status).toBeInViewport();
  await expect(status).toHaveText(/^Claim status: /, { timeout: 12 * 60_000 });
  await expect(status).toBeInViewport();
  await expect(status).toHaveText("Claim status: in_review", { timeout: 20 * 60_000 });
  await expect(status).toBeInViewport();
  const heading = await page.getByRole("heading", { level: 2 }).textContent();
  writeFileSync(path.join(dir, "result.json"), JSON.stringify({ claimId: (heading ?? "").replace(/^Claim /, "") }) + "\n");

  // Let the viewer read the result: the timeline, the reasons, the lines, the adjustments and
  // the totals, scrolled through slowly.
  await expect(page.getByRole("heading", { name: "Proposed: a person decides." })).toBeVisible();
  await pause(page, 2500);
  for (const name of ["Status timeline", "Reasons for review", "Lines", "Adjustments"]) {
    const target = page.getByRole(name === "Lines" ? "table" : "list", { name });
    if ((await target.count()) > 0) {
      await target.first().scrollIntoViewIfNeeded();
      await pause(page, 3000);
    }
  }
  await page.locator("dl.totals").scrollIntoViewIfNeeded();
  await pause(page, 4000);
});
