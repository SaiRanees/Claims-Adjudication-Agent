package api_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/endtoend"
	evalext "github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/agent"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/pipeline"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/workflow"
)

// M3's gate (docs/plan/week-6.md, session 4): every seeded dev claim goes through the public
// API, the outbox and ClaimWorkflow to in_review, one at a time, on a replay client over the
// committed cassettes, and each claim's stored adjudication, lines and reasons are the
// end-to-end eval's for that packet in the same agent mode.
//
// It runs only when devHalfVar names the modes (single, loop or both): it takes tens of
// minutes, so neither `dev check` nor CI runs it. Run it with the stack up and otel-lgtm
// stopped, and nothing else on the claims queue (`dev app` stopped):
//
//	TEST_DEV_HALF=both go run ./cmd/dev test -timeout 4h -run TestTheDevHalfThroughTheWorkflow ./internal/api
//
// devHalfClaimsVar can name the packets to run, comma-separated, for a trial. With
// TEST_EXPORT_HISTORIES set, on a clean tree, it exports the histories the replay test reads
// (ADR 0023): see exportedClaims.
const (
	devHalfVar       = "TEST_DEV_HALF"
	devHalfClaimsVar = "TEST_DEV_HALF_CLAIMS"
)

// exportedClaims are the claims whose histories the export run writes, in each mode: one of each
// claim type, a claim the engine can't run (golden-15, no stay) and an inferred stay (golden-16).
var exportedClaims = []string{
	"seeded-accident-ambulance-02", "seeded-cataract-day-care-01", "seeded-icu-step-down-03",
	"seeded-long-pharmacy-02", "seeded-medical-01", "seeded-surgery-implant-03",
	"golden-15-no-room-charge", "golden-16-undated-line",
}

func TestTheDevHalfThroughTheWorkflow(t *testing.T) {
	var modes []string
	switch v := os.Getenv(devHalfVar); v {
	case "":
		t.Skipf("set %s to single, loop or both to run the dev half through the workflow", devHalfVar)
	case "both":
		modes = []string{pipeline.AgentModeSingle, pipeline.AgentModeLoop}
	case pipeline.AgentModeSingle, pipeline.AgentModeLoop:
		modes = []string{v}
	default:
		t.Fatalf("%s=%q: want single, loop or both", devHalfVar, v)
	}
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
	report, reportPath, err := endtoend.LatestReport("../../evals/reports/endtoend")
	if err != nil {
		t.Fatal(err)
	}
	historyExporter(t) // an export run refuses a dirty tree before anything runs
	specs := devHalfSpecs(t)

	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			var evalPDFium *documents.PDFium
			s := newStackWith(t, func(a *uploadAPI, pdfium *documents.PDFium) (workflow.Steps, *workflow.ModelActivities) {
				evalPDFium = pdfium
				store := claims.NewStore(a.pool)
				steps := &pipeline.Pipeline{Store: store, Objects: a.objects, PDFium: pdfium, Config: cfg, AgentMode: mode, DocumentsWait: stackDocumentsWait}
				x := &pipeline.Extractor{Store: store, Objects: a.objects, Config: cfg, Model: replay}
				return steps, &workflow.ModelActivities{
					Classifier: &pipeline.Classifier{Store: store, Objects: a.objects, Config: cfg, Model: replay},
					Extractor:  x, Lines: x, Loop: x,
				}
			})
			perClaim := map[string]endtoend.ClaimLine{}
			for _, l := range report.Metrics.Modes[mode].PerClaim {
				perClaim[l.Packet] = l
			}
			var seeded, skipped []string
			for _, spec := range specs {
				if !memberSeeded(t, s, spec.ID) {
					skipped = append(skipped, spec.ID)
					continue
				}
				seeded = append(seeded, spec.ID)
			}
			// Every dev claim is seeded: golden-07's earlier use is an opening ledger entry (session 6).
			if len(skipped) > 0 {
				t.Errorf("dev claims with no seeded member %v, want none; run go run ./cmd/dev seed", skipped)
			}
			passed := 0
			for _, spec := range specs {
				if !slices.Contains(seeded, spec.ID) {
					continue
				}
				ok := t.Run(spec.ID, func(t *testing.T) {
					devHalfClaim(t, s, evalPDFium, replay, cfg, mode, spec, perClaim[spec.ID])
				})
				if ok {
					passed++
				}
			}
			t.Logf("%s mode: %d of %d seeded dev claims reached in_review with the eval's adjudication, lines and reasons (report %s)",
				mode, passed, len(seeded), filepath.Base(reportPath))
		})
	}
}

// devHalfSpecs are the dev half's specs in scenario order, or the ones devHalfClaimsVar names.
func devHalfSpecs(t *testing.T) []datagen.Spec {
	t.Helper()
	in, err := evalext.HalfScenarios(evalext.HalfDev, false)
	if err != nil {
		t.Fatal(err)
	}
	only := map[string]bool{}
	if v := os.Getenv(devHalfClaimsVar); v != "" {
		for _, id := range strings.Split(v, ",") {
			if !in[strings.TrimSpace(id)] {
				t.Fatalf("%s names %q, which isn't in the dev half", devHalfClaimsVar, id)
			}
			only[strings.TrimSpace(id)] = true
		}
	}
	all, err := evalext.Specs()
	if err != nil {
		t.Fatal(err)
	}
	var out []datagen.Spec
	for _, sp := range all {
		if in[sp.ID] && (len(only) == 0 || only[sp.ID]) {
			out = append(out, sp)
		}
	}
	slices.SortFunc(out, func(a, b datagen.Spec) int { return strings.Compare(a.ID, b.ID) })
	if len(only) == 0 && len(out) != len(in) {
		t.Fatalf("%d dev-half scenarios, %d specs", len(in), len(out))
	}
	return out
}

func memberSeeded(t *testing.T, s *stack, scenario string) bool {
	t.Helper()
	var n int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM members WHERE id = $1`, datagen.MemberID(scenario)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

// devHalfClaim takes one claim through the stack and compares it with the eval's run of the same
// packet in the same mode, then with the committed report's line for it.
func devHalfClaim(t *testing.T, s *stack, pdfium *documents.PDFium, replay *llm.Client, cfg llm.Config, mode string,
	spec datagen.Spec, reported endtoend.ClaimLine) {
	ctx := context.Background()
	want := evalClaim(t, pdfium, replay, cfg, mode, spec)

	packet, err := datagen.Render(spec)
	if err != nil {
		t.Fatal(err)
	}
	claimID := submitThroughAPI(t, s, spec, packet)
	waitForReview(t, s.temporal, claimID, 5*time.Minute)
	if got := queryStrings(t, s, `SELECT status FROM claims WHERE id = $1`, claimID); fmt.Sprint(got) != "[in_review]" {
		t.Errorf("the claim is %v, want in_review", got)
	}
	reasons := want.Outcome.Reasons
	if reasons == nil {
		reasons = []string{}
	}
	if got := queryStrings(t, s, `SELECT array_to_string(reason_codes, ' ') FROM review_tasks WHERE claim_id = $1`, claimID); fmt.Sprint(got) !=
		fmt.Sprintf("[%s]", strings.Join(reasons, " ")) {
		t.Errorf("review task reasons %v, want the eval's %v", got, reasons)
	}
	o := want.Outcome
	if o.Result == nil {
		if got := queryStrings(t, s, `SELECT count(*)::text FROM adjudications WHERE claim_id = $1`, claimID); fmt.Sprint(got) != "[0]" {
			t.Errorf("adjudications %v, want none: the eval doesn't compute this claim", got)
		}
	} else {
		var cls jobs.Classification
		if want.Classification != nil {
			cls = *want.Classification
		}
		wantRow, err := pipeline.AdjudicationRowOf(uuid.Nil, want.Draft.Input.Claim.ClaimedPaise, cls, o)
		if err != nil {
			t.Fatal(err)
		}
		adj, err := claims.NewStore(s.pool).LatestAdjudication(ctx, claimID)
		if err != nil {
			t.Fatalf("the eval computes this claim, but the workflow stored no adjudication: %v", err)
		}
		if adj.Version != 1 || adj.PayablePaise != wantRow.PayablePaise || adj.BilledPaise != wantRow.BilledPaise ||
			adj.ClaimedPaise != wantRow.ClaimedPaise || adj.RulePack != wantRow.RulePack || fmt.Sprint(adj.Reasons) != fmt.Sprint(reasons) {
			t.Errorf("adjudication v%d claimed %d billed %d payable %d pack %s reasons %v;\nwant v1, %d, %d, %d, %s, %v",
				adj.Version, adj.ClaimedPaise, adj.BilledPaise, adj.PayablePaise, adj.RulePack, adj.Reasons,
				wantRow.ClaimedPaise, wantRow.BilledPaise, wantRow.PayablePaise, wantRow.RulePack, reasons)
		}
		var wantLines []string
		for _, l := range wantRow.Lines {
			wantLines = append(wantLines, fmt.Sprintf("%s %s %s %s %s %d %d", l.Label, l.Category, orDash(l.ItemList), orDash(l.Treatment), orDash(l.Eye),
				l.BilledPaise, l.PayablePaise))
		}
		slices.Sort(wantLines)
		gotLines := queryStrings(t, s, `
			SELECT li.label || ' ' || al.category || ' ' || coalesce(al.item_list, '-') || ' ' || coalesce(al.treatment, '-') || ' ' ||
				coalesce(al.eye, '-') || ' ' || al.billed_paise || ' ' || al.payable_paise
			FROM adjudication_lines al JOIN line_items li ON li.id = al.line_item_id
			WHERE al.adjudication_id = $1 ORDER BY 1`, adj.ID)
		if !slices.Equal(gotLines, wantLines) {
			t.Errorf("adjudication lines\n got %q\nwant %q", gotLines, wantLines)
		}
	}
	// The eval that ran here is the one the committed report holds.
	if reported.Packet != spec.ID || reported.Computed != (o.Result != nil) || fmt.Sprint(reported.Reasons) != fmt.Sprint(reasons) {
		t.Errorf("the committed report has %s computed %v reasons %v; this run's eval computed %v with %v",
			reported.Packet, reported.Computed, reported.Reasons, o.Result != nil, reasons)
	}
	payable := "not computed"
	if o.Result != nil {
		payable = fmt.Sprintf("payable %d", o.Result.Payable)
	}
	t.Logf("%s %s: in_review, %s, reasons %v", mode, spec.ID, payable, reasons)
	if slices.Contains(exportedClaims, spec.ID) {
		exportHistory(t, s, claimID, mode+"-"+spec.ID)
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// evalClaim is the end-to-end eval's run of one packet in one mode: the same functions
// evalrunner endtoend runs over the dev half (extraction, the mode's classification, then the
// engine and routing on the truth's cover), from the same cassettes.
func evalClaim(t *testing.T, pdfium *documents.PDFium, replay *llm.Client, cfg llm.Config, mode string, spec datagen.Spec) evalext.ClaimAdjudication {
	t.Helper()
	ctx := context.Background()
	group := evalext.GroupSeeded
	if strings.HasPrefix(spec.ID, "golden-") {
		group = evalext.GroupGolden
	}
	pk, err := evalext.PrepareSpec(ctx, pdfium, spec, group)
	if err != nil {
		t.Fatal(err)
	}
	packets := []evalext.Packet{pk}
	res, err := evalext.Evaluate(ctx, replay, cfg, &evalext.CallLog{}, packets)
	if err != nil {
		t.Fatal(err)
	}
	// Only the worker's jobs count, as in the end-to-end eval: a compare variant (another model
	// on a job, recorded on a slice of bills only) is no part of either path.
	for _, m := range res.Metrics.Misses {
		if j, ok := cfg.Jobs[m.Job]; ok && j.Model == m.Model {
			t.Fatalf("the eval's own replay of %s misses a %s request on %s", spec.ID, m.Job, m.Model)
		}
	}
	answers := evalext.SingleAnswers(res)
	if mode == pipeline.AgentModeLoop {
		vocab, _, err := evalext.ClassifierVocabulary()
		if err != nil {
			t.Fatal(err)
		}
		items, err := evalext.ClassifierItems(res.Drafts, packets, vocab)
		if err != nil {
			t.Fatal(err)
		}
		loops, err := evalext.LoopItems(items)
		if err != nil {
			t.Fatal(err)
		}
		ev, err := evalext.RunLoops(ctx, replay, cfg, loops, agent.DefaultLimits)
		if err != nil {
			t.Fatal(err)
		}
		if len(ev.Misses) > 0 {
			t.Fatalf("the eval's own replay of %s's loop has %d misses", spec.ID, len(ev.Misses))
		}
		answers = evalext.LoopAnswers(ev)
	}
	rcfg, err := review.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	all, err := evalext.AdjudicateMode(res, packets, rcfg, answers)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 {
		t.Fatalf("the eval adjudicated %d claims for one packet", len(all))
	}
	return all[0]
}

var (
	exporterOnce sync.Once
	exporter     *workflow.HistoryExporter
	exporterErr  error
)

// exportHistory writes the claim's completed workflow history as name through the export helper
// when TEST_EXPORT_HISTORIES is set (ADR 0023), and does nothing otherwise. The tree must be
// clean when the first history of the run is written. A history already committed under the
// name is kept as it is, never written again (rule 10), so an export run adds only the missing.
func exportHistory(t *testing.T, s *stack, claimID uuid.UUID, name string) {
	t.Helper()
	e := historyExporter(t)
	if e == nil {
		return
	}
	path, err := e.Export(context.Background(), s.temporal, "claim-"+claimID.String(), name)
	if errors.Is(err, workflow.ErrHistoryExists) {
		t.Logf("%s is already exported; kept as it is", name)
		return
	}
	if err != nil {
		t.Errorf("exporting %s: %v", name, err)
		return
	}
	t.Logf("exported %s", filepath.ToSlash(path))
}

// historyExporter is the run's export helper, or nil when TEST_EXPORT_HISTORIES isn't set. The
// first call checks that the tree is clean; a test that exports calls it before it starts, so an
// export run on a dirty tree stops at once.
func historyExporter(t *testing.T) *workflow.HistoryExporter {
	t.Helper()
	exporterOnce.Do(func() {
		exporter, exporterErr = workflow.NewHistoryExporter(context.Background(), filepath.Join("..", ".."))
	})
	if exporterErr != nil {
		t.Fatal(exporterErr)
	}
	return exporter
}
