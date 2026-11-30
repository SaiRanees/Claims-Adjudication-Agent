package api_test

import (
	"context"
	"net/http/httptest"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/api/apigen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
)

// The session 5 acceptance test (docs/plan/week-4.md): the code behind `datagen upload` puts
// seeded-surgery-implant-03's packet through the public API, over HTTP, into SeaweedFS. The
// worker checks every file, and the client waits for the checks and submits. The test delivers
// the claim's outbox in the background, as the relay would, which the client's wait needs.

const uploadScenario = "seeded-surgery-implant-03"

func TestUploadClientSubmitsASeededPacket(t *testing.T) {
	s := newStack(t)
	memberID := datagen.MemberID(uploadScenario)
	var members int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM members WHERE id = $1`, memberID).Scan(&members); err != nil {
		t.Fatal(err)
	}
	if members != 1 {
		const msg = "the scenario seed isn't loaded: run go run ./cmd/dev seed"
		if os.Getenv("TEST_S3_REQUIRED") != "" {
			t.Fatal(msg)
		}
		t.Skip(msg)
	}

	specs, err := datagen.LoadSpecs(os.DirFS("../../evals/extraction/scenarios"))
	if err != nil {
		t.Fatal(err)
	}
	var spec datagen.Spec
	for _, sp := range specs {
		if sp.ID == uploadScenario {
			spec = sp
		}
	}
	if spec.ID == "" {
		t.Fatalf("no spec for %s", uploadScenario)
	}
	packet, err := datagen.Render(spec)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(s.h)
	defer srv.Close()
	tok := s.token(t, platform.RoleSubmitter, "test-"+uuid.NewString())

	// Deliver the claim's outbox until told to stop: the start, each file's documentUploaded
	// signal, and the submission. Errors come back through the channel, not t.Fatal.
	var (
		wg        sync.WaitGroup
		stop      = make(chan struct{})
		deliverIn = make(chan uuid.UUID, 1)
		failures  = make(chan error, 1)
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		id := <-deliverIn
		for {
			if err := s.deliverOnce(context.Background(), id); err != nil {
				select {
				case failures <- err:
				default:
				}
				return
			}
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}()
	var once sync.Once
	steps := map[string]int{}
	up := &datagen.Uploader{
		BaseURL: srv.URL, Token: tok, HTTP: srv.Client(), PollEvery: 100 * time.Millisecond, CheckTimeout: 3 * time.Minute,
		Progress: func(e datagen.UploadEvent) {
			steps[e.Step]++
			once.Do(func() { deliverIn <- e.ClaimID })
		},
	}
	res, err := up.Upload(context.Background(), spec, packet)
	close(stop)
	wg.Wait()
	select {
	case ferr := <-failures:
		t.Fatalf("delivering the outbox: %v", ferr)
	default:
	}
	if err != nil {
		t.Fatalf("uploading %s: %v", uploadScenario, err)
	}
	t.Cleanup(func() {
		_ = s.temporal.TerminateWorkflow(context.Background(), "claim-"+res.ClaimID.String(), "", "the test is over")
	})

	// Every file of the packet is accepted, and the claim is submitted.
	if len(res.Files) != len(packet.Files) || len(packet.Files) != 8 {
		t.Fatalf("%d files uploaded of %d in the packet, want 8", len(res.Files), len(packet.Files))
	}
	for _, f := range res.Files {
		if f.Status != apigen.DocumentStatusAccepted {
			t.Errorf("%s is %s (%s), want accepted", f.Name, f.Status, f.Reason)
		}
	}
	if res.Status != apigen.ClaimStatusSubmitted || res.AlreadySubmitted {
		t.Errorf("the claim is %s, already submitted %v, want submitted by this upload", res.Status, res.AlreadySubmitted)
	}
	if steps["created"] != 1 || steps["registered"] != 8 || steps["uploaded"] != 8 || steps["submitted"] != 1 {
		t.Errorf("steps %v, want one creation, 8 registrations and uploads, and one submission", steps)
	}

	// The claim holds what the claim form prints, for the seeded member.
	fields, err := datagen.ClaimFieldsOf(spec, packet.Truth)
	if err != nil || !fields.FromForm {
		t.Fatalf("claim fields %+v, %v", fields, err)
	}
	c := s.claim(t, tok, res.ClaimID)
	if c.Status != apigen.ClaimStatusSubmitted || c.SubmittedAt == nil || c.MemberID != memberID {
		t.Errorf("the claim is %s for member %s (submittedAt %v), want submitted for %s", c.Status, c.MemberID, c.SubmittedAt, memberID)
	}
	if c.AdmittedOn.String() != fields.Admitted || c.DischargedOn.String() != fields.Discharged ||
		c.ClaimedAmountPaise != fields.ClaimedPaise || c.HospitalName != spec.Hospital.Name {
		t.Errorf("the claim says %s to %s, %d paise, %q; the form prints %s to %s, %s paise",
			c.AdmittedOn, c.DischargedOn, c.ClaimedAmountPaise, c.HospitalName,
			fields.Admitted, fields.Discharged, strconv.FormatInt(fields.ClaimedPaise, 10))
	}
	if len(c.Documents) != 8 {
		t.Errorf("the claim holds %d documents, want 8", len(c.Documents))
	}

	// Running it again finds the same claim, sends nothing and submits nothing more.
	again, err := up.Upload(context.Background(), spec, packet)
	if err != nil {
		t.Fatalf("uploading again: %v", err)
	}
	if again.ClaimID != res.ClaimID || !again.AlreadySubmitted || again.Status != apigen.ClaimStatusSubmitted {
		t.Errorf("the second upload gave claim %s (already submitted %v, %s), want %s submitted before it started",
			again.ClaimID, again.AlreadySubmitted, again.Status, res.ClaimID)
	}
	if steps["registered"] != 8 || steps["submitted"] != 1 {
		t.Errorf("the second upload sent something: steps %v", steps)
	}
}
