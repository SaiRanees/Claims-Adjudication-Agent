package agent

import (
	"errors"
	"fmt"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// check_waiting_period's answer (week 5, session 6). The engine's eligibility step exports no
// function a tool can call, and internal/rules stays unchanged this session, so this is the
// same test written over what the pack exports: each eligibility rule's target, its wait and
// its waivers, tested from each tranche's continuous-cover date. TestWaitingPeriodsAgreeWithTheEngine
// holds it to the engine on every golden case. It carries dates and rule IDs, never an amount:
// a tranche is named by when its cover began, not by its sum insured.

// The eligibility rules' targets that don't name a listed group (internal/rules).
const (
	targetAnyIllness  = "any-illness"
	targetPreExisting = "pre-existing"
)

// Why an applicable wait doesn't hold the admission.
const (
	WaivedNone            = "none"
	WaivedAccident        = "accident"
	WaivedContinuousCover = "continuous_cover"
)

// Wait is one waiting period that applies to the condition, tested on one tranche.
type Wait struct {
	RuleID    string `json:"rule_id"`
	Clause    string `json:"clause"`
	AppliesTo string `json:"applies_to"`
	// EndsOn is the wait's last day; TestedOn the day tested against it, the admission or,
	// for the first days' wait, the onset when the claim prints one.
	EndsOn   string `json:"ends_on"`
	TestedOn string `json:"tested_on"`
	// Inside says the tested day falls inside the wait and no waiver lifts it.
	Inside bool   `json:"inside"`
	Waived string `json:"waived"`
}

// TrancheWaits are the waits on one part of the sum insured, named by the day its continuous
// cover began.
type TrancheWaits struct {
	ContinuousSince string `json:"continuous_since"`
	Waits           []Wait `json:"waits"`
	InsideAWait     bool   `json:"inside_a_wait"`
}

// WaitingCheck is check_waiting_period's answer.
type WaitingCheck struct {
	Admission   string         `json:"admission"`
	Onset       *string        `json:"onset"`
	ListedGroup *string        `json:"listed_group"`
	PreExisting bool           `json:"pre_existing"`
	Accident    bool           `json:"accident"`
	Tranches    []TrancheWaits `json:"tranches"`
	// EveryTrancheInsideAWait says no part of the cover is past its waits: the engine would
	// propose a denial, which a person decides.
	EveryTrancheInsideAWait bool `json:"every_tranche_inside_a_wait"`
	// OnsetBeforeCover says the illness began before a tranche's cover, on a condition not
	// called pre-existing: possibly an undeclared one, which a person decides.
	OnsetBeforeCover bool `json:"onset_before_cover"`
}

// WaitingPeriods tests the pack's waiting periods against the admission for a condition: its
// Excl02 group (empty when not listed), whether it is pre-existing or an accident, and its
// onset (the zero Date when none is printed). It mirrors the engine's eligibility step.
func WaitingPeriods(pack *rules.Pack, cover rules.Cover, admission rules.Date, c rules.Condition) (WaitingCheck, error) {
	if pack == nil {
		return WaitingCheck{}, errors.New("agent: no rule pack")
	}
	if admission.IsZero() {
		return WaitingCheck{}, errors.New("the claim has no admission date")
	}
	step, ok := pack.Step(rules.StepCheckEligibility)
	if !ok {
		return WaitingCheck{}, errors.New("agent: the pack has no eligibility step")
	}
	out := WaitingCheck{Admission: admission.String(), PreExisting: c.PreExisting, Accident: c.Accident, Tranches: []TrancheWaits{}}
	if !c.Onset.IsZero() {
		s := c.Onset.String()
		out.Onset = &s
	}
	if c.ListedGroup != "" {
		g := c.ListedGroup
		out.ListedGroup = &g
	}
	out.EveryTrancheInsideAWait = len(cover.Tranches) > 0
	for _, t := range cover.Tranches {
		if !c.Onset.IsZero() && !c.PreExisting && c.Onset.Before(t.ContinuousSince) {
			out.OnsetBeforeCover = true
		}
		tw := TrancheWaits{ContinuousSince: t.ContinuousSince.String(), Waits: []Wait{}}
		for _, r := range step.Rules {
			var applies bool
			switch r.AppliesTo {
			case targetAnyIllness:
				applies = true
			case targetPreExisting:
				applies = c.PreExisting
			default:
				applies = r.AppliesTo != "" && c.ListedGroup == r.AppliesTo
			}
			if !applies {
				continue
			}
			test := admission
			if r.AppliesTo == targetAnyIllness && !c.Onset.IsZero() {
				test = c.Onset
			}
			end, err := waitEnd(t.ContinuousSince, r.Days, r.Months)
			if err != nil {
				return WaitingCheck{}, fmt.Errorf("agent: %s: %w", r.ID, err)
			}
			w := Wait{RuleID: r.ID, Clause: r.Clause, AppliesTo: r.AppliesTo, EndsOn: end.String(), TestedOn: test.String(), Waived: WaivedNone}
			switch {
			case r.WaivedForAccident && c.Accident:
				w.Waived = WaivedAccident
			case test.Before(t.ContinuousSince) || test.After(end):
			case r.WaivedAfterMonths > 0:
				waiver, err := waitEnd(t.ContinuousSince, 0, r.WaivedAfterMonths)
				if err != nil {
					return WaitingCheck{}, fmt.Errorf("agent: %s: %w", r.ID, err)
				}
				if admission.After(waiver) {
					w.Waived = WaivedContinuousCover
				} else {
					w.Inside = true
				}
			default:
				w.Inside = true
			}
			tw.InsideAWait = tw.InsideAWait || w.Inside
			tw.Waits = append(tw.Waits, w)
		}
		out.EveryTrancheInsideAWait = out.EveryTrancheInsideAWait && tw.InsideAWait
		out.Tranches = append(out.Tranches, tw)
	}
	return out, nil
}

// waitEnd is the last day of a wait of days or months from since: (since − 1 day) + the wait,
// as the engine counts it.
func waitEnd(since rules.Date, days, months int64) (rules.Date, error) {
	day, err := since.AddDays(-1)
	if err != nil {
		return rules.Date{}, err
	}
	if days > 0 {
		return day.AddDays(int(days))
	}
	return day.AddMonths(int(months))
}
