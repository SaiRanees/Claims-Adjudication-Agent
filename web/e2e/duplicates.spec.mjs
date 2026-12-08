// The review desk shows a bill line left out of the adjudication as a duplicate (ADR 0022): which
// line it repeats and what it billed. Every API answer here is a stub, because no seeded packet
// repeats a line, so this needs only the page's dev server. The store and the API's own tests
// hold what the real answer carries. `go run ./cmd/dev web-test` runs it with the other specs.
import { test, expect } from "@playwright/test";

const claimId = "01931111-2222-7333-8444-555566667777";
const documentId = "01931111-2222-7333-8444-000000000001";
const task = {
  id: "01931111-2222-7333-8444-0000000000d1",
  claimId,
  claimedPaise: 168000,
  status: "open",
  reasonCodes: ["duplicate_line"],
  adjudicationVersion: 1,
  createdAt: "2026-12-07T09:00:00Z",
};
const line = {
  id: "01931111-2222-7333-8444-0000000000a1",
  label: "B1-L010",
  description: "Inj. Vancomycin 1 g",
  category: "pharmacy-consumables",
  amountPaise: 84000,
  payablePaise: 84000,
  confidence: 95,
  clauseIds: [],
  flags: [],
  source: { documentId, page: 1 },
};
const excluded = {
  id: "01931111-2222-7333-8444-0000000000a2",
  label: "B2-L003",
  description: "Inj. Vancomycin 1 g",
  serviceDate: "2026-10-02",
  amountPaise: 84000,
  duplicateOf: "B1-L010",
  source: { documentId, page: 3 },
};

// A token the page reads only for its role (role.ts); it is signed with nothing and the stubbed
// API never sees it.
const token = ["{}", JSON.stringify({ role: "reviewer" }), ""].map((p) => Buffer.from(p).toString("base64url")).join(".");

async function stub(page, extra) {
  const answers = {
    "/v1/review-tasks": { items: [task] },
    [`/v1/review-tasks/${task.id}/claim`]: { ...task, status: "leased", leaseExpiresAt: "2026-12-07T09:30:00Z" },
    [`/v1/claims/${claimId}`]: { id: claimId, status: "in_review", version: 3 },
    [`/v1/claims/${claimId}/adjudication`]: {
      claimId,
      version: 1,
      rulePack: "arogya-sanjeevani/godigit-2024@1",
      claimedPaise: 168000,
      payablePaise: 84000,
      lineItems: [line],
      adjustments: [],
      reasonCodes: ["duplicate_line"],
      flags: [],
      createdAt: "2026-12-07T09:00:00Z",
      ...extra,
    },
    [`/v1/claims/${claimId}/audit`]: { items: [] },
  };
  await page.route(
    (url) => url.pathname.startsWith("/v1/"),
    (route) => {
      const body = answers[new URL(route.request().url()).pathname];
      return body ? route.fulfill({ json: body }) : route.fulfill({ status: 404, json: { code: "not_found" } });
    },
  );
}

async function takeTheTask(page) {
  await page.goto("/");
  await page.getByLabel("Bearer token").fill(token);
  await page.getByRole("table", { name: "Review queue" }).getByRole("button", { name: "Take" }).click();
  await expect(page.getByRole("heading", { name: `Claim ${claimId}` })).toBeVisible();
}

test("a line left out as a duplicate is shown with the line it repeats and its amount", async ({ page }) => {
  await stub(page, { excludedLines: [excluded] });
  await takeTheTask(page);

  const table = page.getByRole("table", { name: "Left out as duplicates" });
  await expect(table.locator("tbody tr")).toHaveCount(1);
  const row = table.locator("tbody tr").first();
  await expect(row.getByRole("rowheader")).toHaveText("B2-L003");
  await expect(row.getByRole("cell")).toHaveText(["Inj. Vancomycin 1 g", "B1-L010", "₹840.00"]);

  // It is in no table of adjudicated lines, and a decision can't change it.
  await expect(page.getByRole("table", { name: /^Lines, flagged first/ }).locator("tbody tr")).toHaveCount(1);
  const form = page.getByRole("form", { name: "Decision" });
  await form.getByLabel("Override").check();
  await form.getByRole("button", { name: "Add a change" }).click();
  await expect(form.getByLabel("Line", { exact: true }).locator("option")).toHaveText(["Pick a line", "B1-L010 · Inj. Vancomycin 1 g"]);
});

test("an adjudication with no duplicate shows no table of them", async ({ page }) => {
  await stub(page, {});
  await takeTheTask(page);

  await expect(page.getByRole("table", { name: /^Lines, flagged first/ })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Left out as duplicates" })).toHaveCount(0);
  await expect(page.getByRole("table", { name: "Left out as duplicates" })).toHaveCount(0);
});
