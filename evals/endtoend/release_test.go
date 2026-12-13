package endtoend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
)

// The release run's proofs (week 8, session 4), all at 0 calls: the path is run over the dev half,
// answered from the committed cassettes through a provider that never leaves the machine, into a
// store in a scratch folder. They show that it reproduces the dev figures, that a made daily limit
// followed by a resume asks only for what is missing, and that nothing is scored until the run is
// complete. The test half is never touched.

// The dev half's committed cassettes and the adversarial set's, relative to this package. Both hold
// an answer for the loop's first request, which is the same for every claim, recorded separately, so
// a proof answers each half from its own directory: a real release store holds one answer a hash.
var (
	mainCassettes = filepath.Join("..", "extraction", "cassettes")
	advCassettes  = filepath.Join("..", "extraction", "adversarial", "cassettes")
)

// committedProvider answers a request from the committed cassettes, as a model that has seen it
// before, and counts how often each request is asked. It fails any request they don't hold.
type committedProvider struct {
	dirs  []string
	mu    sync.Mutex
	asked map[string]int
	// unavailable are hashes it fails once with ErrUnavailable, a 503 that is not an answer.
	unavailable map[string]bool
}

func newCommittedProvider(dirs ...string) *committedProvider {
	if len(dirs) == 0 {
		dirs = []string{mainCassettes}
	}
	return &committedProvider{dirs: dirs, asked: map[string]int{}, unavailable: map[string]bool{}}
}

func (p *committedProvider) Name() string { return "gemini" }

func (p *committedProvider) Capabilities() llm.Capabilities {
	return llm.Capabilities{PDFInput: true, ImageInput: true, JSONSchemaOutput: true, StrictToolInputs: true,
		ThinkingLevels: []string{"minimal", "low", "medium", "high"}}
}

func (p *committedProvider) Generate(_ context.Context, req llm.Request) (llm.Response, error) {
	sum, err := llm.Summarize(req)
	if err != nil {
		return llm.Response{}, err
	}
	hash, err := sum.Hash()
	if err != nil {
		return llm.Response{}, err
	}
	p.mu.Lock()
	p.asked[hash]++
	flaky := p.unavailable[hash]
	delete(p.unavailable, hash)
	p.mu.Unlock()
	if flaky {
		return llm.Response{}, llm.ErrUnavailable
	}
	for _, dir := range p.dirs {
		if c, err := llm.NewCassetteStore(dir).Load(sum, hash); err == nil {
			return c.Response(), nil
		}
	}
	return llm.Response{}, fmt.Errorf("no committed cassette answers %s (%s, %d earlier turns, tool choice %q, sample %d)", hash, req.Job, len(req.Turns), req.ToolChoice, req.Sample)
}

// total is how many requests were asked in all, and again is how many distinct requests were asked
// more than once.
func (p *committedProvider) total() (n, again int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.asked {
		n += c
		if c > 1 {
			again++
		}
	}
	return n, again
}

// devInputs are the dev half's packets and the adversarial set's dev half, rendered once.
type devInput struct {
	packets    []extraction.Packet
	advSpecs   []datagen.Spec
	advPackets []extraction.Packet
}

var (
	devOnce sync.Once
	devIn   devInput
	devErr  error
)

func devInputs(t *testing.T) devInput {
	t.Helper()
	devOnce.Do(func() {
		ctx := context.Background()
		if devIn.packets, devErr = extraction.PreparePackets(ctx, extraction.HalfDev, false); devErr != nil {
			return
		}
		if devIn.advSpecs, devErr = extraction.AdversarialDev(); devErr != nil {
			return
		}
		var pdfium *documents.PDFium
		if pdfium, devErr = documents.NewPDFium(documents.DefaultPDFiumConfig); devErr != nil {
			return
		}
		defer func() { _ = pdfium.Close() }()
		devIn.advPackets, devErr = extraction.PrepareAdversarial(ctx, pdfium)
	})
	if devErr != nil {
		t.Fatal(devErr)
	}
	return devIn
}

// limiterWithDaily is a limiter with no per-minute limit and a daily one of n requests, with its
// day's count in a file of its own: a new file is a new day.
func limiterWithDaily(t *testing.T, file string, n int) *llm.Limiter {
	t.Helper()
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	limits := map[string]llm.Limits{}
	for model := range cfg.Models {
		limits[model] = llm.Limits{RequestsPerDay: n}
	}
	lim, err := llm.NewLimiter(limits, file)
	if err != nil {
		t.Fatal(err)
	}
	return lim
}

// release runs the release path over the dev half into store, asking p.
func release(t *testing.T, in devInput, store string, p llm.Provider, lim *llm.Limiter, mode llm.Mode) (ReleaseRun, error) {
	t.Helper()
	budget, err := llm.NewBudget(1_000_000)
	if err != nil {
		t.Fatal(err)
	}
	return RunRelease(t.Context(), ReleaseOptions{
		Mode: mode, Store: llm.NewCassetteStore(store), StoreDir: store, Provider: p, Limiter: lim, Budget: budget,
		// The adversarial set has a proof of its own (TestReleaseAdversarialPathReproducesTheDevFigures),
		// answered from its own cassettes.
		Half: extraction.HalfDev, Packets: in.packets,
	})
}

// comparable is what a release run and the dev replay both produce: the claims, both modes and the
// adversarial set. The dev replay also scores the fixtures and the degraded set, which the release
// never runs, and reads the compare variant's cassettes, which the release leaves out (it sends the
// worker's models only).
func comparable(m Metrics) any {
	return struct {
		Claims       int                    `json:"claims"`
		GoldenClaims int                    `json:"golden_claims"`
		Modes        map[string]ModeMetrics `json:"modes"`
		Shared       Usage                  `json:"shared"`
		Misses       any                    `json:"misses"`
	}{m.Claims, m.GoldenClaims, m.Modes, m.Shared, m.Misses}
}

// TestReleasePathReproducesTheDevFigures: the release path, run over the dev half and answered from
// the committed cassettes into a scratch folder, gives the dev replay's figures exactly: the same
// requests, in the same order, with the same answers. Every answer is stored, and the run is complete.
func TestReleasePathReproducesTheDevFigures(t *testing.T) {
	if testing.Short() {
		t.Skip("renders the dev half")
	}
	in := devInputs(t)
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	pdfium, err := documents.NewPDFium(documents.DefaultPDFiumConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pdfium.Close() }()
	cassettes := mainCassettes
	want, err := Run(t.Context(), cassettes, filepath.Join("..", "extraction", "fixtures", "cassettes"),
		filepath.Join("..", "extraction", "adversarial", "cassettes"), filepath.Join("..", "extraction", "degraded", "cassettes"), in.packets, pdfium)
	if err != nil {
		t.Fatal(err)
	}

	store := t.TempDir()
	p := newCommittedProvider()
	run, err := release(t, in, store, p, limiterWithDaily(t, filepath.Join(t.TempDir(), "usage.json"), 100000), llm.ModeRecord)
	if err != nil {
		t.Fatal(err)
	}
	if !run.Complete {
		t.Fatalf("the run isn't complete: %v", run.Missing)
	}
	wj, _ := json.Marshal(comparable(want.Metrics))
	gj, _ := json.Marshal(comparable(run.Result.Metrics))
	if string(wj) != string(gj) {
		w, g := mustFlat(t, comparable(want.Metrics)), mustFlat(t, comparable(run.Result.Metrics))
		var diffs []string
		for k, v := range w {
			if g[k] != v {
				diffs = append(diffs, fmt.Sprintf("%s: dev replay %s, release path %s", k, v, g[k]))
			}
		}
		slices.Sort(diffs)
		t.Fatalf("the release path moves the dev figures:\n%s", strings.Join(diffs[:min(len(diffs), 20)], "\n"))
	}
	if run.Result.Verdict != want.Verdict {
		t.Errorf("verdict %+v, dev replay %+v", run.Result.Verdict, want.Verdict)
	}
	if run.Result.Setup.Half != extraction.HalfDev || len(run.Result.Setup.Extraction.Compare) != 0 {
		t.Errorf("setup half %q with %d compare variants: the release path asks the worker's models only", run.Result.Setup.Half, len(run.Result.Setup.Extraction.Compare))
	}
	// The documented difference: the dev replay also reads the compare variant's cassettes.
	if len(cfg.Compare) == 0 || len(want.Setup.Extraction.Compare) == 0 {
		t.Log("the dev setup lists no compare variant")
	}

	stored, err := ReadStore(store)
	if err != nil {
		t.Fatal(err)
	}
	n, again := p.total()
	if again != 0 || len(stored) != n {
		t.Errorf("%d requests asked, %d of them twice, %d answers stored: each request is asked once and stored", n, again, len(stored))
	}
	t.Logf("the release path over the dev half: %d requests answered from the committed cassettes, %d answers stored, figures equal the dev replay's", n, len(stored))
}

// TestReleaseAdversarialPathReproducesTheDevFigures: the adversarial set's half, taken through the
// release path's own code (record mode over a scratch store, answered by the committed adversarial
// cassettes) scores exactly what the dev replay of that half does.
func TestReleaseAdversarialPathReproducesTheDevFigures(t *testing.T) {
	if testing.Short() {
		t.Skip("renders the adversarial dev half")
	}
	in := devInputs(t)
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Compare = nil
	rcfg, err := review.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	want, err := runAdversarialOn(t.Context(), cfg, rcfg, replayFrom(cfg, advCassettes), in.advSpecs, in.advPackets)
	if err != nil {
		t.Fatal(err)
	}
	budget, err := llm.NewBudget(1_000_000)
	if err != nil {
		t.Fatal(err)
	}
	store := llm.NewCassetteStore(t.TempDir())
	p := newCommittedProvider(advCassettes)
	lim := limiterWithDaily(t, filepath.Join(t.TempDir(), "usage.json"), 100000)
	record := func(observe func(llm.CallRecord)) (*llm.Client, error) {
		return llm.NewClient(llm.Options{Mode: llm.ModeRecord, Cassettes: store, Config: cfg, Observe: observe, Provider: p, Limiter: lim, Budget: budget})
	}
	got, err := runAdversarialOn(t.Context(), cfg, rcfg, record, in.advSpecs, in.advPackets)
	if err != nil {
		t.Fatal(err)
	}
	wj, _ := json.Marshal(want)
	gj, _ := json.Marshal(got)
	if string(wj) != string(gj) {
		t.Fatal("the adversarial set through the release path differs from its dev replay")
	}
	if n, again := p.total(); again != 0 || n == 0 {
		t.Errorf("%d requests, %d asked twice", n, again)
	}
}

func mustFlat(t *testing.T, v any) map[string]string {
	t.Helper()
	out, err := flat(v)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestAMadeDailyLimitThenAResumeAsksOnlyForWhatIsMissing: a provider that stops at a daily limit
// small enough to cut the run many times, then a resume on each new day, asks every request exactly
// once in all, scores nothing until the last day, and ends with the figures of a run that never
// stopped. A day's file is a day.
func TestAMadeDailyLimitThenAResumeAsksOnlyForWhatIsMissing(t *testing.T) {
	if testing.Short() {
		t.Skip("renders the dev half")
	}
	in := devInputs(t)
	store := t.TempDir()
	p := newCommittedProvider()
	days := 0
	var stored int
	var final ReleaseRun
	for ; days < 40; days++ {
		lim := limiterWithDaily(t, filepath.Join(t.TempDir(), "usage.json"), 150)
		run, err := release(t, in, store, p, lim, llm.ModeRecord)
		now, rerr := ReadStore(store)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if err != nil {
			if !errors.Is(err, llm.ErrDailyLimit) {
				t.Fatalf("day %d: %v, want the daily limit", days+1, err)
			}
			// The run stopped: it returned no result at all, so nothing could be scored.
			if run.Result.Metrics.Claims != 0 || run.Complete {
				t.Fatalf("day %d: a stopped run returned figures", days+1)
			}
			if len(now) <= stored {
				t.Fatalf("day %d: stopped with %d answers, %d before: it made no progress", days+1, len(now), stored)
			}
			if len(now)-stored > 150 {
				t.Fatalf("day %d: %d answers in one day, over the limit of 150", days+1, len(now)-stored)
			}
			stored = len(now)
			continue
		}
		final = run
		break
	}
	if !final.Complete {
		t.Fatalf("not complete after %d days: %v", days+1, final.Missing)
	}
	if days+1 < 4 {
		t.Fatalf("it finished in %d days: the made limit never cut the run", days+1)
	}
	n, again := p.total()
	all, err := ReadStore(store)
	if err != nil {
		t.Fatal(err)
	}
	if again != 0 {
		t.Errorf("%d requests were asked more than once across the %d days", again, days+1)
	}
	if n != len(all) {
		t.Errorf("%d requests asked, %d answers stored: a resume asked for something already stored, or stored something it didn't ask", n, len(all))
	}
	// The same run in one day gives the same figures.
	oneDay := t.TempDir()
	whole, err := release(t, in, oneDay, newCommittedProvider(), limiterWithDaily(t, filepath.Join(t.TempDir(), "usage.json"), 100000), llm.ModeRecord)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(comparable(final.Result.Metrics))
	b, _ := json.Marshal(comparable(whole.Result.Metrics))
	if string(a) != string(b) {
		t.Error("the figures after resuming differ from a run that never stopped")
	}
	t.Logf("%d requests in all across %d days of 150, each asked once", n, days+1)
}

// TestAnUnavailableAnswerLeavesTheRunIncomplete: a 503 is not an answer. The request is left, nothing
// is scored (the run says what is missing), and the next run asks for that request alone.
func TestAnUnavailableAnswerLeavesTheRunIncomplete(t *testing.T) {
	if testing.Short() {
		t.Skip("renders the dev half")
	}
	in := devInputs(t)
	store := t.TempDir()
	p := newCommittedProvider()
	// Make the first line-items request of the first bill answer 503 once.
	first := firstRequestHash(t, in, jobs.JobLineItems)
	p.unavailable[first] = true
	lim := limiterWithDaily(t, filepath.Join(t.TempDir(), "usage.json"), 100000)
	run, err := release(t, in, store, p, lim, llm.ModeRecord)
	if err != nil {
		t.Fatal(err)
	}
	if run.Complete || len(run.Missing) == 0 {
		t.Fatalf("a run with a 503 is complete (missing %v)", run.Missing)
	}
	if ok, _ := hasAnswer(store, jobs.JobLineItems, first); ok {
		t.Error("the 503 was stored as an answer")
	}
	before, _ := p.total()
	run, err = release(t, in, store, p, limiterWithDaily(t, filepath.Join(t.TempDir(), "usage.json"), 100000), llm.ModeRecord)
	if err != nil || !run.Complete {
		t.Fatalf("the resume: complete %v, %v", run.Complete, err)
	}
	after, again := p.total()
	if again != 1 || after <= before {
		t.Errorf("the resume asked %d requests and %d of them twice (only the 503's request may be): it must ask only for what was missing", after-before, again)
	}
	if got := p.asked[first]; got != 2 {
		t.Errorf("the request that got a 503 was asked %d times, want 2", got)
	}
}

// firstRequestHash is the hash of the first request of a job a record run over the dev half asks,
// found by running it once into a scratch store with a provider that records what it is asked.
func firstRequestHash(t *testing.T, in devInput, job string) string {
	t.Helper()
	store := t.TempDir()
	p := newCommittedProvider()
	if _, err := release(t, in, store, p, limiterWithDaily(t, filepath.Join(t.TempDir(), "usage.json"), 100000), llm.ModeRecord); err != nil {
		t.Fatal(err)
	}
	all, err := ReadStore(store)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range all {
		if a.Job == job {
			return a.Hash
		}
	}
	t.Fatalf("no %s answer", job)
	return ""
}

func hasAnswer(store, job, hash string) (bool, error) {
	_, err := os.Stat(filepath.Join(store, job, hash+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// TestAStoredAnswerNoRequestUsesStopsTheRun: an answer stored for a request the run no longer
// builds means a request changed, and a complete run says so instead of quietly asking again.
func TestAStoredAnswerNoRequestUsesStopsTheRun(t *testing.T) {
	if testing.Short() {
		t.Skip("renders the dev half")
	}
	in := devInputs(t)
	store := t.TempDir()
	if _, err := release(t, in, store, newCommittedProvider(), limiterWithDaily(t, filepath.Join(t.TempDir(), "usage.json"), 100000), llm.ModeRecord); err != nil {
		t.Fatal(err)
	}
	all, err := ReadStore(store)
	if err != nil {
		t.Fatal(err)
	}
	// An answer for a request the run doesn't build: a committed cassette of another request.
	stray := ""
	have := map[string]bool{}
	for _, a := range all {
		have[a.Hash] = true
	}
	dirs, _ := os.ReadDir(filepath.Join(advCassettes, jobs.JobPageClassification))
	for _, d := range dirs {
		if h := strings.TrimSuffix(d.Name(), ".json"); !have[h] && strings.HasSuffix(d.Name(), ".json") {
			stray = h
			break
		}
	}
	if stray == "" {
		t.Skip("every committed page classification is used by the dev half")
	}
	b, err := os.ReadFile(filepath.Join(advCassettes, jobs.JobPageClassification, stray+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, jobs.JobPageClassification, stray+".json"), b, 0o644); err != nil { //nolint:gosec // G306: a test file
		t.Fatal(err)
	}
	_, err = release(t, in, store, nil, nil, llm.ModeReplay)
	if !errors.Is(err, ErrUnusedAnswers) {
		t.Fatalf("a store with an answer no request uses: %v, want ErrUnusedAnswers", err)
	}
}

// TestReleaseReplayNeedsNoProviderAndMatchesTheRun: a replay from the store alone, with no key and
// no provider, gives the figures the run gave, which is the check a release report is held to.
func TestReleaseReplayNeedsNoProviderAndMatchesTheRun(t *testing.T) {
	if testing.Short() {
		t.Skip("renders the dev half")
	}
	in := devInputs(t)
	store := t.TempDir()
	run, err := release(t, in, store, newCommittedProvider(), limiterWithDaily(t, filepath.Join(t.TempDir(), "usage.json"), 100000), llm.ModeRecord)
	if err != nil {
		t.Fatal(err)
	}
	again, err := release(t, in, store, nil, nil, llm.ModeReplay)
	if err != nil || !again.Complete {
		t.Fatalf("replay: complete %v, %v", again.Complete, err)
	}
	a, _ := json.Marshal(comparable(run.Result.Metrics))
	b, _ := json.Marshal(comparable(again.Result.Metrics))
	if string(a) != string(b) {
		t.Error("a replay from the store differs from the run")
	}
	empty := t.TempDir()
	if r, err := release(t, in, empty, nil, nil, llm.ModeReplay); err != nil || r.Complete {
		t.Errorf("a replay from an empty store: complete %v, %v: it must be incomplete, not a score", r.Complete, err)
	}
}

// fakeGit is a repository in memory.
type fakeGit struct {
	head, tree string
	dirty      []string
	// parents maps a commit to its parent; changed maps "from>to" to the files between them.
	parents map[string]string
	changed map[string][]string
}

func (g fakeGit) Head(context.Context) (string, string, error) { return g.head, g.tree, nil }
func (g fakeGit) Dirty(context.Context) ([]string, error)      { return g.dirty, nil }
func (g fakeGit) IsAncestor(_ context.Context, a, b string) (bool, error) {
	for c := b; c != ""; c = g.parents[c] {
		if c == a {
			return true, nil
		}
	}
	return false, nil
}
func (g fakeGit) ChangedFiles(_ context.Context, from, to string) ([]string, error) {
	return g.changed[from+">"+to], nil
}

// scratchTree is a tree of the frozen files under a temp dir, copied from the repo, so a test can
// change one.
func scratchTree(t *testing.T) (root string, cfg llm.Config) {
	t.Helper()
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	root = t.TempDir()
	files, err := FrozenFiles(filepath.Join("..", ".."), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(f.Path)))
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(root, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil { //nolint:gosec // G306: a test file
			t.Fatal(err)
		}
	}
	return root, cfg
}

// TestManifestHoldsAResumeToTheReleaseCommit: a resume is allowed at the release commit and at a
// descendant that changes only the run's files and documents; a changed claim-path file, a commit
// that isn't a descendant, a changed frozen file and a different generator are all refused.
func TestManifestHoldsAResumeToTheReleaseCommit(t *testing.T) {
	root, cfg := scratchTree(t)
	g := fakeGit{head: "r1", tree: "t1", parents: map[string]string{"d1": "r1", "d2": "d1", "other": "x"}, changed: map[string][]string{}}
	m, err := NewManifest(t.Context(), g, root, cfg, time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if m.Commit != "r1" || m.Tree != "t1" || m.GeneratorVersion != datagen.Version || len(m.Files) < 10 {
		t.Fatalf("manifest %+v", m)
	}
	// The path round-trips through its file.
	file := filepath.Join(t.TempDir(), "manifest.json")
	if err := m.Write(file); err != nil {
		t.Fatal(err)
	}
	if back, err := ReadManifest(file); err != nil || back.Commit != m.Commit || len(back.Files) != len(m.Files) {
		t.Fatalf("round trip: %v", err)
	}

	cases := []struct {
		name    string
		head    string
		changed []string
		mutate  func()
		want    error
	}{
		{"at the release commit", "r1", nil, nil, nil},
		{"a descendant that adds answers and documents", "d2", []string{"evals/release/cassettes/line_items/a.json", "evals/release/manifest.json", "docs/plan/week-8.md", "README.md", "evals/reports/release/x.md"}, nil, nil},
		{"a descendant that changes a prompt", "d1", []string{"prompts/line_items/gemini/v1.md"}, nil, ErrReleaseMoved},
		{"a descendant that changes the engine", "d1", []string{"internal/rules/claim.go"}, nil, ErrReleaseMoved},
		{"a descendant that changes a nested markdown file on the claim's path", "d1", []string{"internal/agent/doc.md"}, nil, ErrReleaseMoved},
		{"a commit that isn't a descendant", "other", nil, nil, ErrReleaseMoved},
		{"a frozen file edited and not committed", "r1", nil, func() {
			if err := os.WriteFile(filepath.Join(root, "internal", "llm", "models.yaml"), []byte("changed\n"), 0o644); err != nil { //nolint:gosec // G306: a test file
				t.Fatal(err)
			}
		}, ErrManifestChanged},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gg := g
			gg.head = tc.head
			gg.changed = map[string][]string{"r1>" + tc.head: tc.changed}
			if tc.mutate != nil {
				tc.mutate()
			}
			err := m.CheckResume(t.Context(), gg, root, cfg)
			if !errors.Is(err, tc.want) && !(tc.want == nil && err == nil) {
				t.Errorf("CheckResume = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestAnAmendmentMovesTheBaseAndItsHashes: a recorded fix makes its commit the one a resume is held
// to, with the frozen files as they were then; without the amendment the same tree is refused.
func TestAnAmendmentMovesTheBaseAndItsHashes(t *testing.T) {
	root, cfg := scratchTree(t)
	g := fakeGit{head: "r1", tree: "t1", parents: map[string]string{"a1": "r1", "a2": "a1"}, changed: map[string][]string{}}
	m, err := NewManifest(t.Context(), g, root, cfg, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "internal", "review", "routing.yaml"), []byte("fixed: true\n"), 0o644); err != nil { //nolint:gosec // G306: a test file
		t.Fatal(err)
	}
	g.head = "a2"
	g.changed = map[string][]string{"r1>a2": {"internal/review/routing.yaml"}, "a1>a2": {"evals/release/cassettes/x.json"}}
	if err := m.CheckResume(t.Context(), g, root, cfg); !errors.Is(err, ErrReleaseMoved) {
		t.Fatalf("without an amendment: %v, want ErrReleaseMoved", err)
	}
	files, err := FrozenFiles(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	m.Amendments = append(m.Amendments, Amendment{Commit: "a1", Why: "a fix", ApprovedIn: "a PR comment", Files: files})
	if err := m.CheckResume(t.Context(), g, root, cfg); err != nil {
		t.Fatalf("with the amendment: %v", err)
	}
}

// TestTheTreeRule: before the first run nothing may be uncommitted; afterwards only the run's own
// answers may be.
func TestTheTreeRule(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first bool
		dirty []string
		ok    bool
	}{
		{"clean, first run", true, nil, true},
		{"the answers of a run in progress", false, []string{"evals/release/cassettes/line_items/a.json", "evals/release/manifest.json"}, true},
		{"an answer file before the first run", true, []string{"evals/release/cassettes/line_items/a.json"}, false},
		{"a doc edit", false, []string{"docs/plan/week-8.md"}, false},
		{"code with the answers", false, []string{"evals/release/manifest.json", "internal/llm/client.go"}, false},
		{"the report dir isn't the run's to leave dirty", false, []string{"evals/reports/release/x.json"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckStart(t.Context(), fakeGit{dirty: tc.dirty}, tc.first)
			if (err == nil) != tc.ok || (err != nil && !errors.Is(err, ErrReleaseDirty)) {
				t.Errorf("CheckStart = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}

// TestASecondReleaseReportIsRefused: once a release report exists the run is refused.
func TestASecondReleaseReportIsRefused(t *testing.T) {
	dir := t.TempDir()
	if ok, err := ReportExists(dir); err != nil || ok {
		t.Fatalf("an empty dir: %v %v", ok, err)
	}
	if ok, err := ReportExists(filepath.Join(dir, "nope")); err != nil || ok {
		t.Fatalf("a missing dir: %v %v", ok, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "2026-12-20-abc.md"), []byte("x"), 0o644); err != nil { //nolint:gosec // G306: a test file
		t.Fatal(err)
	}
	if ok, _ := ReportExists(dir); ok {
		t.Error("a markdown file alone is a report")
	}
	if err := os.WriteFile(filepath.Join(dir, "2026-12-20-abc.json"), []byte("{}"), 0o644); err != nil { //nolint:gosec // G306: a test file
		t.Fatal(err)
	}
	if ok, err := ReportExists(dir); err != nil || !ok {
		t.Errorf("a report exists: %v %v", ok, err)
	}
}

// TestFrozenFilesCoverWhatThePlanNames: every prompt in use, models.yaml, the schemas, the tools,
// routing.yaml, the rule pack and both transcribed lists, and both splits are hashed.
func TestFrozenFilesCoverWhatThePlanNames(t *testing.T) {
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	files, err := FrozenFiles(filepath.Join("..", ".."), cfg)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, f := range files {
		have[f.Path] = true
		if len(f.SHA256) != 64 {
			t.Errorf("%s: hash %q", f.Path, f.SHA256)
		}
	}
	for job, j := range cfg.Jobs {
		if p := "prompts/" + job + "/" + j.Provider + "/" + j.PromptVersion + ".md"; !have[p] {
			t.Errorf("the prompt in use for %s (%s) isn't frozen", job, p)
		}
	}
	for _, p := range []string{"internal/llm/models.yaml", "internal/review/routing.yaml", "evals/extraction/split.csv", "evals/extraction/adversarial/split.csv",
		"internal/agent/tools.go", "internal/extraction/schemas/line_items.v1.json", "rulepacks/arogya-sanjeevani/godigit-2024.yaml",
		"rulepacks/arogya-sanjeevani/godigit-2024-lists.yaml"} {
		if !have[p] {
			t.Errorf("%s isn't frozen", p)
		}
	}
	// A prompt models.yaml doesn't select (the rejected v2 files) isn't in the manifest.
	for _, p := range []string{"prompts/line_classifier/gemini/v2.md", "prompts/agent_loop/gemini/v2.md"} {
		if have[p] && cfg.Jobs["line_classifier"].PromptVersion != "v2" {
			t.Errorf("%s is frozen but isn't in use", p)
		}
	}
}
