package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// What each tool answers. A result is a JSON object of names, IDs, dates, counts and text the
// claim's documents printed: never an amount (TestNoToolResultHoldsMoney). A refusal is an
// error result the model can correct, and its wording is ours, so a result, and with it every
// later request's hash, doesn't depend on a library's messages.

// The Excl02 groups a condition can be in (the wording's transcription, internal/extraction).
var conditionGroups = []string{"listed-24-months", "listed-36-months"}

// respondOne answers one call.
func respondOne(job LoopJob, tools []llm.Tool, s *LoopState, c llm.ToolCall) (llm.ToolResult, error) {
	res := llm.ToolResult{CallID: c.ID, Name: c.Name}
	refuse := func(format string, args ...any) (llm.ToolResult, error) {
		b, err := json.Marshal(struct {
			Error string `json:"error"`
		}{fmt.Sprintf(format, args...)})
		res.Content, res.IsError = b, true
		return res, err
	}
	answer := func(v any) (llm.ToolResult, error) {
		b, err := json.Marshal(v)
		res.Content = b
		return res, err
	}
	if s.Submitted != nil {
		return refuse("the adjudication is already submitted; nothing more is needed")
	}
	if c.Name == ToolSubmitAdjudication {
		// Every submission counts, one whose arguments break the schema too.
		return submit(job, s, res, c.Arguments)
	}
	if err := llm.CheckCalls(llm.Request{Tools: tools}, []llm.ToolCall{c}); err != nil {
		if errors.Is(err, llm.ErrMalformedCall) {
			return refuse("the arguments don't fit %s's parameters: %s", c.Name, strings.TrimPrefix(err.Error(), llm.ErrMalformedCall.Error()+": "))
		}
		return llm.ToolResult{}, err
	}
	switch c.Name {
	case ToolGetClaimFacts:
		var a struct {
			Section string `json:"section"`
		}
		if err := json.Unmarshal(c.Arguments, &a); err != nil {
			return llm.ToolResult{}, err
		}
		in := extraction.ClassifierInputOf(job.Draft)
		switch a.Section {
		case "condition_and_stay":
			return answer(struct {
				Condition extraction.ClassifierCondition `json:"condition"`
				Stay      []extraction.ClassifierSegment `json:"stay"`
			}{in.Condition, in.Stay})
		case "lines":
			return answer(struct {
				Lines []extraction.ClassifierLine `json:"lines"`
			}{in.Lines})
		}
		return answer(in)

	case ToolLookupItemList:
		var a struct {
			Text string `json:"text"`
			List string `json:"list"`
		}
		if err := json.Unmarshal(c.Arguments, &a); err != nil {
			return llm.ToolResult{}, err
		}
		return answer(lookup(job.Index, a.List, a.Text))

	case ToolCheckWaitingPeriod:
		var a struct {
			ItemID      *string `json:"condition_item_id"`
			PreExisting bool    `json:"pre_existing"`
			Accident    bool    `json:"accident"`
		}
		if err := json.Unmarshal(c.Arguments, &a); err != nil {
			return llm.ToolResult{}, err
		}
		cond := rules.Condition{PreExisting: a.PreExisting, Accident: a.Accident}
		if a.ItemID != nil {
			it, ok := job.Index.Lists().Item(*a.ItemID)
			if !ok || !slices.Contains(conditionGroups, it.List) {
				return refuse("%q isn't an Excl02 entry; use an ID from the reference's listed conditions, or null", *a.ItemID)
			}
			cond.ListedGroup = it.List
		}
		if job.Draft.Admission == "" {
			return refuse("the claim's documents give no admission date, so no wait can be checked")
		}
		adm, err := rules.ParseDate(job.Draft.Admission)
		if err != nil {
			return refuse("the claim's admission date can't be read, so no wait can be checked")
		}
		if on := job.Draft.Claim.Onset; on != nil {
			if d, err := rules.ParseDate(*on); err == nil {
				cond.Onset = d
			}
		}
		w, err := WaitingPeriods(job.Pack, job.Cover, adm, cond)
		if err != nil {
			return llm.ToolResult{}, err
		}
		return answer(w)

	case ToolFlagForReview:
		var a struct {
			Labels []string `json:"labels"`
			Reason string   `json:"reason"`
		}
		if err := json.Unmarshal(c.Arguments, &a); err != nil {
			return llm.ToolResult{}, err
		}
		lines := job.Draft.Lines
		var unknown []string
		for _, l := range a.Labels {
			if !slices.ContainsFunc(lines, func(d extraction.DraftLine) bool { return d.Label == l }) {
				unknown = append(unknown, l)
			}
		}
		if len(unknown) > 0 {
			return refuse("%s isn't a line of the claim; nothing was flagged", strings.Join(unknown, ", "))
		}
		if s.Flags == nil {
			s.Flags = map[string]string{}
		}
		flagged := []string{}
		for _, d := range lines {
			if !slices.Contains(a.Labels, d.Label) {
				continue
			}
			flagged = append(flagged, d.Label)
			if _, ok := s.Flags[d.Label]; !ok {
				s.Flags[d.Label] = a.Reason
			}
		}
		return answer(struct {
			Flagged []string `json:"flagged"`
			Reason  string   `json:"reason"`
		}{flagged, a.Reason})

	}
	return refuse("%s isn't a tool", c.Name)
}

// submit checks a submission as the single call's answer is checked: its schema, then every
// label, category, item and clause (extraction.ValidateClassification). A refusal names every
// error and how many submissions are left; an accepted one is assembled with the code-side
// rules and disagreements, as the single call's is.
func submit(job LoopJob, s *LoopState, res llm.ToolResult, args json.RawMessage) (llm.ToolResult, error) {
	if s.Submissions >= maxSubmissions {
		b, err := json.Marshal(struct {
			Error string `json:"error"`
		}{"no submission is left"})
		res.Content, res.IsError = b, true
		return res, err
	}
	s.Submissions++
	cj := job.classifierJob()
	schema, err := extraction.Schema(extraction.JobLineClassifier, "v1")
	if err != nil {
		return llm.ToolResult{}, err
	}
	var ans extraction.LineClassification
	if err := llm.Decode(schema, string(args), &ans); err != nil {
		s.Errors = []string{"the arguments don't fit submit_adjudication's parameters: " + strings.TrimPrefix(err.Error(), "llm: ")}
	} else {
		s.Errors = extraction.ValidateClassification(cj, ans)
		if len(s.Errors) == 0 {
			s.Errors = eyeless(ans)
		}
	}
	if len(s.Errors) > 0 {
		b, err := json.Marshal(struct {
			Errors []string `json:"errors"`
			Left   int      `json:"submissions_left"`
		}{s.Errors, maxSubmissions - s.Submissions})
		res.Content, res.IsError = b, true
		return res, err
	}
	cls := extraction.AssembleClassification(cj, ans)
	s.Submitted = &cls
	b, err := json.Marshal(struct {
		Accepted bool `json:"accepted"`
	}{true})
	res.Content = b
	return res, err
}

// eyeless lists the submission's cataract lines with no eye, which the engine refuses to run:
// the loop is told, as for an unknown clause ID, and may correct them once (week 6, item
// 5(b)). The single call's validation doesn't have this check, so its answers and re-asks
// stay as recorded.
func eyeless(ans extraction.LineClassification) []string {
	var out []string
	for _, l := range ans.Lines {
		if l.Treatment == string(rules.TreatmentCataract) && l.Eye == "none" {
			out = append(out, fmt.Sprintf("%s: a cataract line needs its eye, left or right; if the line isn't part of the cataract, its treatment is none", l.Label))
		}
	}
	return out
}

// LookupMatch is one entry lookup_item_list found.
type LookupMatch struct {
	ItemID string `json:"item_id"`
	List   string `json:"list"`
	Name   string `json:"name"`
	Note   string `json:"note"`
	Rule   string `json:"rule"`
}

// LookupResult is lookup_item_list's answer.
type LookupResult struct {
	List    string        `json:"list"`
	Text    string        `json:"text"`
	Matches []LookupMatch `json:"matches"`
}

func lookup(ix *policy.Index, list, text string) LookupResult {
	var found []policy.Match
	switch list {
	case ListAnnexureA:
		found = ix.Annexure(text)
	case ListExcl02:
		found = ix.Excl02(text)
	case ListModernTreatment:
		found = ix.ModernTreatment(text)
	}
	out := LookupResult{List: list, Text: text, Matches: []LookupMatch{}}
	for _, m := range found {
		out.Matches = append(out.Matches, LookupMatch{ItemID: m.Item.ID(), List: m.Item.List, Name: m.Item.Name, Note: m.Item.Note, Rule: string(m.Rule)})
	}
	return out
}
