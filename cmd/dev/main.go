// Command dev runs the project's development tasks: the local stack, the
// database, code generation, lint and tests. It needs only Go and Docker, so
// the same commands work in PowerShell, cmd and Git Bash on Windows, and on
// macOS and Linux.
//
// Run it from anywhere inside the repository:
//
//	go run ./cmd/dev help
//	go run ./cmd/dev up
//
// Scripts that need a POSIX shell, such as scripts/db-check.sh, run inside the
// Linux containers, never on the host. Lint tools run from pinned Docker images
// when they aren't installed, so their versions match CI.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Pinned tool versions. CI uses the same ones, so change them together.
const (
	oapiCodegen   = "github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.8.2"
	golangciLint  = "2.15.0"
	golangciImage = "golangci/golangci-lint:v" + golangciLint
	redoclyImage  = "redocly/cli:2.77.0"
)

// Connection strings used inside the Postgres container, over its local socket.
const (
	ownerDSN = "postgresql:///claims?user=claims_owner"
	appDSN   = "postgresql:///claims?user=claims_app"
)

const (
	groupStack = "Local stack"
	groupDB    = "Database"
	groupGo    = "Go code"
	groupApp   = "Service containers"
)

type runFunc func(ctx context.Context, args []string) error

type task struct {
	name  string
	args  string // the argument synopsis for help; empty means the task takes none
	group string
	help  string
	run   runFunc
}

func tasks() []task {
	return []task{
		{name: "up", group: groupStack, run: inOrder(compose("up", "--detach", "--wait"), ensureDashboardRole),
			help: "Start Postgres, SeaweedFS, Temporal and Grafana LGTM, wait until they're healthy, and create the dashboard's role"},
		{name: "down", group: groupStack, run: compose(downArgs...),
			help: "Stop the stack and the app's services, and keep the data"},
		{name: "reset", group: groupStack, run: compose(resetArgs...),
			help: "Stop the stack and the app's services, and delete all local data"},
		{name: "ps", group: groupStack, run: compose(psArgs...),
			help: "Show the state of each service, the app's included"},
		{name: "logs", args: "[service...]", group: groupStack, run: compose("logs", "--follow"),
			help: "Follow the logs of every service, or of the ones named"},
		{name: "stop-test-workflows", args: "[-yes]", group: groupStack, run: stopTestWorkflows,
			help: "Count the running workflows of test claims; with -yes, terminate them (no row is deleted)"},

		{name: "migrate", args: "[up|down N|version]", group: groupDB, run: migrate,
			help: "Run golang-migrate as claims_owner; with no arguments, apply every migration"},
		{name: "seed", group: groupDB, run: seed,
			help: "Load the synthetic development data and the dev half's scenarios (safe to re-run)"},
		{name: "db-check", group: groupDB, run: dbCheck,
			help: "Check the database guarantees: grants, the audit chain and constraints"},
		{name: "psql", group: groupDB, run: psql,
			help: "Open psql as claims_app, with exactly the services' privileges"},

		{name: "tools", group: groupGo, run: goTool("get", "-tool", oapiCodegen),
			help: "Add oapi-codegen to go.mod as a tool (run once)"},
		{name: "gen", group: groupGo, run: goTool("generate", "./internal/api/apigen"),
			help: "Regenerate internal/api/apigen from api/openapi.yaml"},
		{name: "build", group: groupGo, run: goTool("build", "-trimpath", "-o", "bin/", "./cmd/..."),
			help: "Build every command into bin/"},
		{name: "vet", group: groupGo, run: goTool("vet", "./..."),
			help: "Run go vet"},
		{name: "test", args: "[packages]", group: groupGo, run: test,
			help: "Run the tests, with the race detector where this machine supports it, and against the local stack when it's up"},
		{name: "lint", group: groupGo, run: inOrder(lintGo, lintAPI),
			help: "Run golangci-lint and the OpenAPI lint"},
		{name: "lint-go", group: groupGo, run: lintGo,
			help: "Run golangci-lint v" + golangciLint},
		{name: "lint-api", group: groupGo, run: lintAPI,
			help: "Lint api/openapi.yaml with Redocly"},
		{name: "fmt", group: groupGo, run: fmtGo,
			help: "Format the Go code with gofmt and goimports"},
		{name: "check", group: groupGo, run: inOrder(goTool("vet", "./..."), lintGo, lintAPI, test),
			help: "Run what CI runs on the code: vet, lint and test"},
		{name: "golden", group: groupGo, run: goTool("run", "./cmd/evalrunner", "engine"),
			help: "Report every golden case as pass, fail or unchecked; fails unless all are checked and passing"},
		{name: "smoke", group: groupGo, run: smoke,
			help: "Call Gemini once per job with GEMINI_API_KEY from .env, recording any missing smoke cassette (never in CI)"},
		{name: "record-loop", group: groupGo, run: recordLoop,
			help: "Record the agent loop on the dev half's 57 claims, only turns without a cassette; stops at the day's limit and resumes by replaying recorded turns (never in CI)"},
		{name: "live-loop", args: "packet ...", group: groupGo, run: liveLoop,
			help: "Run the agent loop live on the named dev-half claims, writing no cassette; refuses while the worker runs (never in CI)"},
		{name: "loop-proof", group: groupGo, run: loopProof,
			help: "Session 5's function-calling proof: up to three live agent-loop turns with GEMINI_API_KEY from .env, writing nothing (never in CI)"},
		{name: "record-pages", group: groupGo, run: recordPages,
			help: "Record page classification on the dev half, calling Gemini only for pages without a cassette; stops at the day's limit (never in CI)"},
		{name: "record-lines", group: groupGo, run: recordLines,
			help: "Record line-item extraction on the dev half, calling Gemini only for requests without a cassette; stops at each model's daily limit (never in CI)"},
		{name: "record-facts", group: groupGo, run: recordFacts,
			help: "Record the claim-facts job on the dev half's discharge summaries, calling Gemini only for requests without a cassette; stops at the day's limit (never in CI)"},
		{name: "record-classifier", group: groupGo, run: recordClassifier,
			help: "Record the line classifier on the dev half's 57 claims, calling Gemini only for requests without a cassette; stops at the day's limit, refuses while the worker runs (never in CI)"},
		{name: "live-classifier", args: "[packet ...]", group: groupGo, run: liveClassifier,
			help: "Run the line classifier live on the named dev-half claims (the first five without any), writing no cassette; refuses while the worker runs (never in CI)"},
		{name: "record-fixtures", group: groupGo, run: recordFixtures,
			help: "Record each fixture's page, bill and classifier calls into evals/extraction/fixtures/cassettes, only requests without a cassette (never in CI)"},
		{name: "record-adversarial", group: groupGo, run: recordAdversarial,
			help: "Record the adversarial set's 15 dev packets in both agent modes, only requests without a cassette; from a clean tree, stops at the day's limit, refuses while the worker runs (never in CI)"},
		{name: "record-degraded", args: "[packet ...]", group: groupGo, run: recordDegraded,
			help: "Record the degraded set's 25 dev packets (bad scans and photos) in both agent modes, or the named ones, only requests without a cassette; from a clean tree, stops at the day's limit, refuses while the worker runs (never in CI)"},
		{name: "workflow-dev-half", args: "[single|loop|both]", group: groupGo, run: workflowDevHalf,
			help: "Run every seeded dev claim through the API, outbox and workflow on a replay client and compare each with the end-to-end eval (stack up, app and otel-lgtm stopped)"},
		{name: "workflow-review", args: "[-export]", group: groupGo, run: workflowReview,
			help: "Take seeded-surgery-implant-03 through the workflow, an override, version 2 and its approval to decided, two claims on one year through balance_changed, and a claim asked for a missing file (resubmitted, and left to its deadline), on a replay client and policy years of their own; -export writes the histories not yet exported, from a clean tree (stack up, app stopped)"},
		{name: "eval-extraction", args: "[flags]", group: groupGo, run: evalExtraction,
			help: "Run the extraction eval and write its report (replay by default; --check compares with the latest report, --mode record or live passes GEMINI_API_KEY from .env)"},

		{name: "images", group: groupApp, run: compose("--profile", "app", "build"),
			help: "Build the api, relay and worker images"},
		{name: "app", group: groupApp, run: app,
			help: "Build and start the api, relay, worker and web containers, and let the page upload to the bucket"},
		{name: "web", group: groupApp, run: web,
			help: "Start the web page on " + webOrigin + " (npm ci and Vite in the pinned Node image), with the bucket's CORS"},
		{name: "web-cors", group: groupApp, run: bucketCORS,
			help: "Let the web page's origin PUT presigned uploads to the bucket (app and web run it; safe to re-run)"},
		{name: "web-gen", group: groupApp, run: inNode(npmCI + " && npm run gen"),
			help: "Regenerate web/src/api/schema.ts from api/openapi.yaml, in the pinned Node image"},
		{name: "web-build", group: groupApp, run: inNode(npmCI + " && npm run build"),
			help: "Type-check and build the web page into web/dist, in the pinned Node image"},
		{name: "web-check", group: groupApp, run: inNode(webCheckScript),
			help: "From a fresh npm ci: fail if the web types differ from the contract, then type-check and build (CI runs it)"},
		{name: "web-test", group: groupApp, run: webTest,
			help: "Drive a seeded packet through the page to in_review, then the review desk's override and approval to decided, in Playwright's image, the worker keyless in single mode and the model queue replayed (no live call)"},
		{name: "demo", args: "[-replay]", group: groupApp, run: demo,
			help: "Record the demo: seeded-medical-09 through the page to in_review with the worker live, video in out/demo/ (-replay: keyless, from the cassettes)"},
		{name: "token", args: "[role] [subject]", group: groupApp, run: token,
			help: "Print a 12-hour bearer token for calling the API (role: submitter, reviewer or admin)"},

		{name: "help", run: help, help: "List the tasks"},
	}
}

func main() {
	if err := mainErr(os.Args[1:]); err != nil {
		var code exitCode
		if errors.As(err, &code) {
			os.Exit(int(code))
		}
		fmt.Fprintln(os.Stderr, "dev:", err)
		os.Exit(1)
	}
}

func mainErr(argv []string) error {
	if len(argv) == 0 {
		_ = help(context.Background(), nil)
		return exitCode(2)
	}
	t, err := lookup(argv[0], argv[1:])
	if err != nil {
		return err
	}
	if t.name != "help" {
		if err := chdirRoot(); err != nil {
			return err
		}
	}
	// Ctrl+C reaches the child process straight from the terminal. Catching it
	// here keeps this process alive until the child has exited and passes its
	// exit code on.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	return t.run(context.Background(), argv[1:])
}

// lookup finds the named task and checks that it accepts the arguments given.
func lookup(name string, args []string) (task, error) {
	for _, t := range tasks() {
		if t.name != name {
			continue
		}
		if t.args == "" && len(args) > 0 {
			return task{}, fmt.Errorf("%s takes no arguments", name)
		}
		return t, nil
	}
	return task{}, fmt.Errorf("unknown task %q; run `go run ./cmd/dev help` to list them", name)
}

func help(_ context.Context, _ []string) error {
	w := os.Stdout
	fmt.Fprintln(w, "Usage: go run ./cmd/dev <task> [arguments]")
	group := ""
	for _, t := range tasks() {
		if t.group == "" {
			continue
		}
		if t.group != group {
			group = t.group
			fmt.Fprintf(w, "\n%s\n", group)
		}
		name := t.name
		if t.args != "" {
			name += " " + t.args
		}
		fmt.Fprintf(w, "  %-36s %s\n", name, t.help)
	}
	return nil
}

// The app profile's services (api, relay, worker and web) exist for Compose only with
// --profile app: without it, `down` leaves them running, still holding the stack's network,
// and `ps` doesn't list them (week 6, session 3).
var (
	downArgs  = []string{"--profile", "app", "down"}
	resetArgs = []string{"--profile", "app", "down", "--volumes", "--remove-orphans"}
	psArgs    = []string{"--profile", "app", "ps"}
)

// compose returns a task that runs `docker compose` with these arguments,
// followed by any the developer adds.
func compose(args ...string) runFunc {
	return func(ctx context.Context, extra []string) error {
		return composeIn(ctx, nil, append(append([]string{}, args...), extra...)...)
	}
}

// composeIn runs `docker compose` with stdin connected to in. compose.yaml
// requires the values in .env, so every Compose task creates it first.
func composeIn(ctx context.Context, in io.Reader, args ...string) error {
	if err := ensureEnv(); err != nil {
		return err
	}
	return run(ctx, in, "docker", append([]string{"compose"}, args...)...)
}

func migrate(ctx context.Context, args []string) error {
	if len(args) == 0 {
		args = []string{"up"}
	}
	// Migration 000009 grants to claims_dashboard, so the role comes first: a migration that
	// failed for want of it would leave the database marked dirty.
	if err := ensureDashboardRole(ctx, nil); err != nil {
		return err
	}
	return composeIn(ctx, nil, append([]string{"run", "--rm", "migrate"}, args...)...)
}

// dashboardRoleArgs runs db/init/dashboard/role.sql inside the Postgres container, as the
// superuser over its socket. The script reads CLAIMS_DASHBOARD_PASSWORD from the container's
// environment, so no password is on a command line.
var dashboardRoleArgs = []string{"exec", "-T", "postgres", "psql", "-X", "-q", "-U", "postgres", "-d", "postgres",
	"-f", "/docker-entrypoint-initdb.d/dashboard/role.sql"}

// ensureDashboardRole creates claims_dashboard, or brings its password up to date, on a volume
// that existed before the role did (ADR 0027). It starts Postgres first, which also recreates a
// container made before compose.yaml passed it the password.
func ensureDashboardRole(ctx context.Context, _ []string) error {
	if err := composeIn(ctx, nil, "up", "--detach", "--wait", "postgres"); err != nil {
		return err
	}
	return composeIn(ctx, nil, dashboardRoleArgs...)
}

// seed loads dev.sql, then scenarios.sql: the dev half's policies, members and hospitals,
// written by `go run ./cmd/datagen seed`. Both are safe to re-run.
func seed(ctx context.Context, _ []string) error {
	for _, name := range []string{"dev.sql", "scenarios.sql"} {
		sql, err := readLF(filepath.Join("db", "seed", name))
		if err != nil {
			return err
		}
		if err := composeIn(ctx, sql, "exec", "-T", "postgres", "psql", "-X", "-q", "-v", "ON_ERROR_STOP=1", ownerDSN); err != nil {
			return err
		}
	}
	return nil
}

func dbCheck(ctx context.Context, _ []string) error {
	script, err := readLF(filepath.Join("scripts", "db-check.sh"))
	if err != nil {
		return err
	}
	return composeIn(ctx, script, "exec", "-T", "postgres", "sh", "-s")
}

func psql(ctx context.Context, _ []string) error {
	return composeIn(ctx, os.Stdin, "exec", "postgres", "psql", appDSN)
}

// goTool returns a task that runs the go command with these arguments.
func goTool(args ...string) runFunc {
	return func(ctx context.Context, _ []string) error {
		return run(ctx, nil, "go", args...)
	}
}

func test(ctx context.Context, args []string) error {
	goArgs := []string{"test", "-count=1"}
	if raceSupported(ctx) {
		goArgs = append(goArgs, "-race")
	} else {
		fmt.Fprintln(os.Stderr, "note: the race detector needs cgo and a C compiler, which this machine lacks, so the tests run without -race. CI runs them with it.")
	}
	if len(args) == 0 {
		args = []string{"./..."}
	}
	args, err := withDefaultParallelism(args, os.Getenv(testParallelVar))
	if err != nil {
		return err
	}
	if err := useLocalStack(ctx); err != nil {
		return err
	}
	return run(ctx, nil, "go", append(goArgs, args...)...)
}

// testParallelVar names the environment variable that sets how many packages
// `dev test` and `dev check` run at once. `dev check` takes no arguments, so
// the variable is the way to change it there; `dev test -p N` also works.
const testParallelVar = "DEV_TEST_PARALLEL"

// defaultTestParallel is how many test binaries `go test` links and runs at
// once. At the default (one per CPU) the full suite runs this 8 GB machine out
// of memory while linking, and the load makes timing-sensitive tests flake. CI
// runs `go test` directly and keeps its own setting.
const defaultTestParallel = "2"

// withDefaultParallelism adds `-p N` to go test's arguments unless they already
// carry one, taking N from fromEnv (the value of DEV_TEST_PARALLEL) or, when
// that's empty, from defaultTestParallel. Arguments after -args belong to the
// test binary and aren't read.
func withDefaultParallelism(args []string, fromEnv string) ([]string, error) {
	for _, a := range args {
		if a == "-args" || a == "--args" {
			break
		}
		if a == "-p" || a == "--p" || strings.HasPrefix(a, "-p=") || strings.HasPrefix(a, "--p=") {
			return args, nil
		}
	}
	n := defaultTestParallel
	if fromEnv != "" {
		v, err := strconv.Atoi(fromEnv)
		if err != nil || v < 1 {
			return nil, fmt.Errorf("%s must be a positive whole number, not %q", testParallelVar, fromEnv)
		}
		n = strconv.Itoa(v)
	}
	return append([]string{"-p", n}, args...), nil
}

// raceSupported reports whether `go test -race` can work here: it needs cgo,
// and so a C compiler, which Windows machines often lack.
func raceSupported(ctx context.Context) bool {
	out, err := exec.CommandContext(ctx, "go", "env", "CGO_ENABLED", "CC").Output()
	if err != nil {
		return false
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 || fields[0] != "1" {
		return false
	}
	_, err = exec.LookPath(fields[1])
	return err == nil
}

func lintGo(ctx context.Context, _ []string) error { return golangci(ctx, "run") }

func fmtGo(ctx context.Context, _ []string) error { return golangci(ctx, "fmt") }

// golangci runs golangci-lint. It uses an installed binary of the pinned version
// on macOS and Linux, and the pinned Docker image otherwise. Windows always uses
// the image, which lints with the same Linux paths as CI.
func golangci(ctx context.Context, args ...string) error {
	if runtime.GOOS != "windows" && localGolangciMatches(ctx) {
		return run(ctx, nil, "golangci-lint", args...)
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	docker := []string{
		"run", "--rm",
		"--mount", "type=bind,source=" + root + ",target=/src",
		"--mount", "type=volume,source=claims-agent-go-mod,target=/go/pkg/mod",
		"--mount", "type=volume,source=claims-agent-go-cache,target=/root/.cache",
		"--workdir", "/src",
		"--env", "GOTOOLCHAIN=auto",
		golangciImage, "golangci-lint",
	}
	return run(ctx, nil, "docker", append(docker, args...)...)
}

func localGolangciMatches(ctx context.Context) bool {
	if _, err := exec.LookPath("golangci-lint"); err != nil {
		return false
	}
	out, err := exec.CommandContext(ctx, "golangci-lint", "version").Output()
	return err == nil && strings.Contains(string(out), "version "+golangciLint)
}

// lintAPI lints the contract with the pinned Redocly image, so Node.js isn't needed.
func lintAPI(ctx context.Context, _ []string) error {
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	return run(ctx, nil, "docker", "run", "--rm",
		"--mount", "type=bind,source="+root+",target=/spec,readonly",
		"--workdir", "/spec",
		redoclyImage, "lint", "api/openapi.yaml")
}

// inOrder returns a task that runs steps one after another and stops at the
// first failure.
func inOrder(steps ...runFunc) runFunc {
	return func(ctx context.Context, _ []string) error {
		for _, step := range steps {
			if err := step(ctx, nil); err != nil {
				return err
			}
		}
		return nil
	}
}

// exitCode carries a child process's exit status back to main.
type exitCode int

func (c exitCode) Error() string { return fmt.Sprintf("exit status %d", int(c)) }

// run executes a program with this process's output, printing the command line
// first.
func run(ctx context.Context, in io.Reader, name string, args ...string) error {
	fmt.Fprintf(os.Stderr, "+ %s %s\n", name, strings.Join(args, " "))
	//nolint:gosec // G204: each program is fixed in this file, and arguments come from the developer's own command line.
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, os.Stdout, os.Stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &exitErr):
		return exitCode(exitErr.ExitCode())
	case errors.Is(err, exec.ErrNotFound):
		return fmt.Errorf("%s isn't installed or isn't on PATH", name)
	default:
		return err
	}
}

// ensureEnv creates .env from .env.example the first time, with LF line endings whatever
// the checkout uses. After that it appends any variable .env.example has gained since:
// Compose checks every variable compose.yaml requires, even for services it isn't starting.
// Values already in .env are never changed.
func ensureEnv() error {
	_, err := os.Stat(".env")
	switch {
	case errors.Is(err, fs.ErrNotExist):
		example, err := os.ReadFile(".env.example")
		if err != nil {
			return err
		}
		//nolint:gosec // G703: the path is the constant .env, and the content comes from this repository's .env.example.
		if err := os.WriteFile(".env", []byte(toLF(string(example))), 0o600); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "Created .env from .env.example. Its passwords are for local development only.")
		return nil
	case err != nil:
		return err
	}
	return addNewVariables()
}

// addNewVariables appends to .env each variable in .env.example that .env lacks.
func addNewVariables() error {
	example, err := os.ReadFile(".env.example")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	current, err := os.ReadFile(".env")
	if err != nil {
		return err
	}
	have := parseEnv(string(current))
	var lines, names []string
	for _, line := range strings.Split(toLF(string(example)), "\n") {
		line = strings.TrimSpace(line)
		name, _, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		if name = strings.TrimSpace(name); name == "" {
			continue
		}
		if _, ok := have[name]; ok {
			continue
		}
		have[name] = ""
		lines = append(lines, line)
		names = append(names, name)
	}
	if len(lines) == 0 {
		return nil
	}
	content := toLF(string(current))
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	content += "\n# Added from .env.example by the dev tool.\n" + strings.Join(lines, "\n") + "\n"
	//nolint:gosec // G703: the path is the constant .env, and the added lines come from this repository's .env.example.
	if err := os.WriteFile(".env", []byte(content), 0o600); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Added %s to .env from .env.example.\n", strings.Join(names, ", "))
	return nil
}

// readLF reads a file for a Linux container. A Windows checkout may have CRLF
// line endings, which would break a shell script, so they become LF.
func readLF(path string) (io.Reader, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return strings.NewReader(toLF(string(data))), nil
}

func toLF(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

// chdirRoot moves to the repository root, so tasks work from any subfolder.
func chdirRoot() error {
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	root, err := findRoot(dir)
	if err != nil {
		return err
	}
	return os.Chdir(root)
}

// findRoot returns the nearest folder, from dir upwards, that holds both
// go.mod and compose.yaml.
func findRoot(dir string) (string, error) {
	for {
		if isFile(filepath.Join(dir, "go.mod")) && isFile(filepath.Join(dir, "compose.yaml")) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("run this inside the claims-agent repository: no folder above here holds go.mod and compose.yaml")
		}
		dir = parent
	}
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
