# Third-party notices

The project's own code is under the [MIT licence](LICENSE). It uses the software below, each under its own licence, which this file lists and does not change.

**This repository ships no binaries and no container images.** It holds source, a lock file for the web page and a module list for Go. Nobody receives the libraries below from this repository. Anyone who builds and distributes the worker, API or relay binary, or an image of them, takes on the notice duties of the licences below for what the build contains (for example the Apache-2.0 licences and the PDF engine's notices), and should read each licence.

How this list was made: the Go and npm licences were read from each module's `LICENSE` file or the lock file's `license` field on 21 December 2026, by a keyword match, not a legal review. A row marked **unverified** was not checked against the source. Versions are those in `go.mod` and `web/package-lock.json` on that date.

## Go modules (direct)

| Module | Version | Licence |
| --- | --- | --- |
| github.com/aws/aws-sdk-go-v2 | v1.48.2 | Apache-2.0 |
| github.com/aws/aws-sdk-go-v2/service/s3 | v1.116.2 | Apache-2.0 |
| github.com/getkin/kin-openapi | v0.153.0 | MIT |
| github.com/golang-jwt/jwt/v5 | v5.3.1 | MIT |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause |
| github.com/jackc/pgx/v5 | v5.13.0 | MIT |
| github.com/klippa-app/go-pdfium | v1.21.5 | MIT (embeds the PDF engine below) |
| github.com/oapi-codegen/runtime | v1.9.1 | Apache-2.0 |
| github.com/pdfcpu/pdfcpu | v0.16.4 | Apache-2.0 |
| github.com/signintech/gopdf | v0.38.7 | MIT |
| github.com/tetratelabs/wazero | v1.12.0 | Apache-2.0 |
| go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp | v0.72.0 | Apache-2.0 |
| go.opentelemetry.io/otel | v1.47.0 | Apache-2.0 |
| go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp | v1.47.0 | Apache-2.0 |
| go.opentelemetry.io/otel/sdk | v1.47.0 | Apache-2.0 |
| go.opentelemetry.io/otel/trace | v1.47.0 | Apache-2.0 |
| go.temporal.io/api | v1.64.3 | MIT |
| go.temporal.io/sdk | v1.52.0 | MIT |
| go.temporal.io/sdk/contrib/opentelemetry | v0.9.0 | MIT |
| go.yaml.in/yaml/v3 | v3.0.6 | Apache-2.0 |
| golang.org/x/text | v0.44.0 | BSD-3-Clause |
| google.golang.org/genai | v1.79.1 | Apache-2.0 |

`go.mod` also declares one build tool, `github.com/oapi-codegen/oapi-codegen/v2` (v2.8.2, Apache-2.0), which generated `internal/api/apigen`. The generated file is the project's output and carries no licence of the tool.

## Go modules (indirect)

Of the 69 indirect modules in `go.mod`, the licences read from their files are:

- **Apache-2.0 (35):** cloud.google.com/go, cloud.google.com/go/auth, cloud.google.com/go/compute/metadata, the other `aws-sdk-go-v2` internal modules, github.com/aws/smithy-go, github.com/go-logr/logr, github.com/go-logr/stdr, github.com/go-openapi/jsonpointer, github.com/golang/mock, github.com/google/s2a-go, github.com/googleapis/enterprise-certificate-proxy, github.com/grpc-ecosystem/go-grpc-middleware/v2, github.com/jolestar/go-commons-pool/v2, github.com/santhosh-tekuri/jsonschema/v6, github.com/speakeasy-api/jsonpath, github.com/vmware-labs/yaml-jsonpath, github.com/xdg-go/stringprep, go.opentelemetry.io/auto/sdk, go.opentelemetry.io/otel/exporters/otlp/otlptrace, go.opentelemetry.io/otel/log, go.opentelemetry.io/otel/metric, go.opentelemetry.io/proto/otlp, go.yaml.in/yaml/v4, google.golang.org/genproto (api and rpc), google.golang.org/grpc, gopkg.in/yaml.v3.
- **BSD-3-Clause (14):** github.com/gogo/protobuf, github.com/google/go-cmp, github.com/googleapis/gax-go/v2, github.com/grpc-ecosystem/grpc-gateway/v2, github.com/hhrutter/tiff, golang.org/x/crypto, golang.org/x/image, golang.org/x/mod, golang.org/x/net, golang.org/x/sync, golang.org/x/sys, golang.org/x/time, golang.org/x/tools, google.golang.org/protobuf.
- **BSD-2-Clause (2):** github.com/gorilla/websocket, github.com/pkg/errors.
- **MIT (17):** github.com/apapsch/go-jsonmerge/v2, github.com/cenkalti/backoff/v5, github.com/cespare/xxhash/v2, github.com/clipperhouse/uax29/v2, github.com/dprotaso/go-yit, github.com/facebookgo/clock, github.com/felixge/httpsnoop, github.com/jackc/pgpassfile, github.com/jackc/pgservicefile, github.com/jackc/puddle/v2, github.com/mattn/go-runewidth, github.com/nexus-rpc/sdk-go, github.com/phpdave11/gofpdi, github.com/robfig/cron, github.com/speakeasy-api/openapi, github.com/stretchr/objx, github.com/stretchr/testify.
- **No licence file found, unverified (1):** github.com/nexus-rpc/nexus-proto-annotations v0.1.0 (a protobuf annotations module that `go.temporal.io/api` and `go.temporal.io/sdk` require). Its module has no licence file at its root, and its README names none. This is unverified.

No module in the Go graph carries a GPL, LGPL, AGPL or MPL licence, as far as the files show.

## PDF engine: PDFium in WebAssembly

`internal/documents` reads PDFs with PDFium, through `go-pdfium`'s WebAssembly build (`internal/pdfium_wasm/pdfium.wasm`, about 6 MB), which runs on `wazero`. The `go-pdfium` wrapper is MIT. Its README says PDFium is under the Apache License 2.0 and wazero under the Apache License 2.0.

The WebAssembly file is a compiled build of PDFium and the libraries PDFium bundles. **Which libraries, and under which licences, is unverified here:** the `go-pdfium` module ships no notice file for them. I'd expect permissively licensed image, font and colour libraries such as FreeType, zlib, libpng, lcms2 and openjpeg, but that is not checked against the build. Anyone who distributes a binary that embeds this file should get the notices from PDFium's and `go-pdfium`'s own sources.

## Font: Noto Sans

The synthetic-packet generator embeds `NotoSans-Regular.ttf` and `NotoSans-Bold.ttf` (copyright 2022 The Noto Project Authors, https://github.com/notofonts/latin-greek-cyrillic) and draws them into the generated PDFs. They are under the SIL Open Font License, Version 1.1. The licence text is [internal/datagen/fonts/OFL.txt](internal/datagen/fonts/OFL.txt) and the source URLs and SHA-256 hashes are in [internal/datagen/fonts/SOURCES.md](internal/datagen/fonts/SOURCES.md). The fonts are not sold on their own and are not renamed.

## Font: Anek Latin

The walkthrough page, `docs/index.html`, uses Anek Latin (copyright 2021 The Anek Project Authors, https://github.com/EkType/Anek) under the SIL Open Font License, Version 1.1. The licence text is [docs/fonts/OFL.txt](docs/fonts/OFL.txt). The two files in `docs/fonts/` were cut down from the npm package `@fontsource-variable/anek-latin` 6.0.2 to the characters the page needs.

## Web page: npm packages

`web/package-lock.json` pins 93 packages, used to build, type-check and test the page. The page's output bundle is built in a container and is not committed or published; it would contain React, React DOM, TanStack Query and openapi-fetch (all MIT). The licences in the lock file are: MIT (68), MPL-2.0 (12), Apache-2.0 (6), ISC (3), BSD-3-Clause (1), 0BSD (1), `(MIT OR CC0-1.0)` (1) and Python-2.0 (1).

The 11 direct packages:

| Package | Version | Licence |
| --- | --- | --- |
| @tanstack/react-query | 5.108.0 | MIT |
| openapi-fetch | 0.17.0 | MIT |
| react | 19.3.1 | MIT |
| react-dom | 19.3.1 | MIT |
| @playwright/test | 1.65.1 | Apache-2.0 |
| @types/react | 19.3.0 | MIT |
| @types/react-dom | 19.3.0 | MIT |
| @vitejs/plugin-react | 6.3.0 | MIT |
| openapi-typescript | 7.13.0 | MIT |
| typescript | 5.9.3 | Apache-2.0 |
| vite | 8.3.8 | MIT |

Two transitive packages are not permissive-only and are named here on purpose:

- **lightningcss** and its platform binaries (`lightningcss-android-arm64`, `-darwin-arm64`, `-darwin-x64`, `-freebsd-x64`, `-linux-arm-gnueabihf`, `-linux-arm64-gnu`, `-linux-arm64-musl`, `-linux-x64-gnu`, `-linux-x64-musl`, `-win32-arm64-msvc` and `-win32-x64-msvc`): **MPL-2.0**, a file-level copyleft licence. Vite uses it at build time. It is not modified, not copied into this repository and not part of the page's output.
- **argparse:** **Python-2.0**. It is a dependency of `js-yaml` (MIT) in the lock file's tooling chain, and is not part of the page's own code.

## Container images

The images below are pulled by Docker for local development and CI only; none is built from this repository and published. The licences are stated **from general knowledge and are unverified** against the images themselves, which also contain their operating-system packages under their own licences.

| Image | Used for | Licence of the main software |
| --- | --- | --- |
| postgres:18-alpine | database | PostgreSQL Licence |
| chrislusf/seaweedfs:4.55 | S3-compatible store | Apache-2.0 |
| temporalio/temporal:1.10.1 | workflow server | MIT |
| grafana/otel-lgtm:0.41.2 | dashboards and traces | A bundle: Grafana, Loki, Tempo and Mimir are **AGPL-3.0**, the OpenTelemetry collector is Apache-2.0 |
| migrate/migrate:v4.20.1 | applying migrations | MIT |
| node:26.13.1-alpine | building the web page | MIT |
| mcr.microsoft.com/playwright:v1.65.1-noble | the browser tests | Apache-2.0 |
| redocly/cli:2.77.0 | linting the API contract | MIT |
| golangci/golangci-lint:v2.15.0 | linting the Go code | GPL-3.0 as far as I know; run only as a container, never linked or shipped |
| rhysd/actionlint:1.7.12 | linting CI workflows | MIT |
| golang:1.27-alpine | building Go binaries (the Dockerfile's builder stage) | BSD-3-Clause |
| gcr.io/distroless/static-debian13:nonroot | the base of the Dockerfile's final stage | Apache-2.0, plus the Debian packages it contains |

The Grafana screenshots in `docs/images/week-8-alerts/` show Grafana's interface and are documentation of this project's own dashboards.

## The policy wording

The project's rule packs and lists quote or transcribe parts of a public insurance policy wording, for reference, and the wording itself is not committed. The wording belongs to its insurer. See the README's Disclaimer.
