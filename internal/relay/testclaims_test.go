package relay_test

import (
	"context"
	"crypto/sha256"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/relay"
)

// newClaimBy creates a claim as newClaim does, for principal.
func newClaimBy(t *testing.T, db claims.DB, principal string) uuid.UUID {
	t.Helper()
	res, err := claims.NewStore(db).Create(context.Background(), claims.CreateRequest{
		Principal:      principal,
		IdempotencyKey: "k",
		RequestHash:    sha256.Sum256([]byte(uuid.NewString())),
		Draft: claims.Draft{
			MemberID:           seededMember,
			AdmittedOn:         time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
			DischargedOn:       time.Date(2026, 10, 3, 0, 0, 0, 0, time.UTC),
			HospitalName:       "Synthetic Relay Hospital",
			ClaimedAmountPaise: 100000,
		},
		Render: func(claims.Claim) (claims.Response, error) {
			return claims.Response{Status: 201, Body: []byte(`{}`)}, nil
		},
	})
	if err != nil {
		t.Fatalf("creating a claim: %v", err)
	}
	return res.ClaimID
}

// TestSkipTestClaims (ADR 0026): with the setting on, a test claim's rows are never picked,
// and every other claim's rows go out in order; with it off, nothing changes. The claim that
// isn't a test claim lives only in the test's rolled-back transaction: committed, it would be
// the leftover the setting exists to stop.
func TestSkipTestClaims(t *testing.T) {
	for _, tt := range []struct {
		name string
		skip bool
	}{{"off", false}, {"on", true}} {
		t.Run(tt.name, func(t *testing.T) {
			tx := isolated(t, connect(t))
			// The test claim is the older, so only the setting keeps it from going first.
			test := newClaim(t, tx)
			testStart, testSignal := startEvent(t, tx, test), addSignal(t, tx, test, "submitted")
			other := newClaimBy(t, tx, "svc-"+uuid.NewString())
			otherStart, otherSignal := startEvent(t, tx, other), addSignal(t, tx, other, "submitted")
			f := &fake{}
			r := relay.New(tx, f, quiet)
			if tt.skip {
				r.SkipTestClaims()
			}

			for deliverNext(t, r) {
			}
			want := []uuid.UUID{testStart, testSignal, otherStart, otherSignal}
			if tt.skip {
				want = []uuid.UUID{otherStart, otherSignal}
			}
			if got := f.events(); !reflect.DeepEqual(got, want) {
				t.Fatalf("delivered %v, want %v", got, want)
			}
			for _, id := range []uuid.UUID{testStart, testSignal} {
				row := readRow(t, tx, id)
				if row.published == tt.skip || row.attempts != 0 || row.lastError != nil {
					t.Errorf("a test claim's row is %+v; with skip %v it should be published %v and untouched otherwise", row, tt.skip, !tt.skip)
				}
			}
		})
	}
}
