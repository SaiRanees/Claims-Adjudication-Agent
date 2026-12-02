package extraction

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// ThresholdsPath is the dev half's thresholds, from the repo root. The file is
// written only by `go run ./cmd/evalrunner thresholds`, from a clean-tree
// report, and never edited by hand or lowered (CLAUDE.md, rule 9).
var ThresholdsPath = filepath.Join("evals", "thresholds.yaml")

// ThresholdsFormat is the version of the thresholds file's layout.
const ThresholdsFormat = 1

// Thresholds are what a run of the extraction eval on the dev half must at
// least reach. Keys are the JSON paths of a report's metrics, so a number in
// the report and its threshold share a name.
//
// A report that is merely the latest report passes `--check` by being what the
// replay reproduces, however poor it is. The thresholds are the part that can't
// be replaced by a worse report: a denominator that shrinks, a score below its
// floor, a silent error or a miss for a job the worker runs.
type Thresholds struct {
	Format int    `yaml:"format"`
	Half   string `yaml:"half"`
	// Report names the report the thresholds were made from. It is provenance:
	// two reports with the same metrics make the same thresholds.
	Report string `yaml:"report"`
	// Pinned are denominators and counts of what was scored: a run must report
	// exactly these, so a run that scores fewer bills or pages can't pass.
	Pinned map[string]int64 `yaml:"pinned"`
	// Floors are the scores' numerators: a run must report at least these.
	Floors map[string]int64 `yaml:"floors"`
	// Ceilings are counts that must not rise: silent errors, failed answers and
	// the like.
	Ceilings map[string]int64 `yaml:"ceilings"`
	// MaxWorkerJobMisses is how many requests without a cassette the worker's
	// jobs may have. A compare variant's misses don't count.
	MaxWorkerJobMisses int `yaml:"max_worker_job_misses"`
}

// The counts a run pins besides every denominator (a ratio's "of"): how many
// packets, pages, bills and summaries it scored.
var pinnedCounts = map[string]bool{"packets": true, "pages": true, "bills": true, "summaries": true}

// The counts a run must not raise: each is something going wrong.
var ceilingCounts = map[string]bool{
	"silent_errors": true, "failed_answers": true, "bills_failed": true, "bills_without_truth": true,
	"bills_not_found": true, "schema_failures": true, "summaries_failed": true, "summaries_without_truth": true,
	"summaries_not_found": true, "annexure_unlisted_with_a_candidate": true, "implant_candidates_on_other_lines": true,
	"checklist_surgery_differs_from_truth": true, "checklist_implant_differs_from_truth": true, "packets_skipped": true,
	"amounts_grounded_on_the_page_not_on_the_row": true,
}

type thresholdKind int

const (
	notThresholded thresholdKind = iota
	pinned
	floor
	ceiling
)

// kindOf says how a metric is held. Only the sections that score the pipeline
// are held; what the packets print, usage, the model comparison, the confusion
// matrix and the flag counts describe a run rather than judge it.
func kindOf(path string, ints map[string]int64) thresholdKind {
	seg := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(seg) < 3 || seg[0] != "metrics" {
		return notThresholded
	}
	if seg[1] == "line_classifier" {
		return classifierKind(seg, path, ints)
	}
	switch seg[1] {
	case "packets", "classification", "lines", "layouts", "facts", "normalization":
	default:
		return notThresholded
	}
	if slices.Contains(seg, "confusion") || slices.Contains(seg, "flags") {
		return notThresholded
	}
	last := seg[len(seg)-1]
	switch {
	case seg[1] == "packets", last == "of", pinnedCounts[last]:
		return pinned
	case last == "n":
		if _, ok := ints[strings.TrimSuffix(path, "n")+"of"]; ok {
			return floor
		}
	case ceilingCounts[last], slices.Contains(seg, "invented"):
		return ceiling
	}
	return notThresholded
}

// classifierCeilings are the line classifier's counts that must not rise: an
// answer invalid after its re-ask, a line the truth has no line for, an item
// on a line the truth doesn't list, a wrong line at confidence 90 or more and a
// wrong condition at confidence 90 or more. What the run did (re-asks,
// disagreements, the code rules applied, the right and wrong by confidence)
// describes it and isn't held.
var classifierCeilings = map[string]bool{
	"invalid": true, "unmatched": true, "false_items": true, "wrong_at_90_or_more": true,
	"condition_wrong_at_90_or_more": true,
}

// classifierKind holds the line classifier's section, which is
// metrics/line_classifier/<group>/...: how many claims and lines it scored and
// every denominator pinned, each score's numerator a floor, and the ceilings
// above (week 5, session 1; ADR 0020).
func classifierKind(seg []string, path string, ints map[string]int64) thresholdKind {
	if len(seg) < 4 || slices.Contains(seg, "disagreements") || slices.Contains(seg, "right_by_confidence") || slices.Contains(seg, "wrong_by_confidence") {
		return notThresholded
	}
	switch last := seg[len(seg)-1]; {
	case last == "of", last == "claims", last == "lines":
		return pinned
	case last == "n":
		if _, ok := ints[strings.TrimSuffix(path, "n")+"of"]; ok {
			return floor
		}
	case classifierCeilings[last]:
		return ceiling
	}
	return notThresholded
}

// metricInts is every whole number in a report's metrics, by JSON path.
func metricInts(m Metrics) (map[string]int64, error) {
	b, err := json.Marshal(struct {
		Metrics Metrics `json:"metrics"`
	}{m})
	if err != nil {
		return nil, err
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	flat := map[string]string{}
	flatten("", v, flat)
	out := make(map[string]int64, len(flat))
	for k, s := range flat {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			out[k] = n
		}
	}
	return out, nil
}

// workerMisses counts the report's misses for the jobs the worker runs, which
// Setup.Jobs lists. A compare variant is in Setup.Compare, and exempt.
func workerMisses(r Report) int {
	n := 0
	for _, m := range r.Metrics.Misses {
		if slices.ContainsFunc(r.Setup.Jobs, func(j JobSetup) bool { return j.Job == m.Job && j.Model == m.Model }) {
			n++
		}
	}
	return n
}

// ErrDirtyBaseline is a report made from a tree with uncommitted changes, which
// can't be a baseline: its commit doesn't say what produced it.
var ErrDirtyBaseline = errors.New("a baseline comes from a run on a clean tree")

// GenerateThresholds makes the thresholds a report sets: every denominator
// pinned at its value, every score floored at its numerator, every count that
// must not rise capped at its value, and no misses for the worker's jobs. There
// is no slack: the replay is deterministic, so a score either reproduces or the
// recording changed.
func GenerateThresholds(r Report) (Thresholds, error) {
	if r.Run.Dirty {
		return Thresholds{}, fmt.Errorf("%w: the report says it ran with uncommitted changes", ErrDirtyBaseline)
	}
	name, err := r.Name()
	if err != nil {
		return Thresholds{}, err
	}
	ints, err := metricInts(r.Metrics)
	if err != nil {
		return Thresholds{}, err
	}
	t := Thresholds{
		Format: ThresholdsFormat, Half: r.Setup.Half, Report: name + ".json",
		Pinned: map[string]int64{}, Floors: map[string]int64{}, Ceilings: map[string]int64{},
	}
	for path, n := range ints {
		switch kindOf(path, ints) {
		case pinned:
			t.Pinned[path] = n
		case floor:
			t.Floors[path] = n
		case ceiling:
			t.Ceilings[path] = n
		case notThresholded:
		}
	}
	return t, nil
}

// sortedKeys returns a map's keys in order.
func sortedKeys(m map[string]int64) []string {
	return slices.Sorted(func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	})
}

// Check lists where a run falls short of the thresholds; none means it holds.
func (t Thresholds) Check(r Report) ([]string, error) {
	ints, err := metricInts(r.Metrics)
	if err != nil {
		return nil, err
	}
	var out []string
	if r.Setup.Half != t.Half {
		out = append(out, fmt.Sprintf("the thresholds are for the %s half, this run is the %s half", t.Half, r.Setup.Half))
	}
	each := func(held map[string]int64, bad func(got, want int64) (bool, string)) {
		for _, path := range sortedKeys(held) {
			got, ok := ints[path]
			if !ok {
				out = append(out, fmt.Sprintf("%s: not in this run, held at %d", path, held[path]))
				continue
			}
			if fails, why := bad(got, held[path]); fails {
				out = append(out, fmt.Sprintf("%s: %d in this run, %s %d", path, got, why, held[path]))
			}
		}
	}
	each(t.Pinned, func(got, want int64) (bool, string) { return got != want, "pinned at" })
	each(t.Floors, func(got, want int64) (bool, string) { return got < want, "below the floor of" })
	each(t.Ceilings, func(got, want int64) (bool, string) { return got > want, "above the ceiling of" })
	if n := workerMisses(r); n > t.MaxWorkerJobMisses {
		out = append(out, fmt.Sprintf("%d cassette misses for the worker's jobs, %d allowed", n, t.MaxWorkerJobMisses))
	}
	return out, nil
}

// SameThresholds lists where two thresholds differ, ignoring which report they
// came from. The thresholds in the repo must be what the latest report makes.
func SameThresholds(want, got Thresholds) []string {
	var out []string
	if want.Half != got.Half {
		out = append(out, fmt.Sprintf("half: %s, want %s", got.Half, want.Half))
	}
	if want.MaxWorkerJobMisses != got.MaxWorkerJobMisses {
		out = append(out, fmt.Sprintf("max_worker_job_misses: %d, want %d", got.MaxWorkerJobMisses, want.MaxWorkerJobMisses))
	}
	for _, set := range []struct {
		name      string
		want, got map[string]int64
	}{{"pinned", want.Pinned, got.Pinned}, {"floors", want.Floors, got.Floors}, {"ceilings", want.Ceilings, got.Ceilings}} {
		keys := map[string]int64{}
		for k := range set.want {
			keys[k] = 0
		}
		for k := range set.got {
			keys[k] = 0
		}
		for _, k := range sortedKeys(keys) {
			w, wok := set.want[k]
			g, gok := set.got[k]
			switch {
			case !gok:
				out = append(out, fmt.Sprintf("%s %s: missing, want %d", set.name, k, w))
			case !wok:
				out = append(out, fmt.Sprintf("%s %s: %d, which the latest report doesn't make", set.name, k, g))
			case w != g:
				out = append(out, fmt.Sprintf("%s %s: %d, want %d", set.name, k, g, w))
			}
		}
	}
	return out
}

// NotLowered lists the ways next would hold a run to less than prev does: a
// pinned value that changed or went, a floor that fell or went, a ceiling that
// rose or went. A threshold added, or a floor raised or ceiling lowered, is
// fine. A change in what is pinned is a decision for a person, who reports it:
// the writer refuses it (CLAUDE.md, rule 9).
func NotLowered(prev, next Thresholds) []string {
	var out []string
	if prev.Half != next.Half {
		out = append(out, fmt.Sprintf("half changed from %s to %s", prev.Half, next.Half))
	}
	if next.MaxWorkerJobMisses > prev.MaxWorkerJobMisses {
		out = append(out, fmt.Sprintf("max_worker_job_misses rose from %d to %d", prev.MaxWorkerJobMisses, next.MaxWorkerJobMisses))
	}
	held := func(name string, p, n map[string]int64, bad func(p, n int64) bool, what string) {
		for _, k := range sortedKeys(p) {
			v, ok := n[k]
			switch {
			case !ok:
				out = append(out, fmt.Sprintf("%s %s: held at %d, now not held at all", name, k, p[k]))
			case bad(p[k], v):
				out = append(out, fmt.Sprintf("%s %s: was %d, would be %d (%s)", name, k, p[k], v, what))
			}
		}
	}
	held("pinned", prev.Pinned, next.Pinned, func(p, n int64) bool { return p != n }, "a pinned denominator changed")
	held("floor", prev.Floors, next.Floors, func(p, n int64) bool { return n < p }, "the floor would fall")
	held("ceiling", prev.Ceilings, next.Ceilings, func(p, n int64) bool { return n > p }, "the ceiling would rise")
	return out
}

const thresholdsHeader = `# Thresholds for the extraction eval on the dev half (CLAUDE.md, rule 9).
#
# Generated by "go run ./cmd/evalrunner thresholds" from the latest committed report
# on a clean tree. Never edit by hand, never lower a floor or change a pinned
# denominator to make a check pass: stop and report. The writer refuses to.
#
# pinned:   a run must report exactly this (denominators, and how many packets, pages,
#           bills and summaries it scored).
# floors:   a run must report at least this many right (a score's numerator).
# ceilings: a run must report no more than this (silent errors, failed answers and the like).
# max_worker_job_misses: requests without a cassette that the worker's jobs may have.
#
# Keys are paths into a report's metrics. There is no slack: the replay is
# deterministic, so a score either reproduces or the recording changed.
`

// YAML is the thresholds as committed: the header, then the sorted keys.
func (t Thresholds) YAML() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(thresholdsHeader)
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(t); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ParseThresholds reads thresholds strictly.
func ParseThresholds(b []byte) (Thresholds, error) {
	var t Thresholds
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&t); err != nil {
		return Thresholds{}, err
	}
	if t.Format != ThresholdsFormat {
		return Thresholds{}, fmt.Errorf("thresholds format %d, want %d", t.Format, ThresholdsFormat)
	}
	if t.Pinned == nil || t.Floors == nil || t.Ceilings == nil {
		return Thresholds{}, errors.New("thresholds: pinned, floors and ceilings must all be present")
	}
	return t, nil
}

// LoadThresholds reads the thresholds file at path.
func LoadThresholds(path string) (Thresholds, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Thresholds{}, err
	}
	t, err := ParseThresholds(b)
	if err != nil {
		return Thresholds{}, fmt.Errorf("%s: %w", path, err)
	}
	return t, nil
}
