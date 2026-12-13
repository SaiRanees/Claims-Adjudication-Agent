package endtoend

import (
	"bytes"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
)

// ThresholdsPath is the end-to-end eval's thresholds, from the repo root. The
// file is written only by `go run ./cmd/evalrunner thresholds --eval endtoend`,
// from a clean-tree report, and never edited by hand or lowered (CLAUDE.md,
// rule 9).
var ThresholdsPath = filepath.Join("evals", "thresholds-endtoend.yaml")

// The scores whose numerator is floored and denominator pinned, in each mode,
// and the fixtures'.
var scored = map[string]bool{"payable": true, "golden_payable": true, "lines": true, "computed": true, "clause_refs": true}

// The counts a mode must not raise.
var ceilings = map[string]bool{"silent_errors": true, "silent_errors_ignoring_incomplete_packet": true, "silent_errors_strict": true}

type kind int

const (
	notHeld kind = iota
	pinned
	floor
	ceiling
)

// kindOf says how a metric is held: how many claims and golden claims were
// scored, and every denominator, pinned; every score's numerator floored; the
// three silent-error counts capped. The share routed, the reasons, requests and
// tokens describe a run and aren't held: routing more is the safe direction,
// and a cost isn't a regression in the payable. The adversarial set is held
// the same way under its own keys, with its caught count floored and its misses
// capped.
func kindOf(path string) kind {
	seg := strings.Split(strings.TrimPrefix(path, "/"), "/")
	switch {
	case len(seg) < 2 || seg[0] != "metrics":
		return notHeld
	case seg[1] == "adversarial":
		return adversarialKind(seg[2:])
	case seg[1] == "degraded":
		return degradedKind(seg[2:])
	case len(seg) == 2 && (seg[1] == "claims" || seg[1] == "golden_claims"):
		return pinned
	case len(seg) == 3 && seg[1] == "fixtures_passed":
		return ratioKind(seg[2])
	case len(seg) == 4 && seg[1] == "modes" && seg[3] == "claims":
		return pinned
	case len(seg) == 4 && seg[1] == "modes" && ceilings[seg[3]]:
		return ceiling
	case len(seg) == 5 && seg[1] == "modes" && scored[seg[3]]:
		return ratioKind(seg[4])
	}
	return notHeld
}

// adversarialKind says how a metric under /metrics/adversarial is held.
func adversarialKind(seg []string) kind {
	switch {
	case len(seg) == 1 && seg[0] == "claims":
		return pinned
	case len(seg) == 1 && seg[0] == "miss_count":
		return ceiling
	case len(seg) == 3 && seg[0] == "modes" && ceilings[seg[2]]:
		return ceiling
	case len(seg) == 4 && seg[0] == "modes" && (seg[2] == "computed" || seg[2] == "payable" || seg[2] == "caught"):
		return ratioKind(seg[3])
	}
	return notHeld
}

// degradedKind says how a metric under /metrics/degraded is held (week 8, session 4: the keys were
// reported only until then). The set's packets, its pages without a text layer, the ranges read
// twice and every denominator are pinned; the extraction's scores, the ranges that agreed and each
// mode's degraded computed and payable counts are floored; wrong amounts, silent errors and cassette
// misses are capped. What describes a run isn't held: how many answer pairs were byte-identical, the
// split of the wrong amounts by what the second pass did (they sum to a held ceiling), the share
// routed, and the clean half of each mode's figures, which the dev half's own keys already hold.
func degradedKind(seg []string) kind {
	switch {
	case len(seg) == 1 && (seg[0] == "claims" || seg[0] == "pages_without_text_layer"):
		return pinned
	case len(seg) == 1 && (seg[0] == "wrong_amounts" || seg[0] == "miss_count"):
		return ceiling
	case len(seg) == 2 && (seg[0] == "page_types" || seg[0] == "parts_exact" || seg[0] == "line_recall" || seg[0] == "amount_exact"):
		return ratioKind(seg[1])
	case len(seg) == 2 && seg[0] == "second_pass" && seg[1] == "ranges":
		return pinned
	case len(seg) == 2 && seg[0] == "second_pass" && seg[1] == "agreed":
		return floor
	case len(seg) == 4 && seg[0] == "modes" && seg[2] == "degraded" && ceilings[seg[3]]:
		return ceiling
	case len(seg) == 5 && seg[0] == "modes" && seg[2] == "degraded" && (seg[3] == "computed" || seg[3] == "payable"):
		return ratioKind(seg[4])
	}
	return notHeld
}

func ratioKind(last string) kind {
	switch last {
	case "of":
		return pinned
	case "n":
		return floor
	}
	return notHeld
}

// metricInts is every whole number in a report's metrics, by JSON path.
func metricInts(m Metrics) (map[string]int64, error) {
	leaves, err := flat(struct {
		Metrics Metrics `json:"metrics"`
	}{m})
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for k, s := range leaves {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			out[k] = n
		}
	}
	return out, nil
}

// GenerateThresholds makes the thresholds a report sets, with no slack: the
// replay is deterministic. A report from a dirty tree can't be a baseline, and
// a worker job's miss is never allowed.
func GenerateThresholds(r Report) (extraction.Thresholds, error) {
	if r.Run.Dirty {
		return extraction.Thresholds{}, fmt.Errorf("%w: the report says it ran with uncommitted changes", extraction.ErrDirtyBaseline)
	}
	name, err := r.Name()
	if err != nil {
		return extraction.Thresholds{}, err
	}
	ints, err := metricInts(r.Metrics)
	if err != nil {
		return extraction.Thresholds{}, err
	}
	t := extraction.Thresholds{
		Format: extraction.ThresholdsFormat, Half: r.Setup.Half, Report: name + ".json",
		Pinned: map[string]int64{}, Floors: map[string]int64{}, Ceilings: map[string]int64{},
	}
	for path, n := range ints {
		switch kindOf(path) {
		case pinned:
			t.Pinned[path] = n
		case floor:
			t.Floors[path] = n
		case ceiling:
			t.Ceilings[path] = n
		case notHeld:
		}
	}
	return t, nil
}

// CheckThresholds lists where a run falls short of the thresholds; none means
// it holds. Every miss in a report is a worker job's (Run keeps no other).
func CheckThresholds(t extraction.Thresholds, r Report) ([]string, error) {
	ints, err := metricInts(r.Metrics)
	if err != nil {
		return nil, err
	}
	var out []string
	if r.Setup.Half != t.Half {
		out = append(out, fmt.Sprintf("the thresholds are for the %s half, this run is the %s half", t.Half, r.Setup.Half))
	}
	each := func(held map[string]int64, bad func(got, want int64) bool, why string) {
		for _, path := range slices.Sorted(func(yield func(string) bool) {
			for k := range held {
				if !yield(k) {
					return
				}
			}
		}) {
			got, ok := ints[path]
			switch {
			case !ok:
				out = append(out, fmt.Sprintf("%s: not in this run, held at %d", path, held[path]))
			case bad(got, held[path]):
				out = append(out, fmt.Sprintf("%s: %d in this run, %s %d", path, got, why, held[path]))
			}
		}
	}
	each(t.Pinned, func(got, want int64) bool { return got != want }, "pinned at")
	each(t.Floors, func(got, want int64) bool { return got < want }, "below the floor of")
	each(t.Ceilings, func(got, want int64) bool { return got > want }, "above the ceiling of")
	if n := len(r.Metrics.Misses); n > t.MaxWorkerJobMisses {
		out = append(out, fmt.Sprintf("%d cassette misses for the worker's jobs, %d allowed", n, t.MaxWorkerJobMisses))
	}
	return out, nil
}

const thresholdsHeader = `# Thresholds for the end-to-end eval on the dev half (CLAUDE.md, rule 9).
#
# Generated by "go run ./cmd/evalrunner thresholds --eval endtoend" from the latest
# committed report in evals/reports/endtoend on a clean tree. Never edit by hand, never
# lower a floor or change a pinned denominator to make a check pass: stop and report.
# The writer refuses to.
#
# pinned:   a run must report exactly this (how many claims and golden claims, and every
#           denominator, in each mode and for the fixtures).
# floors:   a run must report at least this many right (payable, golden payable, line
#           payable, claims computed, fixtures passed).
# ceilings: a run must report no more than this (silent errors, with every reason,
#           ignoring incomplete_packet, and on the stricter count, in each mode).
# max_worker_job_misses: requests without a cassette that the worker's jobs may have,
#           line_classifier and agent_loop included.
#
# /metrics/adversarial/ is the adversarial set, held apart: its claims and denominators
# pinned, its planted problems caught floored, its silent errors and misses capped.
#
# /metrics/degraded/ is the degraded set (ADR 0028), held the same way from week 8's session 4:
# its packets, pages and ranges pinned, the extraction's scores and the degraded runs'
# computed and payable counts floored, wrong amounts, silent errors and misses capped.
#
# Keys are paths into a report's metrics. There is no slack: the replay is deterministic.
`

// ThresholdsYAML is the thresholds as committed: the header, then the sorted keys.
func ThresholdsYAML(t extraction.Thresholds) ([]byte, error) {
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
