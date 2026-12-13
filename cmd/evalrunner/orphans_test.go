package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/endtoend"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// cassetteFile writes a minimal cassette named by its hash under root/job.
func cassetteFile(t *testing.T, root, folder, job, version, hash string) {
	t.Helper()
	var c llm.Cassette
	c.Hash = hash
	c.Request.Job = job
	c.Request.Prompt.Version = version
	c.Request.Prompt.SHA256 = "abcdef0123456789"
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, folder)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, hash+".json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestOrphansReadTheAdversarialCassettes: a prompt change must list the adversarial set's
// cassettes with the others, since none is deleted without being listed.
func TestOrphansReadTheAdversarialCassettes(t *testing.T) {
	if want := filepath.Join("evals", "extraction", "adversarial", "cassettes"); !slices.Contains(cassetteRoots, want) {
		t.Errorf("the roots %q leave out %s", cassetteRoots, want)
	}
}

// TestOrphansReadTheDegradedCassettes: the same for the degraded set's (week 8, session 3).
func TestOrphansReadTheDegradedCassettes(t *testing.T) {
	if want := filepath.Join("evals", "extraction", "degraded", "cassettes"); !slices.Contains(cassetteRoots, want) {
		t.Errorf("the roots %q leave out %s", cassetteRoots, want)
	}
}

func TestFindOrphans(t *testing.T) {
	root := t.TempDir()
	want := map[string]string{"line_classifier": "v2", "agent_loop": "v2", "claim_facts": "v1"}
	cassetteFile(t, root, "line_classifier", "line_classifier", "v1", "aa")
	cassetteFile(t, root, "line_classifier", "line_classifier", "v2", "bb")
	cassetteFile(t, root, "agent_loop", "agent_loop", "v1", "cc")
	cassetteFile(t, root, "claim_facts", "claim_facts", "v1", "dd")
	cassetteFile(t, root, "claim_facts", "claim_facts", "v0", "ee")    // not a re-recorded job
	cassetteFile(t, root, "agent_loop", "line_classifier", "v2", "ff") // in another job's folder

	got, unexpected, err := findOrphans([]string{root, filepath.Join(root, "missing")}, want)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, o := range got {
		paths = append(paths, filepath.Base(filepath.Dir(o.Path))+"/"+filepath.Base(o.Path))
	}
	if len(paths) != 2 || paths[0] != "agent_loop/cc.json" || paths[1] != "line_classifier/aa.json" {
		t.Errorf("orphans = %v, want agent_loop/cc.json and line_classifier/aa.json", paths)
	}
	if len(unexpected) != 2 {
		t.Errorf("unexpected = %v, want the claim_facts v0 file and the misfiled one", unexpected)
	}
}

// TestOrphansNeverReadTheReleaseStore: the release run's answers are protected (rule 9, ADR 0029): a
// root inside evals/release is refused instead of listed, and the roots orphans reads leave it out.
func TestOrphansNeverReadTheReleaseStore(t *testing.T) {
	for _, root := range cassetteRoots {
		if protectedRoot(root) {
			t.Errorf("%s is a root orphans reads, and it is the release store's", root)
		}
	}
	for _, root := range []string{endtoend.ReleaseDir, endtoend.ReleaseCassetteDir, filepath.Join(endtoend.ReleaseDir, "anything")} {
		if !protectedRoot(root) {
			t.Errorf("%s isn't protected", root)
		}
		if _, _, err := findOrphans([]string{root}, nil); err == nil {
			t.Errorf("findOrphans listed %s", root)
		}
	}
	if protectedRoot(filepath.Join("evals", "extraction", "cassettes")) {
		t.Error("the dev cassettes are protected as if they were the release store")
	}
}
