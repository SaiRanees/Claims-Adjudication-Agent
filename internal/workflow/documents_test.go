package workflow_test

import (
	"slices"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/pipeline"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/workflow"
)

const docC = "01931111-2222-7333-8444-0000000000a3"

// A day's wait: long enough that a test sees whether the workflow waited for it.
const askedWait = 24 * time.Hour

func asking() pipeline.DocumentsAsk {
	return pipeline.DocumentsAsk{Asked: true, Types: []string{"claim_form"}, WaitSeconds: int32(askedWait / time.Second)}
}

// ranSteps counts the steps in a log that equal s.
func ranSteps(log []string, s string) int {
	n := 0
	for _, l := range log {
		if l == s {
			n++
		}
	}
	return n
}

// A claim with everything on the gating list is not asked, and does not wait.
func TestClaimWorkflowDoesNotAskWhenNothingIsMissing(t *testing.T) {
	tr := &trace{files: []string{docA, docB}}
	env := newEnvWith(t, &checker{}, tr)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.SignalDocumentUploaded, uploaded("e-a", docA))
		env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "e-submitted"})
	}, time.Hour)
	begin := env.Now()
	env.ExecuteWorkflow(workflow.ClaimWorkflow, start())

	if err := env.GetWorkflowError(); err != nil || !env.IsWorkflowCompleted() {
		t.Fatalf("completed %v, error %v", env.IsWorkflowCompleted(), err)
	}
	if got := tr.asked(); !slices.Equal(got, []string{"request"}) {
		t.Errorf("missing-documents steps %q, want only the first look", got)
	}
	if n := ranSteps(tr.seen(), "files"); n != 1 {
		t.Errorf("the files were read %d times, want once", n)
	}
	if took := env.Now().Sub(begin); took >= askedWait {
		t.Errorf("the claim took %v, so it waited", took)
	}
}

// ADR 0025's first branch: a claim that is asked waits, a file uploaded and the claim submitted
// again end the wait before the deadline, the files are read again, and there is no second ask.
func TestClaimWorkflowAsksForDocumentsAndGoesOnAtAResubmission(t *testing.T) {
	tr := &trace{files: []string{docA, docB, docC}, ask: asking()}
	c := &checker{}
	env := newEnvWith(t, c, tr)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.SignalDocumentUploaded, uploaded("e-a", docA))
		env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "e-submitted"})
	}, time.Hour)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "e-submitted"}) // redelivered: not a resubmission
	}, 2*time.Hour)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.SignalDocumentUploaded, uploaded("e-c", docC))
	}, 3*time.Hour)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "e-resubmitted"})
	}, 4*time.Hour)
	begin := env.Now()
	env.ExecuteWorkflow(workflow.ClaimWorkflow, start())

	if err := env.GetWorkflowError(); err != nil || !env.IsWorkflowCompleted() {
		t.Fatalf("completed %v, error %v", env.IsWorkflowCompleted(), err)
	}
	if got := tr.asked(); !slices.Equal(got, []string{"request", "satisfied resubmission=true"}) {
		t.Errorf("missing-documents steps %q, want one ask and then the check after a resubmission", got)
	}
	log := tr.seen()
	for _, step := range []string{"begin", "files", "group", "extracting"} {
		want := 2
		if step == "extracting" {
			want = 1
		}
		if n := ranSteps(log, step); n != want {
			t.Errorf("%q ran %d times, want %d (all: %q)", step, n, want, log)
		}
	}
	if took := env.Now().Sub(begin); took >= askedWait {
		t.Errorf("the claim took %v: it waited for the deadline after a resubmission", took)
	}
	if checks, _, _ := c.seen(); !slices.Contains(checks, docC) {
		t.Errorf("checked %v: the file uploaded during the wait wasn't checked", checks)
	}
}

// ADR 0025's second branch: with no resubmission the wait lasts its whole time, then the claim
// moves on with the files uploaded meanwhile, and the check after the deadline says it wasn't
// a resubmission.
func TestClaimWorkflowGoesOnAtTheDeadline(t *testing.T) {
	tr := &trace{files: []string{docA, docB, docC}, ask: asking()}
	c := &checker{}
	env := newEnvWith(t, c, tr)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.SignalDocumentUploaded, uploaded("e-a", docA))
		env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "e-submitted"})
	}, time.Hour)
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.SignalDocumentUploaded, uploaded("e-c", docC))
	}, 3*time.Hour)
	begin := env.Now()
	env.ExecuteWorkflow(workflow.ClaimWorkflow, start())

	if err := env.GetWorkflowError(); err != nil || !env.IsWorkflowCompleted() {
		t.Fatalf("completed %v, error %v", env.IsWorkflowCompleted(), err)
	}
	if took := env.Now().Sub(begin); took < askedWait {
		t.Errorf("the claim took %v, less than its %v wait", took, askedWait)
	}
	if got := tr.asked(); !slices.Equal(got, []string{"request", "satisfied resubmission=false"}) {
		t.Errorf("missing-documents steps %q", got)
	}
	log := tr.seen()
	if n := ranSteps(log, "files"); n != 2 {
		t.Errorf("the files were read %d times, want twice (all: %q)", n, log)
	}
	if n := ranSteps(log, "extracting"); n != 1 {
		t.Errorf("extraction began %d times, want once", n)
	}
	if checks, _, _ := c.seen(); !slices.Contains(checks, docC) {
		t.Errorf("checked %v: the file uploaded during the wait wasn't checked", checks)
	}
}

// A file completed as the deadline passes is not lost: a signal that arrives with the timer is
// handled after the claim leaves awaiting_documents, its check finishes, and only then are the
// files read (ADR 0025's order).
func TestClaimWorkflowChecksAFileThatArrivesWithTheDeadline(t *testing.T) {
	tr := &trace{files: []string{docA, docC}, ask: asking()}
	asked := false
	tr.onAdjudicated = func(env *testsuite.TestWorkflowEnvironment, name string) {
		switch name {
		case "RequestDocuments":
			asked = true
		case "AdjudicateClaim":
			env.SignalWorkflow(workflow.SignalReviewDecided, workflow.ReviewDecided{EventID: "event-approve", DecisionID: approval})
		}
	}
	c := &checker{delay: 50 * time.Millisecond}
	env := newEnvWith(t, c, tr)
	sent := false
	env.SetOnTimerFiredListener(func(string) {
		if asked && !sent {
			sent = true
			env.SignalWorkflow(workflow.SignalDocumentUploaded, uploaded("e-c", docC))
		}
	})
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.SignalDocumentUploaded, uploaded("e-a", docA))
		env.SignalWorkflow(workflow.SignalSubmitted, workflow.Event{EventID: "e-submitted"})
	}, time.Hour)
	env.ExecuteWorkflow(workflow.ClaimWorkflow, start())

	if err := env.GetWorkflowError(); err != nil || !env.IsWorkflowCompleted() {
		t.Fatalf("completed %v, error %v", env.IsWorkflowCompleted(), err)
	}
	if !sent {
		t.Fatal("the timer never fired")
	}
	checks, _, finished := c.seen()
	if !slices.Contains(checks, docC) || finished != 2 {
		t.Errorf("checks %v, finished %d: the file that arrived with the deadline wasn't checked", checks, finished)
	}
}
