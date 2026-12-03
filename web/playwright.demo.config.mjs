// The demo's browser run (week 5, session 7), in Playwright's pinned image, by
// `go run ./cmd/dev demo`, never on the host. Video is on, written to /demo-out (the host's
// out/demo/playwright, which git ignores). No trace and no screenshot: a trace keeps request
// headers, the bearer token and the upload URLs among them. The token is typed into a masked
// field, so the video shows only dots.
import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: "demo",
  testMatch: "*.spec.mjs",
  outputDir: "/demo-out",
  reporter: "list",
  workers: 1,
  globalSetup: "./e2e/forward.mjs",
  use: {
    baseURL: "http://localhost:5173",
    viewport: { width: 1280, height: 860 },
    video: { mode: "on", size: { width: 1280, height: 860 } },
    screenshot: "off",
    trace: "off",
    launchOptions: { slowMo: 120 },
  },
});
