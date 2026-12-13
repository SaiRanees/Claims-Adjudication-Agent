package endtoend

import (
	"errors"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
)

// baseline is a small report of the shape a run writes.
func baseline() Report {
	mode := func(exact int) ModeMetrics {
		return ModeMetrics{
			Claims: 57, Computed: Ratio{N: 54, Of: 57}, RoutedWithoutRun: 3,
			Payable: Ratio{N: exact, Of: 57}, GoldenPayable: Ratio{N: 18, Of: 22}, Lines: Ratio{N: 700, Of: 753},
			SilentErrorsStrict: 2,
			Routed:             Ratio{N: 56, Of: 57}, Reasons: map[string]int{"condition_judgment": 20},
			Path: Usage{Requests: 700}, Own: Usage{Requests: 57},
			Differ: []ClaimDiff{}, NotComputed: []ClaimNoRun{},
		}
	}
	m := Metrics{
		Claims: 57, GoldenClaims: 22,
		Modes:          map[string]ModeMetrics{ModeSingle: mode(42), ModeLoop: mode(44)},
		FixturesPassed: Ratio{N: 3, Of: 4}, FixtureLines: []extraction.FixtureLine{}, Misses: []extraction.Miss{},
	}
	return Report{
		Format: ReportFormat, Run: RunInfo{StartedAt: "2026-12-03T08:00:00Z", Commit: "0123456789abcdef"},
		Setup: Setup{Half: extraction.HalfDev}, Metrics: m, Verdict: Decide(m.Modes[ModeSingle], m.Modes[ModeLoop]),
	}
}

// TestThresholdsHoldWhatTheyShould: a report's thresholds pin the claim counts
// and denominators, floor the scores and cap both silent-error counts in each
// mode, and hold nothing that only describes a run (routing, reasons, cost).
func TestThresholdsHoldWhatTheyShould(t *testing.T) {
	th, err := GenerateThresholds(baseline())
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"/metrics/claims", "/metrics/golden_claims", "/metrics/modes/single/claims",
		"/metrics/modes/loop/payable/of", "/metrics/modes/single/golden_payable/of", "/metrics/modes/loop/lines/of",
		"/metrics/modes/single/computed/of", "/metrics/fixtures_passed/of"} {
		if _, ok := th.Pinned[k]; !ok {
			t.Errorf("%s isn't pinned", k)
		}
	}
	for _, k := range []string{"/metrics/modes/single/payable/n", "/metrics/modes/loop/golden_payable/n",
		"/metrics/modes/single/lines/n", "/metrics/modes/loop/computed/n", "/metrics/fixtures_passed/n"} {
		if _, ok := th.Floors[k]; !ok {
			t.Errorf("%s isn't floored", k)
		}
	}
	for _, k := range []string{"/metrics/modes/single/silent_errors", "/metrics/modes/loop/silent_errors_ignoring_incomplete_packet",
		"/metrics/modes/single/silent_errors_strict", "/metrics/modes/loop/silent_errors_strict"} {
		if _, ok := th.Ceilings[k]; !ok {
			t.Errorf("%s isn't capped", k)
		}
	}
	for _, set := range []map[string]int64{th.Pinned, th.Floors, th.Ceilings} {
		for k := range set {
			for _, loose := range []string{"/routed", "/reasons", "/path", "/own", "/shared", "routed_without_run"} {
				if strings.Contains(k, loose) {
					t.Errorf("%s is held, but only describes a run", k)
				}
			}
		}
	}
	if short, err := CheckThresholds(th, baseline()); err != nil || len(short) != 0 {
		t.Errorf("the baseline falls short of its own thresholds: %v %v", short, err)
	}
	dirty := baseline()
	dirty.Run.Dirty = true
	if _, err := GenerateThresholds(dirty); !errors.Is(err, extraction.ErrDirtyBaseline) {
		t.Errorf("a dirty report made thresholds: %v", err)
	}
}

// TestDegradedKeysAreHeld: the degraded set's packets and denominators are pinned, its scores floored
// and its wrong amounts, silent errors and misses capped, and what only describes a run, or is
// already held on the dev half (the clean figures), is not.
func TestDegradedKeysAreHeld(t *testing.T) {
	r := baseline()
	fig := DegradedFigures{Computed: Ratio{N: 23, Of: 25}, Payable: Ratio{N: 22, Of: 25}, Routed: Ratio{N: 25, Of: 25}}
	r.Metrics.Degraded = &DegradedMetrics{
		Claims: 25, Pages: extraction.Ratio{N: 189, Of: 189}, Parts: extraction.Ratio{N: 142, Of: 142},
		PagesWithoutTextLayer: 189, LineRecall: extraction.Ratio{N: 318, Of: 318}, AmountExact: extraction.Ratio{N: 318, Of: 318},
		WrongAmounts: 1, WrongAmountsAgreed: 1,
		SecondPass: SecondPassMetrics{Ranges: 56, Agreed: 55, Differed: 1, Pairs: 56, ByteIdentical: 52},
		Modes:      map[string]DegradedMode{ModeSingle: {Degraded: fig, Clean: fig}, ModeLoop: {Degraded: fig, Clean: fig}},
		MissCount:  0,
	}
	th, err := GenerateThresholds(r)
	if err != nil {
		t.Fatal(err)
	}
	has := func(set map[string]int64, k string) {
		t.Helper()
		if _, ok := set[k]; !ok {
			t.Errorf("%s isn't held in the set it belongs to", k)
		}
	}
	for _, k := range []string{"claims", "pages_without_text_layer", "page_types/of", "parts_exact/of", "line_recall/of",
		"amount_exact/of", "second_pass/ranges", "modes/single/degraded/payable/of", "modes/loop/degraded/computed/of"} {
		has(th.Pinned, "/metrics/degraded/"+k)
	}
	for _, k := range []string{"page_types/n", "parts_exact/n", "line_recall/n", "amount_exact/n", "second_pass/agreed",
		"modes/single/degraded/payable/n", "modes/loop/degraded/computed/n"} {
		has(th.Floors, "/metrics/degraded/"+k)
	}
	for _, k := range []string{"wrong_amounts", "miss_count", "modes/single/degraded/silent_errors",
		"modes/loop/degraded/silent_errors_strict", "modes/single/degraded/silent_errors_ignoring_incomplete_packet"} {
		has(th.Ceilings, "/metrics/degraded/"+k)
	}
	for _, set := range []map[string]int64{th.Pinned, th.Floors, th.Ceilings} {
		for k := range set {
			if !strings.HasPrefix(k, "/metrics/degraded/") {
				continue
			}
			for _, loose := range []string{"/clean/", "/routed", "byte_identical", "wrong_amounts_", "second_pass/differed", "second_pass/pairs"} {
				if strings.Contains(k, loose) {
					t.Errorf("%s is held, but only describes a run", k)
				}
			}
		}
	}
	if short, err := CheckThresholds(th, r); err != nil || len(short) != 0 {
		t.Errorf("the report falls short of its own thresholds: %v %v", short, err)
	}
}

// TestAWorseEndToEndReportIsRejected builds a deliberately worse report (one
// payable fewer exact and one more strict silent error in the loop, one more
// silent error in the single call, a
// claim dropped, a fixture failing and one cassette miss for the loop) and sees
// the gate fail it on every count, and the writer refuse thresholds made from it.
func TestAWorseEndToEndReportIsRejected(t *testing.T) {
	th, err := GenerateThresholds(baseline())
	if err != nil {
		t.Fatal(err)
	}
	worse := baseline()
	worse.Run.StartedAt = "2026-12-04T08:00:00Z"
	loop := worse.Metrics.Modes[ModeLoop]
	loop.Payable.N--
	loop.SilentErrorsStrict++
	worse.Metrics.Modes[ModeLoop] = loop
	single := worse.Metrics.Modes[ModeSingle]
	single.SilentErrors++
	single.Claims, single.Payable.Of = 56, 56
	worse.Metrics.Modes[ModeSingle] = single
	worse.Metrics.FixturesPassed.N--
	worse.Metrics.Misses = []extraction.Miss{{Job: "agent_loop", Model: "gemini-3.5-flash-lite", Packet: "seeded-medical-09", What: "turn 2"}}

	short, err := CheckThresholds(th, worse)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"/metrics/modes/loop/payable/n: 43 in this run, below the floor of 44",
		"/metrics/modes/single/silent_errors: 1 in this run, above the ceiling of 0",
		"/metrics/modes/loop/silent_errors_strict: 3 in this run, above the ceiling of 2",
		"/metrics/modes/single/claims: 56 in this run, pinned at 57",
		"/metrics/modes/single/payable/of: 56 in this run, pinned at 57",
		"/metrics/fixtures_passed/n: 2 in this run, below the floor of 3",
		"1 cassette misses for the worker's jobs, 0 allowed",
	} {
		found := false
		for _, s := range short {
			found = found || s == want
		}
		if !found {
			t.Errorf("the gate doesn't say %q; it says %v", want, short)
		}
	}
	next, err := GenerateThresholds(worse)
	if err != nil {
		t.Fatal(err)
	}
	if refused := extraction.NotLowered(th, next); len(refused) == 0 {
		t.Error("the writer would accept thresholds made from the worse report")
	}
}
