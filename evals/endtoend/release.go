package endtoend

// The release run (week 8, session 4; ADR 0029): the test half sent to the model once, with every
// answer stored under evals/release/ as it arrives, so a run across days never asks a request twice,
// and nothing scored until nothing is missing. Both modes and the adversarial test half come from one
// set of drafts. The run is `go run ./cmd/evalrunner endtoend --release`; this file is what it is
// made of, and the proofs run it over the dev half from the committed cassettes.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// Where the release run keeps what it makes, from the repo root. Everything under ReleaseDir and
// ReleaseReportDir changes only by a run of `endtoend --release` (CLAUDE.md, rule 9).
var (
	ReleaseDir          = filepath.Join("evals", "release")
	ReleaseManifestPath = filepath.Join(ReleaseDir, "manifest.json")
	ReleaseCassetteDir  = filepath.Join(ReleaseDir, "cassettes")
	ReleaseReportDir    = filepath.Join("evals", "reports", "release")
)

// ManifestFormat is the version of the manifest's layout.
const ManifestFormat = 1

// What stops a release run before any model call.
var (
	// ErrReleaseDone is a release report that already exists: the test half runs once.
	ErrReleaseDone = errors.New("a release report exists: the test half runs once, and a second run is refused (ADR 0029)")
	// ErrReleaseDirty is a tree with changes the run may not start from.
	ErrReleaseDirty = errors.New("the tree has uncommitted changes: only files under evals/release/ may be uncommitted, and none at all before the first run (ADR 0029)")
	// ErrReleaseMoved is a commit that isn't the release commit, an amendment's, or a descendant that
	// changes only evals/release/, evals/reports/release/ and documents.
	ErrReleaseMoved = errors.New("this commit isn't the release commit or a descendant that changes only evals/release/ and documents (ADR 0029)")
	// ErrManifestChanged is a frozen file whose hash differs from the manifest's.
	ErrManifestChanged = errors.New("a frozen file differs from the manifest (ADR 0029)")
	// ErrUnusedAnswers is a stored answer that no request of a complete run asked for: a request
	// changed since it was stored, so the run would have asked the model again.
	ErrUnusedAnswers = errors.New("stored answers no request of this run uses: a request changed since they were stored (ADR 0029)")
)

// Git is what the release run asks of the repository, so a test can answer without one.
type Git interface {
	// Head is the commit and the tree HEAD names.
	Head(ctx context.Context) (commit, tree string, err error)
	// Dirty lists the paths with uncommitted changes, untracked files included, as git prints them
	// (forward slashes, from the repo root).
	Dirty(ctx context.Context) ([]string, error)
	// IsAncestor says whether a is b or an ancestor of b.
	IsAncestor(ctx context.Context, a, b string) (bool, error)
	// ChangedFiles lists the paths that differ between two commits.
	ChangedFiles(ctx context.Context, from, to string) ([]string, error)
}

// ExecGit is Git over the git binary, run in the repo root.
type ExecGit struct{}

func (ExecGit) out(ctx context.Context, args ...string) (string, error) {
	b, err := exec.CommandContext(ctx, "git", args...).Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(b)), nil
}

// Head implements Git.
func (g ExecGit) Head(ctx context.Context) (string, string, error) {
	commit, err := g.out(ctx, "rev-parse", "HEAD")
	if err != nil {
		return "", "", err
	}
	tree, err := g.out(ctx, "rev-parse", "HEAD^{tree}")
	return commit, tree, err
}

// Dirty implements Git.
func (g ExecGit) Dirty(ctx context.Context) ([]string, error) {
	b, err := exec.CommandContext(ctx, "git", "status", "--porcelain", "-uall").Output()
	if err != nil {
		return nil, fmt.Errorf("git status: %w", err)
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimRight(line, "\r")
		if len(line) > 3 {
			p := line[3:]
			if _, to, ok := strings.Cut(p, " -> "); ok { // a rename: the path it went to
				p = to
			}
			out = append(out, strings.Trim(p, `"`))
		}
	}
	return out, nil
}

// IsAncestor implements Git.
func (ExecGit) IsAncestor(ctx context.Context, a, b string) (bool, error) {
	err := exec.CommandContext(ctx, "git", "merge-base", "--is-ancestor", a, b).Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &ee) && ee.ExitCode() == 1:
		return false, nil
	}
	return false, fmt.Errorf("git merge-base --is-ancestor: %w", err)
}

// ChangedFiles implements Git.
func (g ExecGit) ChangedFiles(ctx context.Context, from, to string) ([]string, error) {
	s, err := g.out(ctx, "diff", "--name-only", from, to)
	if err != nil {
		return nil, err
	}
	if s == "" {
		return nil, nil
	}
	return strings.Split(s, "\n"), nil
}

// ManifestFile is one frozen file and its SHA-256.
type ManifestFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// Amendment is a fix made after the run started, with its commit and the written approval it needs
// (week 8, decide-first item 11). Files are the frozen files as they stand at its commit.
type Amendment struct {
	Commit     string         `json:"commit"`
	Why        string         `json:"why"`
	ApprovedIn string         `json:"approved_in"`
	Files      []ManifestFile `json:"files"`
}

// Manifest is what the run froze when it first started: the release commit and its tree, the hash
// of every frozen file, and the generator's version. A resume checks them all.
type Manifest struct {
	Format           int            `json:"format"`
	Commit           string         `json:"commit"`
	Tree             string         `json:"tree"`
	StartedAt        string         `json:"started_at"`
	GeneratorVersion string         `json:"generator_version"`
	Files            []ManifestFile `json:"files"`
	Amendments       []Amendment    `json:"amendments"`
}

// frozenPaths are the single files the manifest hashes besides each job's prompt, the schemas and
// the rule packs' files: the models, the routing thresholds, both splits and the agent's tools.
var frozenPaths = []string{
	"internal/llm/models.yaml",
	"internal/review/routing.yaml",
	"evals/extraction/split.csv",
	"evals/extraction/adversarial/split.csv",
	"internal/agent/tools.go",
	"internal/agent/looptools.go",
}

// FrozenFiles hashes every file the release's requests and scoring depend on, under root: each
// job's prompt in use, models.yaml, the schemas, the tools, routing.yaml, the rule packs and their
// lists, both split.csv files. Sorted by path.
func FrozenFiles(root string, cfg llm.Config) ([]ManifestFile, error) {
	paths := slices.Clone(frozenPaths)
	for job, j := range cfg.Jobs {
		paths = append(paths, path.Join("prompts", job, j.Provider, j.PromptVersion+".md"))
	}
	for _, glob := range []string{"internal/extraction/schemas/*.json", "rulepacks/*/*.yaml"} {
		m, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(glob)))
		if err != nil {
			return nil, err
		}
		if len(m) == 0 {
			return nil, fmt.Errorf("release: nothing matches %s", glob)
		}
		for _, p := range m {
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return nil, err
			}
			paths = append(paths, filepath.ToSlash(rel))
		}
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)
	out := make([]ManifestFile, 0, len(paths))
	for _, p := range paths {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			return nil, fmt.Errorf("release: %w", err)
		}
		sum := sha256.Sum256(b)
		out = append(out, ManifestFile{Path: p, SHA256: hex.EncodeToString(sum[:])})
	}
	return out, nil
}

// NewManifest is the manifest a first run writes at HEAD.
func NewManifest(ctx context.Context, g Git, root string, cfg llm.Config, now time.Time) (Manifest, error) {
	commit, tree, err := g.Head(ctx)
	if err != nil {
		return Manifest{}, err
	}
	files, err := FrozenFiles(root, cfg)
	if err != nil {
		return Manifest{}, err
	}
	return Manifest{Format: ManifestFormat, Commit: commit, Tree: tree, StartedAt: now.UTC().Truncate(time.Second).Format(time.RFC3339),
		GeneratorVersion: datagen.Version, Files: files, Amendments: []Amendment{}}, nil
}

// ReadManifest reads the manifest strictly; a missing file is fs.ErrNotExist.
func ReadManifest(file string) (Manifest, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("%s: %w", file, err)
	}
	if m.Format != ManifestFormat {
		return Manifest{}, fmt.Errorf("%s: format %d, want %d", file, m.Format, ManifestFormat)
	}
	return m, nil
}

// Write stores the manifest, indented, with a final newline.
func (m Manifest) Write(file string) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		return err
	}
	return os.WriteFile(file, append(b, '\n'), 0o644) //nolint:gosec // G306: a committed file, read by everyone
}

// ReleaseDirSlash is ReleaseDir with forward slashes, as git prints paths.
func ReleaseDirSlash() string { return filepath.ToSlash(ReleaseDir) }

// allowedAfterFreeze says whether a commit after the release commit may change a path: the run's own
// files and documents (docs/ and the root's markdown files), nothing on a claim's path.
func allowedAfterFreeze(p string) bool {
	switch {
	case strings.HasPrefix(p, ReleaseDirSlash()+"/"), strings.HasPrefix(p, "evals/reports/release/"), strings.HasPrefix(p, "docs/"):
		return true
	}
	return !strings.Contains(p, "/") && strings.HasSuffix(p, ".md")
}

// effective is the commit and file hashes a run is held to: the latest amendment's that is HEAD or
// its ancestor, else the manifest's own.
func (m Manifest) effective(ctx context.Context, g Git, head string) (base string, files []ManifestFile, err error) {
	base, files = m.Commit, m.Files
	for _, a := range m.Amendments {
		ok, err := g.IsAncestor(ctx, a.Commit, head)
		if err != nil {
			return "", nil, err
		}
		if ok {
			base, files = a.Commit, a.Files
		}
	}
	return base, files, nil
}

// CheckResume holds a resume or a replay to the manifest: the commit is the release commit, an
// amendment's, or a descendant changing only the run's files and documents, and every frozen file
// hashes as recorded.
func (m Manifest) CheckResume(ctx context.Context, g Git, root string, cfg llm.Config) error {
	head, _, err := g.Head(ctx)
	if err != nil {
		return err
	}
	base, want, err := m.effective(ctx, g, head)
	if err != nil {
		return err
	}
	ok, err := g.IsAncestor(ctx, base, head)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: HEAD %s is not %s or a descendant of it", ErrReleaseMoved, short(head), short(base))
	}
	if base != head {
		changed, err := g.ChangedFiles(ctx, base, head)
		if err != nil {
			return err
		}
		var bad []string
		for _, p := range changed {
			if !allowedAfterFreeze(p) {
				bad = append(bad, p)
			}
		}
		if len(bad) > 0 {
			return fmt.Errorf("%w: since %s it changes %s", ErrReleaseMoved, short(base), listPaths(bad))
		}
	}
	if m.GeneratorVersion != datagen.Version {
		return fmt.Errorf("%w: the generator's version is %s, the manifest's %s", ErrManifestChanged, datagen.Version, m.GeneratorVersion)
	}
	got, err := FrozenFiles(root, cfg)
	if err != nil {
		return err
	}
	if diffs := diffFiles(want, got); len(diffs) > 0 {
		return fmt.Errorf("%w: %s", ErrManifestChanged, strings.Join(diffs, "; "))
	}
	return nil
}

// CheckStart is the tree the run may start or resume from: nothing uncommitted before the first run,
// and afterwards only files under evals/release/ (the run's own answers, not yet committed).
func CheckStart(ctx context.Context, g Git, first bool) error {
	dirty, err := g.Dirty(ctx)
	if err != nil {
		return err
	}
	var bad []string
	for _, p := range dirty {
		if first || !strings.HasPrefix(filepath.ToSlash(p), ReleaseDirSlash()+"/") {
			bad = append(bad, p)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("%w: %s", ErrReleaseDirty, listPaths(bad))
	}
	return nil
}

// diffFiles says how got differs from want, by path.
func diffFiles(want, got []ManifestFile) []string {
	w := map[string]string{}
	for _, f := range want {
		w[f.Path] = f.SHA256
	}
	var out []string
	seen := map[string]bool{}
	for _, f := range got {
		seen[f.Path] = true
		switch have, ok := w[f.Path]; {
		case !ok:
			out = append(out, f.Path+" isn't in the manifest")
		case have != f.SHA256:
			out = append(out, f.Path+" hashes differently")
		}
	}
	for _, f := range want {
		if !seen[f.Path] {
			out = append(out, f.Path+" is in the manifest and no longer a frozen file")
		}
	}
	slices.Sort(out)
	return out
}

func listPaths(ps []string) string {
	if len(ps) > 5 {
		return strings.Join(ps[:5], ", ") + fmt.Sprintf(" and %d more", len(ps)-5)
	}
	return strings.Join(ps, ", ")
}

// ReportExists says whether dir holds a release report; the test half runs once.
func ReportExists(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if !e.IsDir() && filepath.Ext(e.Name()) == ".json" {
			return true, nil
		}
	}
	return false, nil
}

// StoredAnswer is one answer in the store.
type StoredAnswer struct {
	Job, Hash, RecordedAt, ModelVersion string
}

// ReadStore lists every answer under dir (<job>/<hash>.json), sorted by job and hash.
func ReadStore(dir string) ([]StoredAnswer, error) {
	jobDirs, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []StoredAnswer
	for _, jd := range jobDirs {
		if !jd.IsDir() {
			continue
		}
		files, err := os.ReadDir(filepath.Join(dir, jd.Name()))
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if f.IsDir() || filepath.Ext(f.Name()) != ".json" {
				continue
			}
			b, err := os.ReadFile(filepath.Join(dir, jd.Name(), f.Name()))
			if err != nil {
				return nil, err
			}
			var c struct {
				Hash         string `json:"hash"`
				RecordedAt   string `json:"recorded_at"`
				ModelVersion string `json:"model_version"`
			}
			if err := json.Unmarshal(b, &c); err != nil {
				return nil, fmt.Errorf("%s/%s: %w", jd.Name(), f.Name(), err)
			}
			if c.Hash+".json" != f.Name() {
				return nil, fmt.Errorf("%s/%s: names the request %s", jd.Name(), f.Name(), c.Hash)
			}
			out = append(out, StoredAnswer{Job: jd.Name(), Hash: c.Hash, RecordedAt: c.RecordedAt, ModelVersion: c.ModelVersion})
		}
	}
	return out, nil
}

// ReleaseOptions is a release run's inputs. Mode is record in a run (the store answers what it has
// and the provider the rest, storing each answer first) and replay in a check (the store only).
type ReleaseOptions struct {
	Mode  llm.Mode
	Store *llm.CassetteStore
	// StoreDir is the store's directory, which the run lists for unused answers.
	StoreDir string
	Provider llm.Provider
	Limiter  *llm.Limiter
	Budget   *llm.Budget
	// Half and Packets are the half to run (the test half in a release, the dev half in the proofs);
	// AdvSpecs and AdvPackets are the adversarial set's half to run beside it.
	Half       string
	Packets    []extraction.Packet
	AdvSpecs   []datagen.Spec
	AdvPackets []extraction.Packet
}

// ReleaseRun is what a release run made.
type ReleaseRun struct {
	Result Result
	// Extraction and LoopClassifier are the extraction's own figures and the loop's categories, for
	// the report.
	Extraction     extraction.Metrics
	LoopClassifier map[string]extraction.Classifier
	// Complete is true when nothing is missing: no request without an answer, a draft for every
	// claim. Only then may anything be scored or printed.
	Complete bool
	// Missing says what isn't answered yet, when it isn't complete.
	Missing []string
}

// RunRelease takes a half and the adversarial set's half through extraction, the single call, the
// loop, the engine and routing, answering each request from the store or, in record mode, from the
// provider, which stores the answer before it is used. The worker's models only: the compare variant
// the dev half also asks is cleared, as the adversarial set clears it. A stop (the day's limit, a 429,
// the spending cap) ends the run with its error, and what was answered stays stored.
func RunRelease(ctx context.Context, o ReleaseOptions) (ReleaseRun, error) {
	cfg, err := llm.DefaultConfig()
	if err != nil {
		return ReleaseRun{}, err
	}
	cfg.Compare = nil
	var mu sync.Mutex
	used := map[string]bool{}
	factory := func(observe func(llm.CallRecord)) (*llm.Client, error) {
		opts := llm.Options{Mode: o.Mode, Cassettes: o.Store, Config: cfg, Observe: func(c llm.CallRecord) {
			mu.Lock()
			used[c.Hash] = true
			mu.Unlock()
			observe(c)
		}}
		if o.Mode == llm.ModeRecord {
			opts.Provider, opts.Limiter, opts.Budget = o.Provider, o.Limiter, o.Budget
		}
		return llm.NewClient(opts)
	}
	c, err := runCore(ctx, cfg, o.Half, factory, o.Packets)
	if err != nil {
		return ReleaseRun{}, err
	}
	m := c.Metrics
	if m.Adversarial, err = runAdversarialOn(ctx, cfg, c.Routing, factory, o.AdvSpecs, o.AdvPackets); err != nil {
		return ReleaseRun{}, fmt.Errorf("the adversarial set: %w", err)
	}
	run := ReleaseRun{
		Result:     Result{Setup: c.Setup, Metrics: m, Verdict: Decide(m.Modes[ModeSingle], m.Modes[ModeLoop])},
		Extraction: c.Extraction, LoopClassifier: c.LoopClassifier, Complete: true,
	}
	if n := len(m.Misses); n > 0 {
		run.Complete = false
		run.Missing = append(run.Missing, fmt.Sprintf("%d requests of the claims have no answer yet", n))
	}
	if n := m.Adversarial.MissCount; n > 0 {
		run.Complete = false
		run.Missing = append(run.Missing, fmt.Sprintf("%d requests of the adversarial claims have no answer yet", n))
	}
	if want := len(o.Packets); m.Claims != want {
		run.Complete = false
		run.Missing = append(run.Missing, fmt.Sprintf("%d of %d claims have a draft", m.Claims, want))
	}
	if !run.Complete {
		return run, nil
	}
	// A complete run asked for exactly the answers in the store. One it didn't ask for was stored for
	// a request that has since changed.
	stored, err := ReadStore(o.StoreDir)
	if err != nil {
		return run, err
	}
	var unused []string
	for _, a := range stored {
		if !used[a.Hash] {
			unused = append(unused, a.Job+"/"+a.Hash)
		}
	}
	if len(unused) > 0 {
		return run, fmt.Errorf("%w: %d of %d, such as %s", ErrUnusedAnswers, len(unused), len(stored), listPaths(unused))
	}
	return run, nil
}
