# 0021. Build and serve the web app from a pinned Node container through the dev tool, with the stack architecture.md names, kept minimal

- Status: Accepted
- Date: 2026-12-01

## Context

The demo needs one page: create a claim, upload its files, submit it, and watch its status and proposed adjudication ([week-4.md](../plan/week-4.md), week 5). Architecture.md names the stack: React and TypeScript on Vite, TanStack Query for server state, the generated API client, and server-sent events for live status.

- [ADR 0007](0007-go-task-runner.md) keeps the host to Go and Docker Desktop on native Windows: no Make, no host scripts, nothing else to install. golangci-lint and Redocly already run from pinned images through `cmd/dev`.
- Every npm package is a new dependency, which CLAUDE.md requires listing for approval.
- The browser uploads straight to SeaweedFS with a presigned `PUT`, signed for `S3_PUBLIC_ENDPOINT` (`http://localhost:8333`). A page served from another origin needs SeaweedFS to answer CORS for that `PUT`, and that is unproven. The API is a third origin unless it's proxied.
- `EventSource` can't send an `Authorization` header (CLAUDE.md), and the events endpoint isn't built.

## Decision

**Node runs only in a pinned image.** `go run ./cmd/dev web` runs `npm ci` and the Vite dev server in the official Node LTS image, pinned by tag and digest. It's a Compose service in the app profile, so it starts with `dev app`. `dev web-build` type-checks and builds. `npm ci` installs exactly `web/package-lock.json`, which is committed. Nothing is installed on the host.

**Dependencies, approved before week 5's session 4.** Each is the latest release at least two weeks old, pinned in `web/package.json` and `web/package-lock.json`.

The versions were filled in on 2 December 2026, by a method rather than from memory, inside the pinned Node image:

1. `npm view <package> time --json` lists every release and its publish time.
2. From that list, take the highest stable version (no prerelease tag) published before `2026-11-18T00:00:00Z`, 14 days before the session.
3. If that version's peer ranges rule a pick out, take the newest release that satisfies them.
4. Install with `npm install --save-exact --before=2026-11-18T00:00:00Z`, so transitive packages obey the same date. This image's npm was first seen to honour `--before`: an install with `--before=2020-01-01` resolved React 16.12.0.

All 93 entries in the lock file were then checked against `npm view`: none was published on or after the cutoff, and the newest is `@tanstack/react-query` 5.108.0. `TestWebVersionsMatchTheADR` (in `cmd/dev`) holds this table, `package.json` and the lock file to each other.

| Package | Version | Published | For |
| --- | --- | --- | --- |
| `react` | 19.3.1 | 2026-10-14 | The page |
| `react-dom` | 19.3.1 | 2026-10-14 | The page |
| `@tanstack/react-query` | 5.108.0 | 2026-11-17 | Polling the claim's status and adjudication (architecture.md's server-state library) |
| `openapi-fetch` | 0.17.0 | 2026-02-11 | A typed client over the contract's generated types |
| `vite` (dev) | 8.3.8 | 2026-11-11 | The dev server and the build |
| `@vitejs/plugin-react` (dev) | 6.3.0 | 2026-11-09 | JSX and refresh for Vite (peer `vite ^8.0.0`) |
| `typescript` (dev) | 5.9.3 | 2025-09-30 | Type-checking. 7.0.2 (2026-07-08) is newer, but `openapi-typescript` 7.13.0 has the peer `typescript ^5.x`, so 5.9.3 is the newest release that satisfies it |
| `@types/react` (dev) | 19.3.0 | 2026-09-09 | React's types |
| `@types/react-dom` (dev) | 19.3.0 | 2026-09-09 | React DOM's types (peer `@types/react ^19.3.0`) |
| `openapi-typescript` (dev) | 7.13.0 | 2026-02-11 | Types generated from `api/openapi.yaml`, as Go's are |
| `@playwright/test` (dev) | 1.65.1 | 2026-11-13 | One browser test of the upload flow, run locally in Playwright's pinned image, so the session's done-when isn't a manual check |

**The images, pinned by tag and digest** (digests from `docker image inspect`):

| Image | Tag | Digest | Created |
| --- | --- | --- | --- |
| Node | `node:26.13.1-alpine` | `sha256:6bd9ab43c0ec0190ca7b2d193906cb8b7edf6e7f4afa43ddeccd6452710bffb5` | 2026-11-11. Node 26 ("Lithium") is the active LTS line; 26.13.1, released 2026-11-10, is its newest release at least 14 days old (npm 11.20.0) |
| Playwright | `mcr.microsoft.com/playwright:v1.65.1-noble` | `sha256:1507cbfc550a63a6b7396791ca4f00df17beb56342d2447b3f106c306f525579` | 2026-11-13. Its tag matches `@playwright/test`; it ships Node 26.13.1 and the browsers |

Nothing else: no router, CSS framework or state library.

**One origin for the API.** The Vite server proxies `/v1` to the `api` service, so the page and the API share an origin and the API needs no CORS. The page uploads directly to SeaweedFS. Week 5's session 4 first proves that a browser `PUT` to a presigned URL works with SeaweedFS's bucket CORS set for the page's origin. If it doesn't, the session stops, and the choice between serving uploads through the API and another store becomes its own ADR.

*Proved on 2 December 2026,* in a throwaway Playwright test in the pinned image:

- SeaweedFS 4.55 takes the bucket's CORS through the S3 API's `PutBucketCors`, which `go run ./cmd/dev web-cors` sets: origin `http://localhost:5173`, method `PUT`, header `content-type`.
- From a page served by Vite at that origin, the browser's `PUT` to a URL from the real API was preflighted (the preflight answered 200). It sent the one signed header, `Content-Type`, and got 200 with an ETag, and `complete` then marked the file `uploaded`.
- The page's own `/v1` reached the API through Vite's proxy.
- The same `PUT` from another origin (`http://127.0.0.1:5173`) was refused.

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
