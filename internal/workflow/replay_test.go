package workflow_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	failurepb "go.temporal.io/api/failure/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/worker"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/pipeline"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/workflow"
)

// The committed histories (ADR 0023), written only by an export run (CLAUDE.md, rule 10). The
// list is pinned, so a history that is deleted or never exported fails the test as surely as
// one that no longer replays. Session 4 exported them from the dev half's run through the
// workflow (internal/api's TestTheDevHalfThroughTheWorkflow) in both agent modes, one claim
// of each type with a claim the engine can't run (golden-15) and an inferred stay (golden-16),
// and from the turn-limit test. Sessions 5 and 6 added the review's, from internal/api's
// TestAReviewerDecidesAClaimThroughTheWorkflow (dev workflow-review -export): the review-decision
// marker, an override's recompute and the approval's finalize, to decided. Session 7 added
// finalize's balance_changed branch, from TestABalanceChangedClaimGoesBackToAPerson: an approval
// whose finalize finds the year's cover spent and routes version 2, then version 2's approval.
var historyNames = []string{
	"loop-golden-15-no-room-charge",
	"loop-golden-16-undated-line",
	"loop-seeded-accident-ambulance-02",
	"loop-seeded-cataract-day-care-01",
	"loop-seeded-icu-step-down-03",
	"loop-seeded-long-pharmacy-02",
	"loop-seeded-medical-01",
	"loop-seeded-surgery-implant-03",
	"loop-step-limit-seeded-surgery-implant-03",
	"single-balance-changed-seeded-surgery-implant-03",
	"single-golden-15-no-room-charge",
	"single-golden-16-undated-line",
	"single-missing-documents-deadline-seeded-medical-09",
	"single-missing-documents-resubmitted-seeded-medical-09",
	"single-review-seeded-surgery-implant-03",
	"single-seeded-accident-ambulance-02",
	"single-seeded-cataract-day-care-01",
	"single-seeded-icu-step-down-03",
	"single-seeded-long-pharmacy-02",
	"single-seeded-medical-01",
	"single-seeded-surgery-implant-03",
}

var historyDir = filepath.Join("testdata", "histories")

// TestHistoriesAreThePinnedOnes fails on a history added, deleted or renamed without the list.
func TestHistoriesAreThePinnedOnes(t *testing.T) {
	entries, err := os.ReadDir(historyDir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, strings.TrimSuffix(e.Name(), ".json"))
	}
	if !slices.Equal(got, historyNames) {
		t.Errorf("the histories in %s\n got %q\nwant %q", historyDir, got, historyNames)
	}
}

// TestCommittedHistoriesReplay replays every committed history through the current
// ClaimWorkflow, with the production worker's interceptor. A change to the workflow's commands
// without a version marker fails it (ADR 0023).
func TestCommittedHistoriesReplay(t *testing.T) {
	tracing, err := platform.TemporalTracing()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range historyNames {
		t.Run(name, func(t *testing.T) {
			h := readHistory(t, name)
			r, err := worker.NewWorkflowReplayerWithOptions(worker.WorkflowReplayerOptions{
				Interceptors: []interceptor.WorkerInterceptor{tracing},
			})
			if err != nil {
				t.Fatal(err)
			}
			workflow.RegisterWorkflow(r)
			if err := r.ReplayWorkflowHistory(nil, h); err != nil {
				t.Errorf("%s no longer replays; put the change behind workflow.GetVersion (ADR 0023): %v", name, err)
			}
		})
	}
}

func readHistory(t *testing.T, name string) *historypb.History {
	t.Helper()
	f, err := os.Open(filepath.Join(historyDir, name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	h, err := client.HistoryFromJSON(f, client.HistoryJSONOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Events) == 0 {
		t.Fatalf("%s has no events", name)
	}
	return h
}

// activityTypes are each activity's input and result: IDs, counts and enums only (ADR 0004).
// A nil result is an activity that returns nothing but an error.
var activityTypes = map[string]struct{ in, out func() any }{
	"CheckDocument":      {func() any { return &workflow.DocumentRef{} }, func() any { return &workflow.CheckResult{} }},
	"RejectDocument":     {func() any { return &workflow.DocumentRef{} }, nil},
	"BeginValidation":    {func() any { return &workflow.ClaimRef{} }, nil},
	"AcceptedFiles":      {func() any { return &workflow.ClaimRef{} }, func() any { return &[]string{} }},
	"PrepareFile":        {func() any { return &workflow.DocumentRef{} }, nil},
	"ClassifyFile":       {func() any { return &workflow.DocumentRef{} }, nil},
	"GroupClaim":         {func() any { return &workflow.ClaimRef{} }, nil},
	"RequestDocuments":   {func() any { return &workflow.ClaimRef{} }, func() any { return &pipeline.DocumentsAsk{} }},
	"DocumentsSatisfied": {func() any { return &workflow.DocumentsCheck{} }, func() any { return new(bool) }},
	"FailClaim":          {func() any { return &workflow.FailInput{} }, nil},
	"BeginExtraction":    {func() any { return &workflow.ClaimRef{} }, nil},
	"ExtractionParts":    {func() any { return &workflow.ClaimRef{} }, func() any { return &[]workflow.PartRef{} }},
	"ExtractBill":        {func() any { return &workflow.PartRef{} }, nil},
	"ExtractFacts":       {func() any { return &workflow.PartRef{} }, nil},
	"BeginAdjudication":  {func() any { return &workflow.ClaimRef{} }, nil},
	"NormalizeClaim":     {func() any { return &workflow.ClaimRef{} }, func() any { return &pipeline.NormalizeSummary{} }},
	"CheckPacket":        {func() any { return &workflow.ClaimRef{} }, func() any { return &pipeline.PacketSummary{} }},
	"ClassifyLines":      {func() any { return &workflow.ClaimRef{} }, nil},
	"AdjudicateClaim":    {func() any { return &workflow.AdjudicateInput{} }, func() any { return &pipeline.AdjudicationSummary{} }},
	"AgentMode":          {func() any { return &workflow.ClaimRef{} }, func() any { return new(string) }},
	"StartAgent":         {func() any { return &workflow.ClaimRef{} }, func() any { return &pipeline.AgentStart{} }},
	"AgentTurn":          {func() any { return &workflow.AgentRef{} }, func() any { return &pipeline.AgentTurnSummary{} }},
	"AgentTool":          {func() any { return &workflow.AgentRef{} }, func() any { return &pipeline.AgentToolSummary{} }},
	"FinishAgent":        {func() any { return &workflow.AgentRef{} }, nil},
	"DecisionOutcome":    {func() any { return &workflow.DecisionRef{} }, func() any { return new(string) }},
	"RecomputeClaim":     {func() any { return &workflow.DecisionRef{} }, func() any { return &pipeline.AdjudicationSummary{} }},
	"FinalizeClaim":      {func() any { return &workflow.DecisionRef{} }, func() any { return &pipeline.FinalizeSummary{} }},
}

// signalTypes are each signal's payload.
var signalTypes = map[string]func() any{
	workflow.SignalSubmitted:        func() any { return &workflow.Event{} },
	workflow.SignalDocumentUploaded: func() any { return &workflow.DocumentUploaded{} },
	workflow.SignalReviewDecided:    func() any { return &workflow.ReviewDecided{} },
}

// TestHistoriesHoldOnlyIDsCountsAndEnums decodes every payload in every committed history into
// its known type, refusing unknown fields, and fails on any event it doesn't know: a history
// carries IDs, versions and small enums, never document text, prompts or model output (ADR
// 0004), and no URL, token or key.
func TestHistoriesHoldOnlyIDsCountsAndEnums(t *testing.T) {
	for _, name := range historyNames {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(historyDir, name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			for _, bad := range []string{"://", "Bearer", "X-Amz", "AIza", `\\`} {
				if bytes.Contains(raw, []byte(bad)) {
					t.Errorf("the history contains %q", bad)
				}
			}
			h := readHistory(t, name)
			scheduled := map[int64]string{}
			for _, ev := range h.Events {
				if err := checkEvent(ev, scheduled); err != nil {
					t.Errorf("event %d (%s): %v", ev.GetEventId(), ev.GetEventType(), err)
				}
			}
		})
	}
}

// checkEvent checks one event with its type's checker. An event type with no checker fails, so
// an event this test doesn't know is never passed unread.
func checkEvent(ev *historypb.HistoryEvent, scheduled map[int64]string) error {
	check, ok := eventCheckers[ev.GetEventType()]
	if !ok {
		return fmt.Errorf("an event this test doesn't know")
	}
	return check(ev, scheduled)
}

// eventChecker checks one event. scheduled maps each scheduled activity's event ID to its name,
// for the completion that follows.
type eventChecker func(ev *historypb.HistoryEvent, scheduled map[int64]string) error

// eventCheckers holds a checker for every event type a ClaimWorkflow history may hold.
var eventCheckers = map[enumspb.EventType]eventChecker{
	enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED: func(ev *historypb.HistoryEvent, _ map[int64]string) error {
		a := ev.GetWorkflowExecutionStartedEventAttributes()
		if a.GetWorkflowType().GetName() != workflow.ClaimWorkflowName {
			return fmt.Errorf("workflow type %q", a.GetWorkflowType().GetName())
		}
		if err := checkHeader(a.GetHeader()); err != nil {
			return err
		}
		return decodeAll(a.GetInput(), func() any { return &workflow.ClaimInput{} })
	},
	enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_SIGNALED: func(ev *historypb.HistoryEvent, _ map[int64]string) error {
		a := ev.GetWorkflowExecutionSignaledEventAttributes()
		newT, ok := signalTypes[a.GetSignalName()]
		if !ok {
			return fmt.Errorf("signal %q", a.GetSignalName())
		}
		if err := checkHeader(a.GetHeader()); err != nil {
			return err
		}
		return decodeAll(a.GetInput(), newT)
	},
	enumspb.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED: func(ev *historypb.HistoryEvent, scheduled map[int64]string) error {
		a := ev.GetActivityTaskScheduledEventAttributes()
		types, ok := activityTypes[a.GetActivityType().GetName()]
		if !ok {
			return fmt.Errorf("activity %q", a.GetActivityType().GetName())
		}
		scheduled[ev.GetEventId()] = a.GetActivityType().GetName()
		if err := checkHeader(a.GetHeader()); err != nil {
			return err
		}
		return decodeAll(a.GetInput(), types.in)
	},
	enumspb.EVENT_TYPE_ACTIVITY_TASK_STARTED: func(ev *historypb.HistoryEvent, _ map[int64]string) error {
		return checkFailure(ev.GetActivityTaskStartedEventAttributes().GetLastFailure())
	},
	enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED: func(ev *historypb.HistoryEvent, scheduled map[int64]string) error {
		a := ev.GetActivityTaskCompletedEventAttributes()
		name, ok := scheduled[a.GetScheduledEventId()]
		if !ok {
			return fmt.Errorf("completes event %d, which scheduled no activity", a.GetScheduledEventId())
		}
		out := activityTypes[name].out
		if out == nil {
			if len(a.GetResult().GetPayloads()) != 0 {
				return fmt.Errorf("%s returns nothing, but has a result", name)
			}
			return nil
		}
		return decodeAll(a.GetResult(), out)
	},
	enumspb.EVENT_TYPE_ACTIVITY_TASK_FAILED: func(ev *historypb.HistoryEvent, _ map[int64]string) error {
		return checkFailure(ev.GetActivityTaskFailedEventAttributes().GetFailure())
	},
	enumspb.EVENT_TYPE_MARKER_RECORDED: func(ev *historypb.HistoryEvent, _ map[int64]string) error {
		return checkMarker(ev.GetMarkerRecordedEventAttributes())
	},
	enumspb.EVENT_TYPE_UPSERT_WORKFLOW_SEARCH_ATTRIBUTES: func(ev *historypb.HistoryEvent, _ map[int64]string) error {
		for k, p := range ev.GetUpsertWorkflowSearchAttributesEventAttributes().GetSearchAttributes().GetIndexedFields() {
			if k != "TemporalChangeVersion" {
				return fmt.Errorf("search attribute %q", k)
			}
			var v []string
			if err := decode(p, &v); err != nil {
				return err
			}
		}
		return nil
	},
	enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED: func(ev *historypb.HistoryEvent, _ map[int64]string) error {
		if len(ev.GetWorkflowExecutionCompletedEventAttributes().GetResult().GetPayloads()) != 0 {
			return fmt.Errorf("ClaimWorkflow returns no result, but the history has one")
		}
		return nil
	},
	enumspb.EVENT_TYPE_WORKFLOW_TASK_SCHEDULED: noPayload,
	enumspb.EVENT_TYPE_WORKFLOW_TASK_STARTED:   noPayload,
	enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED: noPayload,
	// The wait for requested documents (ADR 0025): a timer carries an ID and a duration, no payload.
	enumspb.EVENT_TYPE_TIMER_STARTED:  noPayload,
	enumspb.EVENT_TYPE_TIMER_FIRED:    noPayload,
	enumspb.EVENT_TYPE_TIMER_CANCELED: noPayload,
}

// noPayload passes an event that carries no payload to check.
func noPayload(*historypb.HistoryEvent, map[int64]string) error { return nil }

// checkMarker accepts the SDK's version marker (workflow.GetVersion) only.
func checkMarker(a *historypb.MarkerRecordedEventAttributes) error {
	if a.GetMarkerName() != "Version" {
		return fmt.Errorf("marker %q", a.GetMarkerName())
	}
	if err := checkFailure(a.GetFailure()); err != nil {
		return err
	}
	for k, ps := range a.GetDetails() {
		var err error
		switch k {
		case "change-id":
			err = decodeAll(ps, func() any { return new(string) })
		case "version":
			err = decodeAll(ps, func() any { return new(int) })
		case "version-search-attribute-updated":
			err = decodeAll(ps, func() any { return new(bool) })
		default:
			err = fmt.Errorf("marker detail %q", k)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// checkHeader accepts only the tracing interceptor's trace context.
func checkHeader(h *commonpb.Header) error {
	for k, p := range h.GetFields() {
		if k != "_tracer-data" {
			return fmt.Errorf("header %q", k)
		}
		var m map[string]string
		if err := decode(p, &m); err != nil {
			return err
		}
		for mk := range m {
			if mk != "traceparent" && mk != "tracestate" {
				return fmt.Errorf("trace header field %q", mk)
			}
		}
	}
	return nil
}

// checkFailure accepts a failure whose message names no URL and that carries no payload.
func checkFailure(f *failurepb.Failure) error {
	for ; f != nil; f = f.GetCause() {
		if strings.Contains(f.GetMessage(), "://") {
			return fmt.Errorf("a failure message with a URL")
		}
		if len(f.GetApplicationFailureInfo().GetDetails().GetPayloads()) != 0 || f.GetEncodedAttributes() != nil {
			return fmt.Errorf("a failure with a payload")
		}
	}
	return nil
}

func decodeAll(ps *commonpb.Payloads, newT func() any) error {
	if newT == nil {
		return fmt.Errorf("no known type")
	}
	for _, p := range ps.GetPayloads() {
		if err := decode(p, newT()); err != nil {
			return err
		}
	}
	return nil
}

// decode reads one JSON payload into v, refusing fields v doesn't have.
func decode(p *commonpb.Payload, v any) error {
	if enc := string(p.GetMetadata()["encoding"]); enc != "json/plain" {
		return fmt.Errorf("a payload encoded %q", enc)
	}
	d := json.NewDecoder(bytes.NewReader(p.GetData()))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("decoding %s into %T: %w", p.GetData(), v, err)
	}
	if _, err := d.Token(); err != io.EOF {
		return fmt.Errorf("data after the value in %s", p.GetData())
	}
	return nil
}
