package api_test

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/worker"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/api"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/pipeline"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/workflow"
)

// demoScenario is the demo's packet, chosen by the rule in docs/plan/week-5.md ("Decide first"
// item 14) before any live result: the first of week 4's six new dev packets in split order that
// no acceptance test has used and whose end-to-end run computes with no incomplete_packet reason.
// The end-to-end report on 5b1fde0 confirms it computes, exact, in both modes.
const demoScenario = "seeded-medical-09"

// TestTheDemo is week 5's demo (session 7), run only by `go run ./cmd/dev demo`: with `dev app`
// up, Playwright in its pinned image fills the page's form for seeded-medical-09, uploads its
// files, submits and watches the claim to in_review, with video on. The video lands in
// out/demo/, which git ignores. The worker runs live in the agent mode compose.yaml gives it and
// writes no cassette; with TEST_DEMO_REPLAY set (`dev demo -replay`) the worker is keyless and
// this test serves the model queue from the committed cassettes instead, a rehearsal that makes
// no live call. The bearer token reaches the browser through the environment only, into a
// masked field; no trace or screenshot is kept, and nothing here prints the token or an upload
// URL.
func TestTheDemo(t *testing.T) {
	if os.Getenv("TEST_WEB_DEMO") == "" {
		t.Skip("run by go run ./cmd/dev demo, with dev app and the web page up")
	}
	token, image := os.Getenv("TEST_WEB_TOKEN"), os.Getenv("TEST_PLAYWRIGHT_IMAGE")
	if token == "" || image == "" {
		t.Fatal("TEST_WEB_TOKEN and TEST_PLAYWRIGHT_IMAGE must be set (go run ./cmd/dev demo sets them)")
	}
	replay := os.Getenv("TEST_DEMO_REPLAY") != ""
	a := newUploadAPI(t, api.NewRateLimiter(1000, time.Millisecond, time.Now))
	ctx := context.Background()
	var members int
	if err := a.pool.QueryRow(ctx, `SELECT count(*) FROM members WHERE id = $1`, datagen.MemberID(demoScenario)).Scan(&members); err != nil {
		t.Fatal(err)
	}
	if members != 1 {
		t.Fatal("the scenario seed isn't loaded: run go run ./cmd/dev seed")
	}

	if replay {
		cfg, err := llm.DefaultConfig()
		if err != nil {
			t.Fatal(err)
		}
		client, err := llm.NewClient(llm.Options{
			Mode: llm.ModeReplay, Cassettes: llm.NewCassetteStore("../../evals/extraction/cassettes"), Config: cfg,
		})
		if err != nil {
			t.Fatal(err)
		}
		quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
		tc, err := platform.DialTemporal(ctx, platform.TemporalConfig{Address: os.Getenv("TEST_TEMPORAL_ADDRESS"), Namespace: "claims"}, quiet)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tc.Close)
		store := claims.NewStore(a.pool)
		x := &pipeline.Extractor{Store: store, Objects: a.objects, Config: cfg, Model: client}
		mw := worker.New(tc, workflow.ModelTaskQueue(workflow.TaskQueue), worker.Options{})
		workflow.RegisterModel(mw, &workflow.ModelActivities{
			Classifier: &pipeline.Classifier{Store: store, Objects: a.objects, Config: cfg, Model: client},
			Extractor:  x, Lines: x, Loop: x,
		})
		if err := mw.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(mw.Stop)
	}

	// The packet and the form's values, where the browser's container can read them, and the
	// folder Playwright writes the video to.
	specs, err := datagen.LoadSpecs(os.DirFS("../../evals/extraction/scenarios"))
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(specs, func(s datagen.Spec) bool { return s.ID == demoScenario })
	if i < 0 {
		t.Fatalf("no spec for %s", demoScenario)
	}
	packet, err := datagen.Render(specs[i])
	if err != nil {
		t.Fatal(err)
	}
	values, err := datagen.ClaimValuesOf(specs[i], packet)
	if err != nil {
		t.Fatal(err)
	}
	out, err := filepath.Abs(filepath.Join("..", "..", "out", "demo"))
	if err != nil {
		t.Fatal(err)
	}
	dir, videos := filepath.Join(out, "packet"), filepath.Join(out, "playwright")
	for _, d := range []string{dir, videos} {
		if err := os.RemoveAll(d); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range packet.Files {
		if err := os.WriteFile(filepath.Join(dir, f.Name), f.Data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	vb, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "claim.json"), vb, 0o600); err != nil {
		t.Fatal(err)
	}
	web, err := filepath.Abs(filepath.Join("..", "..", "web"))
	if err != nil {
		t.Fatal(err)
	}

	run, cancel := context.WithTimeout(ctx, 40*time.Minute)
	defer cancel()
	//nolint:gosec // G204: the image comes from cmd/dev's pinned constant, the paths from this test.
	cmd := exec.CommandContext(run, "docker", "run", "--rm", "--network", "claims-agent_default",
		"--mount", "type=bind,source="+web+",target=/src/web",
		"--mount", "type=volume,source=claims-agent-web-e2e-node-modules,target=/src/web/node_modules",
		"--mount", "type=bind,source="+dir+",target=/packet",
		"--mount", "type=bind,source="+videos+",target=/demo-out",
		"--workdir", "/src/web", "--env", "TOKEN", "--env", "PACKET_DIR=/packet",
		"--env", "npm_config_update_notifier=false", "--env", "CI=1",
		image, "sh", "-ec", "npm ci --no-audit --no-fund && npx playwright test --config playwright.demo.config.mjs")
	cmd.Env = append(os.Environ(), "TOKEN="+token)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("the demo's browser run failed: %v", err)
	}

	rb, err := os.ReadFile(filepath.Join(dir, "result.json"))
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		ClaimID uuid.UUID `json:"claimId"`
	}
	if err := json.Unmarshal(rb, &result); err != nil {
		t.Fatal(err)
	}
	var status string
	var adjudications, tasks, calls, runs int
	if err := a.pool.QueryRow(ctx, `
		SELECT c.status,
		       (SELECT count(*) FROM adjudications WHERE claim_id = c.id),
		       (SELECT count(*) FROM review_tasks WHERE claim_id = c.id),
		       (SELECT count(*) FROM model_calls WHERE claim_id = c.id),
		       (SELECT count(*) FROM agent_runs WHERE claim_id = c.id)
		FROM claims c WHERE c.id = $1`, result.ClaimID).Scan(&status, &adjudications, &tasks, &calls, &runs); err != nil {
		t.Fatal(err)
	}
	if status != string(claims.StatusInReview) || tasks != 1 {
		t.Errorf("claim %s is %s with %d review tasks, want in_review and 1", result.ClaimID, status, tasks)
	}
	mode := pipeline.AgentModeSingle
	if runs > 0 {
		mode = pipeline.AgentModeLoop
	}
	how := "live"
	if replay {
		how = "replayed from the committed cassettes"
	}
	t.Logf("claim %s: %s, %d adjudication, agent mode %s, %d model calls %s", result.ClaimID, status, adjudications, mode, calls, how)

	// The video: one per test, under Playwright's output folder. Copy it to a stable name.
	var video string
	if err := filepath.WalkDir(videos, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".webm") {
			video = p
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if video == "" {
		t.Fatal("Playwright wrote no video")
	}
	name := demoScenario + ".webm"
	if replay {
		name = demoScenario + "-rehearsal.webm"
	}
	b, err := os.ReadFile(video)
	if err != nil {
		t.Fatal(err)
	}
	//nolint:gosec // G703: out is this test's own out/demo folder and name one of two constants.
	if err := os.WriteFile(filepath.Join(out, name), b, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Logf("the video: out/demo/%s (%d bytes)", name, len(b))
}
