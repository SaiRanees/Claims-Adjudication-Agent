package claims_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
)

// TestListReviewTasksHidesTestClaims (ADR 0026): with HideTestClaims, a test claim's task is
// left out unless the caller asks for its claim; without it, the queue is as before. Both
// claims live in one rolled-back transaction, so the one that isn't a test claim leaves no task
// behind in the shared queue.
func TestListReviewTasksHidesTestClaims(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	s := claims.NewStore(tx)
	reason := "test_" + uuid.NewString()[:8]
	inReview := func(principal string) (claimID, taskID uuid.UUID) {
		t.Helper()
		res, err := s.Create(ctx, request(principal, "key-"+uuid.NewString(), "body", draft(), (&recorder{}).render))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `UPDATE claims SET status = 'submitted', submitted_at = now() WHERE id = $1`, res.ClaimID); err != nil {
			t.Fatal(err)
		}
		for _, to := range []claims.Status{claims.StatusValidating, claims.StatusExtracting, claims.StatusAdjudicating} {
			if _, err := s.MoveStatus(ctx, res.ClaimID, to, ""); err != nil {
				t.Fatal(err)
			}
		}
		task, _, err := s.SaveAdjudication(ctx, res.ClaimID, claims.Routed{Reasons: []string{reason}})
		if err != nil {
			t.Fatal(err)
		}
		return res.ClaimID, task.ID
	}
	testClaim, testTask := inReview(newPrincipal())
	_, otherTask := inReview("svc-" + uuid.NewString())

	for _, tt := range []struct {
		name  string
		hide  bool
		claim *uuid.UUID
		want  []uuid.UUID
	}{
		{name: "off", want: []uuid.UUID{testTask, otherTask}},
		{name: "on", hide: true, want: []uuid.UUID{otherTask}},
		{name: "on, asked for the test claim", hide: true, claim: &testClaim, want: []uuid.UUID{testTask}},
	} {
		tasks, next, err := s.ListReviewTasks(ctx, claims.TaskFilter{Reason: reason, ClaimID: tt.claim, HideTestClaims: tt.hide, Limit: 10})
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		var got []uuid.UUID
		for _, task := range tasks {
			got = append(got, task.ID)
		}
		// Both were submitted at the transaction's one now(), so their order is by creation.
		if !slices.Equal(got, tt.want) || next != "" {
			t.Errorf("%s: tasks %v (next %q), want %v", tt.name, got, next, tt.want)
		}
	}
}
