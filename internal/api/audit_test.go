package api_test

import (
	"bytes"
	"encoding/hex"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/api/apigen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/audit"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
)

// trail is a claim's chain of three events, as audit.List reads it: the first with no previous
// hash, and an amount beyond 2^53 that must come back exactly.
func trail() []audit.Record {
	hash := func(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }
	at := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	return []audit.Record{
		{Event: audit.Event{ClaimID: newClaimID, Seq: 1, OccurredAt: at, Actor: audit.Actor{Type: audit.ActorUser, ID: "alice"},
			Action: audit.ActionClaimCreated, Details: audit.Details{"claimedAmountPaise": int64(9007199254740993)}}, Hash: hash(1)},
		{Event: audit.Event{ClaimID: newClaimID, Seq: 2, OccurredAt: at.Add(time.Second), Actor: audit.Actor{Type: audit.ActorService, ID: "worker"},
			Action: audit.ActionClaimStatusChanged, Details: audit.Details{"from": "submitted", "to": "validating"}}, PrevHash: hash(1), Hash: hash(2)},
		{Event: audit.Event{ClaimID: newClaimID, Seq: 3, OccurredAt: at.Add(2 * time.Second), Actor: audit.Actor{Type: audit.ActorUser, ID: "rev-1"},
			Action: audit.ActionReviewTaskLeased, Details: audit.Details{"task_id": taskID.String()}}, PrevHash: hash(2), Hash: hash(3)},
	}
}

func auditPath(claimID uuid.UUID, query string) string {
	return "/v1/claims/" + claimID.String() + "/audit" + query
}

// TestListAuditEventsRoles: reviewers and admins read the trail; a submitter can't, even for
// their own claim.
func TestListAuditEventsRoles(t *testing.T) {
	for _, tt := range []struct {
		role platform.Role
		want int
	}{
		{platform.RoleReviewer, http.StatusOK},
		{platform.RoleAdmin, http.StatusOK},
		{platform.RoleSubmitter, http.StatusForbidden},
	} {
		t.Run(string(tt.role), func(t *testing.T) {
			h, _ := newAPI(t, &fakeClaims{claim: storedClaim("alice"), trail: trail()})
			rec := do(h, call{method: http.MethodGet, path: auditPath(newClaimID, ""), auth: "Bearer " + token(t, tt.role, "alice")})
			if tt.want == http.StatusForbidden {
				problemOf(t, rec, http.StatusForbidden, "role_not_allowed")
				return
			}
			if rec.Code != tt.want {
				t.Fatalf("status %d, want %d: %s", rec.Code, tt.want, rec.Body)
			}
		})
	}
}

// TestListAuditEventsPages: the trail comes in chain order, a page at a time, with each event's
// hashes in hex, no previous hash on the first, and amounts as exact integers.
func TestListAuditEventsPages(t *testing.T) {
	h, _ := newAPI(t, &fakeClaims{claim: storedClaim("alice"), trail: trail()})
	auth := "Bearer " + token(t, platform.RoleReviewer, "rev-2")
	rec := do(h, call{method: http.MethodGet, path: auditPath(newClaimID, "?limit=2"), auth: auth})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"claimedAmountPaise":9007199254740993`)) {
		t.Errorf("the amount isn't written exactly: %s", rec.Body)
	}
	first := decode[apigen.AuditEventPage](t, rec)
	if len(first.Items) != 2 || first.NextCursor == nil {
		t.Fatalf("first page %+v, want two events and a cursor", first)
	}
	e1, e2 := first.Items[0], first.Items[1]
	if e1.Seq != 1 || e1.PrevHash != nil || e1.Hash != hex.EncodeToString(bytes.Repeat([]byte{1}, 32)) ||
		e1.ActorType != apigen.AuditEventActorType(audit.ActorUser) || e1.Action != audit.ActionClaimCreated {
		t.Errorf("first event %+v", e1)
	}
	if e2.Seq != 2 || e2.PrevHash == nil || *e2.PrevHash != e1.Hash || e2.Details["to"] != "validating" {
		t.Errorf("second event %+v", e2)
	}

	rec = do(h, call{method: http.MethodGet, path: auditPath(newClaimID, "?limit=2&cursor="+*first.NextCursor), auth: auth})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	second := decode[apigen.AuditEventPage](t, rec)
	if len(second.Items) != 1 || second.Items[0].Seq != 3 || second.NextCursor != nil {
		t.Errorf("second page %+v, want the third event alone and no cursor", second)
	}

	// Without a limit, the contract's page of 50 holds the whole trail.
	all := decode[apigen.AuditEventPage](t, do(h, call{method: http.MethodGet, path: auditPath(newClaimID, ""), auth: auth}))
	var seqs []int32
	for _, e := range all.Items {
		seqs = append(seqs, e.Seq)
	}
	if !slices.Equal(seqs, []int32{1, 2, 3}) || all.NextCursor != nil {
		t.Errorf("the whole trail is %v (cursor %v), want 1, 2, 3", seqs, all.NextCursor)
	}
}

// TestListAuditEventsRefusals: an unknown claim is a 404, and a cursor the trail didn't give is
// a 400 pointing at it.
func TestListAuditEventsRefusals(t *testing.T) {
	h, _ := newAPI(t, &fakeClaims{claim: storedClaim("alice"), trail: trail()})
	auth := "Bearer " + token(t, platform.RoleAdmin, "admin-1")
	problemOf(t, do(h, call{method: http.MethodGet, path: auditPath(uuid.MustParse("01939999-0000-7000-8000-000000000000"), ""), auth: auth}),
		http.StatusNotFound, "not_found")
	for _, cursor := range []string{"zz!", "MA", "LTE", "MDE", "YWJj"} { // bad base64, "0", "-1", "01", "abc"
		p := problemOf(t, do(h, call{method: http.MethodGet, path: auditPath(newClaimID, "?cursor="+cursor), auth: auth}),
			http.StatusBadRequest, "validation_failed")
		if !slices.Contains(pointers(p), "/query/cursor") {
			t.Errorf("cursor %q: pointers %q", cursor, pointers(p))
		}
	}
}
