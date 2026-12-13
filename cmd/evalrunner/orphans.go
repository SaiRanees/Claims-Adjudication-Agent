package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/endtoend"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// The cassette roots, each holding one folder per job.
var cassetteRoots = []string{
	filepath.Join("evals", "extraction", "cassettes"),
	filepath.Join("evals", "extraction", "adversarial", "cassettes"),
	filepath.Join("evals", "extraction", "degraded", "cassettes"),
	filepath.Join("evals", "extraction", "fixtures", "cassettes"),
	filepath.Join("internal", "extraction", "testdata", "cassettes"),
}

// protectedRoot says whether a root is the release run's store or inside it: its answers change only
// by a run of `endtoend --release`, never get listed as orphans, and are never deleted (CLAUDE.md,
// rule 9; ADR 0029).
func protectedRoot(root string) bool {
	rel, err := filepath.Rel(endtoend.ReleaseDir, root)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// reRecorded are the jobs a prompt version change re-records, so the only
// folders in which a cassette of an earlier version may be listed for
// deletion. A cassette of any other job that names a version models.yaml
// doesn't select is reported as unexpected, never listed as deletable.
var reRecorded = []string{"line_classifier", "agent_loop"}

// orphan is a cassette recorded under a prompt version models.yaml no longer
// selects for its job: no request the code builds can hash to it.
type orphan struct {
	Path    string // slash-separated, relative to the working directory
	Job     string
	Version string
	SHA     string // the prompt's SHA-256
}

// findOrphans reads every cassette under the roots (one folder per job) and
// returns those whose prompt version differs from want[job], in path order,
// and a note for every file it can't account for: unreadable, not named by its
// own hash, in a folder that isn't its job's, or an earlier version of a job a
// prompt change doesn't re-record. It changes nothing.
func findOrphans(roots []string, want map[string]string) (found []orphan, unexpected []string, err error) {
	for _, root := range roots {
		if protectedRoot(root) {
			return nil, nil, fmt.Errorf("%s holds the release run's answers, which are never listed for deletion (ADR 0029)", filepath.ToSlash(root))
		}
		jobs, err := os.ReadDir(root)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		for _, j := range jobs {
			if !j.IsDir() {
				continue
			}
			dir := filepath.Join(root, j.Name())
			files, err := os.ReadDir(dir)
			if err != nil {
				return nil, nil, err
			}
			for _, f := range files {
				path := filepath.ToSlash(filepath.Join(dir, f.Name()))
				if f.IsDir() || filepath.Ext(f.Name()) != ".json" {
					unexpected = append(unexpected, path+": not a cassette file")
					continue
				}
				b, err := os.ReadFile(filepath.Join(dir, f.Name()))
				if err != nil {
					return nil, nil, err
				}
				var c llm.Cassette
				if err := json.Unmarshal(b, &c); err != nil {
					unexpected = append(unexpected, path+": "+err.Error())
					continue
				}
				switch {
				case c.Request.Job != j.Name():
					unexpected = append(unexpected, fmt.Sprintf("%s: records job %q, not its folder's", path, c.Request.Job))
				case strings.TrimSuffix(f.Name(), ".json") != c.Hash:
					unexpected = append(unexpected, path+": not named by its own hash")
				case c.Request.Prompt.Version == want[c.Request.Job]:
					// current
				case !slices.Contains(reRecorded, c.Request.Job):
					unexpected = append(unexpected, fmt.Sprintf("%s: prompt %s, models.yaml selects %q", path, c.Request.Prompt.Version, want[c.Request.Job]))
				default:
					found = append(found, orphan{Path: path, Job: c.Request.Job, Version: c.Request.Prompt.Version, SHA: c.Request.Prompt.SHA256})
				}
			}
		}
	}
	slices.SortFunc(found, func(a, b orphan) int { return strings.Compare(a.Path, b.Path) })
	slices.Sort(unexpected)
	return found, unexpected, nil
}

// orphansCommand lists every cassette whose prompt version models.yaml no
// longer selects for its job, whole and grouped by folder, for a person to
// approve before anything is deleted (CLAUDE.md, rule 9). It deletes
// nothing. ok is false when a file in a cassette folder can't be accounted
// for, which a person must look at before approving any deletion.
func orphansCommand(args []string, stdout, stderr io.Writer) (bool, error) {
	flags := flag.NewFlagSet("orphans", flag.ContinueOnError)
	flags.SetOutput(stderr)
	if err := flags.Parse(args); err != nil {
		return false, errUsage
	}
	if flags.NArg() > 0 {
		return false, fmt.Errorf("%w: unexpected %q", errUsage, flags.Arg(0))
	}
	cfg, err := llm.DefaultConfig()
	if err != nil {
		return false, err
	}
	want := map[string]string{}
	for name, j := range cfg.Jobs {
		want[name] = j.PromptVersion
	}
	found, unexpected, err := findOrphans(cassetteRoots, want)
	if err != nil {
		return false, err
	}

	type key struct{ folder, version string }
	counts := map[key]int{}
	var folders []string
	for _, o := range found {
		k := key{filepath.ToSlash(filepath.Dir(o.Path)), o.Version}
		if counts[k] == 0 {
			folders = append(folders, k.folder+"\x00"+k.version)
		}
		counts[k]++
	}
	slices.Sort(folders)
	fmt.Fprintf(stdout, "%d cassettes under a prompt version models.yaml no longer selects:\n", len(found))
	for _, f := range folders {
		folder, version, _ := strings.Cut(f, "\x00")
		fmt.Fprintf(stdout, "  %-62s %s  %d\n", folder, version, counts[key{folder, version}])
	}
	fmt.Fprintln(stdout)
	last := ""
	for _, o := range found {
		if d := filepath.ToSlash(filepath.Dir(o.Path)); d != last {
			fmt.Fprintf(stdout, "%s (selects %s)\n", d, want[o.Job])
			last = d
		}
		fmt.Fprintf(stdout, "  %s  %s  prompt %s %s\n", filepath.Base(o.Path), o.Job, o.Version, shortSHA(o.SHA))
	}
	if len(unexpected) > 0 {
		fmt.Fprintf(stdout, "\n%d files this command can't account for; look at each before approving a deletion:\n", len(unexpected))
		for _, u := range unexpected {
			fmt.Fprintln(stdout, "  "+u)
		}
		return false, nil
	}
	fmt.Fprintln(stdout, "\nnothing is deleted by this command")
	return true, nil
}

func shortSHA(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}
