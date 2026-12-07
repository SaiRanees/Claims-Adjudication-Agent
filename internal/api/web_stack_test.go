package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/worker"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/api"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/pipeline"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/workflow"
)

// TestThePageTakesAPacketToReview is the web page's done-when (week 5, session 4, and week 6,
// session 7), run only by `go run ./cmd/dev web-test`: with `dev app` up (api, relay, worker and
// web) and the worker keyless in single mode, so it never polls the model queue, this test
// serves that queue (claims-model) from the committed cassettes in replay (ADR 0014: replay
// belongs to tests), and runs the Playwright tests in their pinned image. The browser fills the
// page's form for the scenario, uploads its files in order, submits, and watches the claim
// reach in_review with its reasons and adjudication. Then a reviewer, on the review desk,
// overrides the implant line's category, takes version 2 and approves it, and the claim is
// decided: the decision of the review acceptance test, through the page. No live model call is
// possible: a request with no cassette is a miss, which fails the claim.
//
// The claim's member has a policy year of the run's own (freshCover), so the run's ledger entry
// never spends the scenario's seeded year.
func TestThePageTakesAPacketToReview(t *testing.T) {
	if os.Getenv("TEST_WEB_E2E") == "" {
		t.Skip("run by go run ./cmd/dev web-test, with dev app and the web page up")
	}
	token, reviewer, image := os.Getenv("TEST_WEB_TOKEN"), os.Getenv("TEST_WEB_REVIEWER_TOKEN"), os.Getenv("TEST_PLAYWRIGHT_IMAGE")
	if token == "" || reviewer == "" || image == "" {
		t.Fatal("TEST_WEB_TOKEN, TEST_WEB_REVIEWER_TOKEN and TEST_PLAYWRIGHT_IMAGE must be set (go run ./cmd/dev web-test sets them)")
	}
	a := newUploadAPI(t, api.NewRateLimiter(1000, time.Millisecond, time.Now))
	ctx := context.Background()
	const scenario = uploadScenario
	var members int
	if err := a.pool.QueryRow(ctx, `SELECT count(*) FROM members WHERE id = $1`, datagen.MemberID(scenario)).Scan(&members); err != nil {
		t.Fatal(err)
	}
	if members != 1 {
		t.Fatal("the scenario seed isn't loaded: run go run ./cmd/dev seed")
	}

	// The model queue, in replay over the eval's committed cassettes.
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	replay, err := llm.NewClient(llm.Options{
		Mode: llm.ModeReplay, Cassettes: llm.NewCassetteStore("../../evals/extraction/cassettes"), Config: cfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	model := &countingModel{client: replay}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	tc, err := platform.DialTemporal(ctx, platform.TemporalConfig{Address: os.Getenv("TEST_TEMPORAL_ADDRESS"), Namespace: "claims"}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tc.Close)
	store := claims.NewStore(a.pool)
	extractor := &pipeline.Extractor{Store: store, Objects: a.objects, Config: cfg, Model: model}
	mw := worker.New(tc, workflow.ModelTaskQueue(workflow.TaskQueue), worker.Options{})
	workflow.RegisterModel(mw, &workflow.ModelActivities{
		Classifier: &pipeline.Classifier{Store: store, Objects: a.objects, Config: cfg, Model: model},
		Extractor:  extractor, Lines: extractor, Loop: extractor,
	})
	if err := mw.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mw.Stop)

	// The packet and the form's values, where the browser's container can read them.
	specs, err := datagen.LoadSpecs(os.DirFS("../../evals/extraction/scenarios"))
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(specs, func(s datagen.Spec) bool { return s.ID == scenario })
	if i < 0 {
		t.Fatalf("no spec for %s", scenario)
	}
	packet, err := datagen.Render(specs[i])
	if err != nil {
		t.Fatal(err)
	}
	values, err := datagen.ClaimValuesOf(specs[i], packet)
	if err != nil {
		t.Fatal(err)
	}
	cover := newFreshCover(t, specs[i])
	values.MemberID = cover.Member.String()

	// What the review must come to: version 1 is the eval's single call, and version 2 the
	// engine's with the implant line's category overridden to road-ambulance.
	pdfium, err := documents.NewPDFium(documents.DefaultPDFiumConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pdfium.Close() })
	want := evalClaim(t, pdfium, replay, cfg, pipeline.AgentModeSingle, specs[i])
	if want.Outcome.Result == nil {
		t.Fatalf("the eval couldn't run the engine on %s", scenario)
	}
	wantV2 := withChanges(t, specs[i].Policy.WordingUIN, want, want.Cover,
		[]review.Change{{Label: lineLabel(t, want, "implants-devices"), Field: review.FieldCategory, Value: "road-ambulance"}})
	dir, err := filepath.Abs(filepath.Join("..", "..", "out", "web-test", scenario))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, f := range packet.Files {
		if err := os.WriteFile(filepath.Join(dir, f.Name), f.Data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The packet claims over ₹1 lakh and prints no KYC form, so the claim is asked for one (ADR
	// 0025): the file the page adds is another scenario's claim form, whose pages have cassettes.
	other, err := datagen.Render(specs[slices.IndexFunc(specs, func(s datagen.Spec) bool { return s.ID == documentsScenario })])
	if err != nil {
		t.Fatal(err)
	}
	added := other.FilesOfTypes(claimFormFile...)
	if len(added) != 1 {
		t.Fatalf("%s has %d files made of only %v, want 1", documentsScenario, len(added), claimFormFile)
	}
	addedName := "added-" + added[0].Name
	if err := os.WriteFile(filepath.Join(dir, addedName), added[0].Data, 0o600); err != nil {
		t.Fatal(err)
	}
	vb, err := json.Marshal(struct {
		datagen.ClaimValues
		AddedFile string `json:"addedFile"`
	}{values, addedName})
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

	// The browser, in Playwright's pinned image on the Compose network. The token reaches it
	// through the environment only; nothing prints it.
	run, cancel := context.WithTimeout(ctx, 40*time.Minute)
	defer cancel()
	//nolint:gosec // G204: the image comes from cmd/dev's pinned constant, the paths from this test.
	cmd := exec.CommandContext(run, "docker", "run", "--rm", "--network", "claims-agent_default",
		"--mount", "type=bind,source="+web+",target=/src/web",
		"--mount", "type=volume,source=claims-agent-web-e2e-node-modules,target=/src/web/node_modules",
		"--mount", "type=bind,source="+dir+",target=/packet",
		"--workdir", "/src/web", "--env", "TOKEN", "--env", "REVIEWER_TOKEN", "--env", "PACKET_DIR=/packet",
		"--env", "npm_config_update_notifier=false", "--env", "CI=1",
		image, "sh", "-ec", "npm ci --no-audit --no-fund && npx playwright test")
	cmd.Env = append(os.Environ(), "TOKEN="+token, "REVIEWER_TOKEN="+reviewer)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("the browser test failed: %v", err)
	}

	// What the browser saw, from the database: the claim is decided, version 1 paying the eval's
	// figure and version 2 the engine's on the override, each on its own task, with version 2's
	// one paid entry; and every model call was answered from a cassette.
	rb, err := os.ReadFile(filepath.Join(dir, "review.json"))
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
	var tasks int
	if err := a.pool.QueryRow(ctx, `
		SELECT c.status, (SELECT count(*) FROM review_tasks WHERE claim_id = c.id)
		FROM claims c WHERE c.id = $1`, result.ClaimID).Scan(&status, &tasks); err != nil {
		t.Fatal(err)
	}
	if status != string(claims.StatusDecided) || tasks != 2 {
		t.Errorf("claim %s is %s with %d review tasks, want decided and 2", result.ClaimID, status, tasks)
	}
	rows, err := a.pool.Query(ctx, `SELECT version, payable_paise FROM adjudications WHERE claim_id = $1 ORDER BY version`, result.ClaimID)
	if err != nil {
		t.Fatal(err)
	}
	payables, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (int64, error) {
		var v int32
		var p int64
		err := r.Scan(&v, &p)
		return p, err
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []int64{int64(want.Outcome.Result.Payable), int64(wantV2.Result.Payable)}; !slices.Equal(payables, want) {
		t.Errorf("the versions pay %v, want the eval's %d then the engine's %d on the override", payables, want[0], want[1])
	}
	var ledger string
	if err := a.pool.QueryRow(ctx, `SELECT string_agg(l.kind || ' ' || l.amount_paise || ' v' || a.version, ', ' ORDER BY l.kind)
		FROM ledger_entries l JOIN adjudications a ON a.id = l.adjudication_id WHERE l.claim_id = $1`, result.ClaimID).Scan(&ledger); err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("paid %d v2", wantV2.Result.Ledger.Paid); ledger != want {
		t.Errorf("the ledger holds %q, want %q", ledger, want)
	}
	if n := len(model.calls()); n == 0 {
		t.Error("the model queue answered nothing from the cassettes")
	} else {
		t.Logf("claim %s: decided through the review desk; version 1 pays %d, version 2 pays %d; %d model requests, every one answered from a committed cassette",
			result.ClaimID, payables[0], payables[len(payables)-1], n)
	}
}
