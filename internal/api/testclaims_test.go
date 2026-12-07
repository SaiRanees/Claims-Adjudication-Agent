package api_test

import (
	"net/http"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
)

// TestTheQueueHidesTestClaimsOnlyWhenConfigured (ADR 0026): the server asks the store to leave
// test claims out only after HideTestClaims, which cmd/api calls when SKIP_TEST_CLAIMS is set.
func TestTheQueueHidesTestClaimsOnlyWhenConfigured(t *testing.T) {
	for _, hide := range []bool{false, true} {
		store := &fakeClaims{}
		h, srv := newAPI(t, store)
		if hide {
			srv.HideTestClaims()
		}
		rec := do(h, call{method: http.MethodGet, path: "/v1/review-tasks", auth: "Bearer " + token(t, platform.RoleReviewer, "rev-1")})
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		if store.filter.HideTestClaims != hide {
			t.Errorf("configured %v: the store was asked to hide %v", hide, store.filter.HideTestClaims)
		}
	}
}
