package pipeline_test

import (
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/review"
)

// TestStoreStringsAreReviews holds the strings internal/claims copies from internal/review,
// which it can't import, to review's own.
func TestStoreStringsAreReviews(t *testing.T) {
	for _, tt := range []struct{ name, store, review string }{
		{"the approve outcome", claims.OutcomeApprove, review.OutcomeApprove},
		{"the balance_changed reason", claims.ReasonBalanceChanged, review.ReasonBalanceChanged},
	} {
		if tt.store != tt.review {
			t.Errorf("%s: the store says %q, review %q", tt.name, tt.store, tt.review)
		}
	}
}
