package extraction

import (
	"fmt"
	"slices"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/agent"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

// The dev half through the engine and routing (week 5, session 2): each claim's
// draft and classification, as the replay made them, adjudicated on the
// truth's cover and routed, beside the engine run on the truth's own facts.
// It prints; it gates nothing but its shape. The end-to-end eval (session 7)
// scores it.

// ClaimAdjudication is one claim through the classifier, the engine and
// routing, with the engine's result on the truth's facts beside it.
type ClaimAdjudication struct {
	Packet string
	Group  string
	Draft  PacketDraft
	// Classification is the classifier's answer, or nil on a miss.
	Classification *jobs.Classification
	Outcome        agent.Outcome
	// Truth is the engine on the truth's facts, cover and pack, and
	// TruthFacts the truth's engine lines.
	Truth      rules.Result
	TruthFacts []datagen.LineSpec
	// TruthInput is the truth's engine facts, and Pack and Cover what both
	// the claim and the truth ran on: the end-to-end eval's stricter count
	// reruns the engine with one truth value at a time (week 6, session 1).
	TruthInput rules.Facts
	Pack       *rules.Pack
	Cover      rules.Cover
	// TruthLine names each draft line's truth fact ID, where the truth has one,
	// and TruthFile each truth fact's bill: the file that prints it.
	TruthLine map[string]string
	TruthFile map[string]string
	// Printed names the truth line each draft line prints. It differs from
	// TruthLine for a planted repeat, which prints "<line>-repeat" and has no
	// engine fact (week 7, item 10).
	Printed map[string]string
	// Missing are the packet checklist's missing documents.
	Missing []string
}

// ModeAnswers is one agent mode's classification of each claim, by packet: the
// single call's answer or the loop's submission, and for the loop whether the
// run ended at its turn limit or token budget with no answer (ADR 0020).
type ModeAnswers struct {
	// Source is review.SourceSingle or review.SourceLoop; routing reads each
	// source's own confidence floor.
	Source string
	// Answers is each packet's classification; a packet with none (a cassette
	// miss) is adjudicated with no classification.
	Answers map[string]*jobs.Classification
	// StepLimit marks the loop runs that ended at a limit.
	StepLimit map[string]bool
}

// SingleAnswers are the single call's answers in a run.
func SingleAnswers(res Result) ModeAnswers {
	m := ModeAnswers{Source: review.SourceSingle, Answers: map[string]*jobs.Classification{}, StepLimit: map[string]bool{}}
	for _, r := range res.ClassifierRun.Results {
		got := r.Got
		m.Answers[r.Item.Packet] = &got
	}
	return m
}

// LoopAnswers are the loop's submissions in a run, as the workflow's
// AdjudicateClaim reads them.
func LoopAnswers(ev LoopEval) ModeAnswers {
	m := ModeAnswers{Source: review.SourceLoop, Answers: map[string]*jobs.Classification{}, StepLimit: map[string]bool{}}
	for _, r := range ev.Results {
		got := r.Run.Classification
		m.Answers[r.Item.Packet] = &got
		m.StepLimit[r.Item.Packet] = r.Run.End.StepLimit()
	}
	return m
}

// AdjudicateAll adjudicates and routes every claim the replay made a draft
// for, on the single call's answers.
func AdjudicateAll(res Result, packets []Packet, cfg review.Config) ([]ClaimAdjudication, error) {
	return AdjudicateMode(res, packets, cfg, SingleAnswers(res))
}

// AdjudicateMode adjudicates and routes every claim the replay made a draft
// for on one mode's answers, on the truth's cover, with the pack the truth's
// policy period selects, as the workflow's AdjudicateClaim does.
func AdjudicateMode(res Result, packets []Packet, cfg review.Config, mode ModeAnswers) ([]ClaimAdjudication, error) {
	reg, err := rulepacks.Registry()
	if err != nil {
		return nil, err
	}
	ix, err := policy.ForWording(wordingUIN)
	if err != nil {
		return nil, err
	}
	byID := map[string]Packet{}
	for _, pk := range packets {
		byID[pk.ID] = pk
	}
	classified := map[string]ClassifiedPacket{}
	for _, c := range res.Classified {
		classified[c.Packet.ID] = c
	}
	var out []ClaimAdjudication
	for _, pd := range res.Drafts {
		pk, ok := byID[pd.Packet]
		if !ok {
			return nil, fmt.Errorf("no packet %s for its draft", pd.Packet)
		}
		e := pk.Truth.Engine
		period, cover, facts, err := datagen.EngineInput(e.Policy, e.Cover, e.Facts)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", pd.Packet, err)
		}
		pack, err := reg.Select(period, facts.Admission)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", pd.Packet, err)
		}
		truth, err := rules.Adjudicate(pack, facts, cover)
		if err != nil {
			return nil, fmt.Errorf("%s: the engine on the truth: %w", pd.Packet, err)
		}
		pagesInstruction := slices.ContainsFunc(classified[pd.Packet].Pages, func(p jobs.ClassifiedPage) bool {
			return len(p.CodeInstructionLike) > 0 || len(p.ModelInstructionLike) > 0
		})
		claim := agent.Claim{
			ClaimedPaise: pd.Input.Claim.ClaimedPaise, Draft: pd.Draft, Classification: mode.Answers[pd.Packet],
			Source: mode.Source, StepLimit: mode.StepLimit[pd.Packet],
			MissingDocuments:     pageTypeNames(jobs.Missing(jobs.Checklist(jobs.PartTypes(pd.Input.Parts), pd.Context))),
			PagesInstructionText: pagesInstruction,
		}
		o, err := agent.Adjudicate(pack, cover, ix, cfg, claim)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", pd.Packet, err)
		}
		names, printed := map[string]string{}, map[string]string{}
		for label, w := range pairDraftLines(pd.Draft, pk.Truth) {
			names[label], printed[label] = w.fact.ID, w.line.Line
		}
		files := map[string]string{}
		for _, b := range pk.Truth.Bills {
			for _, l := range b.Lines {
				files[l.Line] = b.File
			}
		}
		out = append(out, ClaimAdjudication{
			Packet: pd.Packet, Group: pd.Group, Draft: pd, Classification: mode.Answers[pd.Packet],
			Outcome: o, Truth: truth, TruthFacts: e.Facts.Lines, TruthInput: facts, Pack: pack, Cover: cover,
			TruthLine: names, TruthFile: files, Printed: printed, Missing: claim.MissingDocuments,
		})
	}
	return out, nil
}

func pageTypeNames(ts []jobs.PageType) []string {
	out := make([]string, 0, len(ts))
	for _, t := range ts {
		out = append(out, string(t))
	}
	return out
}

// LineDifference is one line whose payable differs between the pipeline's
// facts and the truth's, with what the engine ran it as on each side
// (category/list/treatment[:eye]).
type LineDifference struct {
	Label, TruthID      string
	Description         string
	Got, Want           string
	GotPaise, WantPaise int64
}

// LineDifferences lists the lines of a computed claim whose payable differs
// from the truth's, in the engine's line order.
func (a ClaimAdjudication) LineDifferences() []LineDifference {
	if a.Outcome.Result == nil || a.Outcome.Facts == nil {
		return nil
	}
	truthPay := map[string]int64{}
	for _, l := range a.Truth.Lines {
		truthPay[l.ID] = int64(l.Payable)
	}
	truthFact := map[string]datagen.LineSpec{}
	for _, f := range a.TruthFacts {
		truthFact[f.ID] = f
	}
	gotFact := map[string]rules.Line{}
	for _, l := range a.Outcome.Facts.Lines {
		gotFact[l.ID] = l
	}
	desc := map[string]string{}
	for _, l := range a.Draft.Draft.Lines {
		desc[l.Label] = l.Description.Text
	}
	var out []LineDifference
	for _, l := range a.Outcome.Result.Lines {
		tid, ok := a.TruthLine[l.ID]
		want, has := truthPay[tid]
		if ok && has && want == int64(l.Payable) {
			continue
		}
		g, t := gotFact[l.ID], truthFact[tid]
		out = append(out, LineDifference{
			Label: l.ID, TruthID: tid, Description: desc[l.ID],
			Got:      fmt.Sprintf("%s/%s/%s%s", g.Category, orNone(g.ItemList), orNone(string(g.Treatment.Kind)), eyeOf(string(g.Treatment.Eye))),
			Want:     fmt.Sprintf("%s/%s/%s%s", t.Category, orNone(t.ItemList), orNone(t.Treatment.Kind), eyeOf(t.Treatment.Eye)),
			GotPaise: int64(l.Payable), WantPaise: want,
		})
	}
	return out
}

func orNone(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func eyeOf(s string) string {
	if s == "" {
		return ""
	}
	return ":" + s
}
