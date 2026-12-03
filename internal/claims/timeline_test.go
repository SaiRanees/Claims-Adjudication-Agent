package claims_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
)

// submittedClaim creates a claim with one accepted file and submits it through Submit, so its
// audit chain holds claim.created and claim.submitted.
func submittedClaim(t *testing.T, pool *pgxpool.Pool) (*claims.Store, uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	s := claims.NewStore(pool)
	principal := newPrincipal()
	rec := &recorder{}
	res, err := s.Create(ctx, request(principal, "key-"+uuid.NewString(), "body", draft(), rec.render))
	if err != nil {
		t.Fatal(err)
	}
	acceptFile(t, pool, res.ClaimID, "bill-"+uuid.NewString(), 2)
	if _, err := s.Submit(ctx, principal, res.ClaimID); err != nil {
		t.Fatal(err)
	}
	return s, res.ClaimID
}

func statusesOf(t *testing.T, s *claims.Store, id uuid.UUID) []claims.Status {
	t.Helper()
	events, err := s.StatusEvents(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var out []claims.Status
	for i, e := range events {
		if e.At.IsZero() || (i > 0 && e.At.Before(events[i-1].At)) {
			t.Errorf("event %d (%s) at %v, after %v", i, e.Status, e.At, events[max(i-1, 0)].At)
		}
		out = append(out, e.Status)
	}
	return out
}

// TestStatusEvents: the timeline is read from the audit chain, in its order, with every status
// the workflow moved the claim through, and a failed claim's move as well.
func TestStatusEvents(t *testing.T) {
	pool := connect(t)
	ctx := context.Background()

	t.Run("to in_review", func(t *testing.T) {
		s, id := submittedClaim(t, pool)
		for _, to := range []claims.Status{claims.StatusValidating, claims.StatusExtracting, claims.StatusAdjudicating} {
			if _, err := s.MoveStatus(ctx, id, to, ""); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := s.SaveAdjudication(ctx, id, claims.Routed{Reasons: []string{"no_stay", "not_computable"}}); err != nil {
			t.Fatal(err)
		}
		want := []claims.Status{claims.StatusDraft, claims.StatusSubmitted, claims.StatusValidating, claims.StatusExtracting,
			claims.StatusAdjudicating, claims.StatusInReview}
		if got := statusesOf(t, s, id); !slices.Equal(got, want) {
			t.Errorf("statuses %v, want %v", got, want)
		}
	})

	t.Run("to failed", func(t *testing.T) {
		s, id := submittedClaim(t, pool)
		if _, err := s.MoveStatus(ctx, id, claims.StatusValidating, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := s.MoveStatus(ctx, id, claims.StatusFailed, claims.FailedRetriesExhausted); err != nil {
			t.Fatal(err)
		}
		want := []claims.Status{claims.StatusDraft, claims.StatusSubmitted, claims.StatusValidating, claims.StatusFailed}
		if got := statusesOf(t, s, id); !slices.Equal(got, want) {
			t.Errorf("statuses %v, want %v", got, want)
		}
	})

	t.Run("a draft", func(t *testing.T) {
		s := claims.NewStore(pool)
		res, err := s.Create(ctx, request(newPrincipal(), "key-"+uuid.NewString(), "body", draft(), (&recorder{}).render))
		if err != nil {
			t.Fatal(err)
		}
		if got := statusesOf(t, s, res.ClaimID); !slices.Equal(got, []claims.Status{claims.StatusDraft}) {
			t.Errorf("statuses %v, want [draft]", got)
		}
	})
}
