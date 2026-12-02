// The page's browser test (ADR 0021), run in Playwright's pinned image by
// `go run ./cmd/dev web-test`, never on the host. No video, screenshot or trace is kept: the
// bearer token is typed into the page.
import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: "e2e",
  testMatch: "*.spec.mjs",
  reporter: "list",
  workers: 1,
  globalSetup: "./e2e/forward.mjs",
  use: {
    baseURL: "http://localhost:5173",
    video: "off",
    screenshot: "off",
    trace: "off",
  },
});
