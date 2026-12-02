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
	// TruthLine names each draft line's truth fact ID, where the truth has one.
	TruthLine map[string]string
	// Missing are the packet checklist's missing documents.
	Missing []string
}

// AdjudicateAll adjudicates and routes every claim the replay made a draft
// for, on the truth's cover, with the pack the truth's policy period selects.
func AdjudicateAll(res Result, packets []Packet, cfg review.Config) ([]ClaimAdjudication, error) {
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
	answers := map[string]*jobs.Classification{}
	for _, r := range res.ClassifierRun.Results {
		got := r.Got
		answers[r.Item.Packet] = &got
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
			ClaimedPaise: pd.Input.Claim.ClaimedPaise, Draft: pd.Draft, Classification: answers[pd.Packet],
			Source:               review.SourceSingle,
			MissingDocuments:     pageTypeNames(jobs.Missing(jobs.Checklist(jobs.PartTypes(pd.Input.Parts), pd.Context))),
			PagesInstructionText: pagesInstruction,
		}
		o, err := agent.Adjudicate(pack, cover, ix, cfg, claim)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", pd.Packet, err)
		}
		names := map[string]string{}
		for label, w := range pairDraftLines(pd.Draft, pk.Truth) {
			names[label] = w.fact.ID
		}
		out = append(out, ClaimAdjudication{
			Packet: pd.Packet, Group: pd.Group, Draft: pd, Classification: answers[pd.Packet],
			Outcome: o, Truth: truth, TruthFacts: e.Facts.Lines, TruthLine: names, Missing: claim.MissingDocuments,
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
