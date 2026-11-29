# 0021. Build and serve the web app from a pinned Node container through the dev tool, with the stack architecture.md names, kept minimal

- Status: Proposed
- Date: 2026-11-29

## Context

The demo needs one page: create a claim, upload its files, submit it, and watch its status and proposed adjudication ([week-4.md](../plan/week-4.md), week 5). Architecture.md names the stack: React and TypeScript on Vite, TanStack Query for server state, the generated API client, and server-sent events for live status.

- [ADR 0007](0007-go-task-runner.md) keeps the host to Go and Docker Desktop on native Windows: no Make, no host scripts, nothing else to install. golangci-lint and Redocly already run from pinned images through `cmd/dev`.
- Every npm package is a new dependency, which CLAUDE.md requires listing for approval.
- The browser uploads straight to SeaweedFS with a presigned `PUT`, signed for `S3_PUBLIC_ENDPOINT` (`http://localhost:8333`). A page served from another origin needs SeaweedFS to answer CORS for that `PUT`, and that is unproven. The API is a third origin unless it's proxied.
- `EventSource` can't send an `Authorization` header (CLAUDE.md), and the events endpoint isn't built.

## Decision

**Node runs only in a pinned image.** `go run ./cmd/dev web` runs `npm ci` and the Vite dev server in the official Node LTS image, pinned by tag and digest. It's a Compose service in the app profile, so it starts with `dev app`. `dev web-build` type-checks and builds. `npm ci` installs exactly `web/package-lock.json`, which is committed. Nothing is installed on the host.

**Dependencies, for approval before week 5's session 4.** The exact versions are filled in here at that session, each the latest release at least two weeks old, and pinned in the lock file:

| Package | For |
| --- | --- |
| `react`, `react-dom` | The page |
| `@tanstack/react-query` | Polling the claim's status and adjudication (architecture.md's server-state library) |
| `openapi-fetch` | A typed client over the contract's generated types |
| `vite`, `@vitejs/plugin-react`, `typescript`, `@types/react`, `@types/react-dom` (dev) | Build and type-checking |
| `openapi-typescript` (dev) | Types generated from `api/openapi.yaml`, as Go's are |
| `@playwright/test` (dev, optional) | One browser test of the upload flow, run locally in Playwright's pinned image, so the session's done-when isn't a manual check |

Nothing else: no router, CSS framework or state library.

**One origin for the API.** The Vite server proxies `/v1` to the `api` service, so the page and the API share an origin and the API needs no CORS. The page uploads directly to SeaweedFS. Week 5's session 4 first proves that a browser `PUT` to a presigned URL works with SeaweedFS's bucket CORS set for the page's origin. If it doesn't, the session stops, and the choice between serving uploads through the API and another store becomes its own ADR.

**Polling, not events.** The page polls `GET /v1/claims/{id}` and `GET /v1/claims/{id}/adjudication` every two seconds while the claim moves. Server-sent events wait for the events endpoint and a fetch-based client.

**Generated types stay in step.** CI regenerates the TypeScript types from the contract and fails on a difference, as `dev gen` does for Go. CI also type-checks and builds the page in the same pinned image.

**The token is pasted, not stored.** The page takes a bearer token from `go run ./cmd/dev token submitter`, and keeps it in memory only. The demo has no sign-in.

## Consequences

- The host still needs only Go and Docker. The first `dev web` pulls the Node image and installs packages into a container volume.
- About ten npm packages, plus their transitive dependencies, join the supply chain. The lock file pins them, and a deliberate bump, checked like a Go module bump, keeps them current.
- The page can't drift from the contract without CI failing.
- The browser upload flow is tested locally, not in CI. CI's Database job doesn't run the app or a browser, so the Playwright test is part of the session's done-when on the developer's machine.
- The page is a dev server. A production build served by a static server waits for demo hosting, an open decision in architecture.md.

## Alternatives considered

- **Node on the host.** Breaks ADR 0007's one-install promise on Windows.
- **Server-rendered HTML from the Go API.** No new dependencies, but it isn't the stack architecture.md names, and the review UI later would start again.
- **A bigger stack** (a router, a component library). It isn't needed for one page, and each package is one more to approve and keep current.
- **Uploads through the API,** to avoid CORS. It puts every upload's bytes through the API, which the presigned design exists to avoid. It's kept as the fallback if the CORS proof fails.
