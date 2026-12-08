package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
)

func storedAdjudication() *claims.Adjudication {
	line := uuid.MustParse("01931111-2222-7333-8444-0000000000a1")
	doc := uuid.MustParse("01931111-2222-7333-8444-000000000001")
	served := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	return &claims.Adjudication{
		ID: uuid.MustParse("01931111-2222-7333-8444-0000000000b1"), ClaimID: newClaimID, Version: 1,
		RulePack: "arogya-sanjeevani/godigit-2024@1+sha256:ab", ClaimedPaise: 12500000, BilledPaise: 800000, PayablePaise: 750000,
		Flags:   json.RawMessage(`[{"code":"room_days_mismatch","lineId":"B1-L001"},{"code":"bill_discount","figurePaise":0}]`),
		Reasons: []string{"bill_discount", "room_days_mismatch"}, CreatedAt: time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC),
		Lines: []claims.AdjudicationLine{{
			LineItemID: line, Label: "B1-L001", DocumentID: doc, Page: 1, Description: "Room Rent", ServiceDate: &served,
			Category: "room-rent", Confidence: 95, ClauseIDs: []string{"C.I.1"}, Flags: nil, BilledPaise: 800000, PayablePaise: 750000,
		}},
		Adjustments: []claims.Adjustment{{
			ID: uuid.MustParse("01931111-2222-7333-8444-0000000000c1"), LineItemID: &line, RuleID: "daily-cap-room",
			ClauseID: "C.I.1(i)", DeductedPaise: 50000, Explanation: "Room charges above the daily room cap (C.I.1(i)): ₹500.00 deducted from B1-L001.",
		}},
	}
}

const wantAdjudication = `{
	"claimId": "01931111-2222-7333-8444-555566667777",
	"version": 1,
	"rulePack": "arogya-sanjeevani/godigit-2024@1+sha256:ab",
	"claimedPaise": 12500000,
	"payablePaise": 750000,
	"reasonCodes": ["bill_discount", "room_days_mismatch"],
	"flags": [{"code": "room_days_mismatch", "lineLabel": "B1-L001"}, {"code": "bill_discount", "figurePaise": 0}],
	"lineItems": [{
		"id": "01931111-2222-7333-8444-0000000000a1",
		"label": "B1-L001",
		"description": "Room Rent",
		"category": "room-rent",
		"serviceDate": "2026-10-01",
		"amountPaise": 800000,
		"payablePaise": 750000,
		"confidence": 95,
		"clauseIds": ["C.I.1"],
		"flags": [],
		"source": {"documentId": "01931111-2222-7333-8444-000000000001", "page": 1}
	}],
	"adjustments": [{
		"id": "01931111-2222-7333-8444-0000000000c1",
		"lineItemId": "01931111-2222-7333-8444-0000000000a1",
		"ruleId": "daily-cap-room",
		"clauseId": "C.I.1(i)",
		"deductedPaise": 50000,
		"explanation": "Room charges above the daily room cap (C.I.1(i)): ₹500.00 deducted from B1-L001."
	}],
	"createdAt": "2026-11-12T09:00:00Z"
}`

// TestGetAdjudicationByRole: the submitter who created the claim, a reviewer
// and an admin see the adjudication; another submitter gets a 404.
func TestGetAdjudicationByRole(t *testing.T) {
	path := "/v1/claims/" + newClaimID.String() + "/adjudication"
	for _, tc := range []struct {
		name       string
		role       platform.Role
		sub        string
		wantStatus int
	}{
		{"its submitter", platform.RoleSubmitter, "alice", http.StatusOK},
		{"a reviewer", platform.RoleReviewer, "rev-1", http.StatusOK},
		{"an admin", platform.RoleAdmin, "admin-1", http.StatusOK},
		{"another submitter", platform.RoleSubmitter, "bob", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := storedClaim("alice")
			c.Status = claims.StatusInReview
			h, _ := newAPI(t, &fakeClaims{claim: c, adjudication: storedAdjudication()})
			rec := do(h, call{method: http.MethodGet, path: path, auth: "Bearer " + token(t, tc.role, tc.sub)})
			if tc.wantStatus == http.StatusNotFound {
				problemOf(t, rec, http.StatusNotFound, "not_found")
				return
			}
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body)
			}
			assertJSON(t, rec.Body.Bytes(), wantAdjudication)
		})
	}
}

// TestGetAdjudicationListsExcludedDuplicates: a line left out as a repeat comes with the line
// it repeats and its amount; an adjudication with none has no excludedLines at all (the golden
// body above).
func TestGetAdjudicationListsExcludedDuplicates(t *testing.T) {
	a := storedAdjudication()
	served := time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)
	a.Excluded = []claims.ExcludedLine{{
		LineItemID: uuid.MustParse("01931111-2222-7333-8444-0000000000a2"), Label: "B2-L001",
		DocumentID: uuid.MustParse("01931111-2222-7333-8444-000000000001"), Page: 3, Description: "Inj. Vancomycin 1 g",
		ServiceDate: &served, AmountPaise: 84000, DuplicateOf: "B1-L010",
	}}
	c := storedClaim("alice")
	c.Status = claims.StatusInReview
	h, _ := newAPI(t, &fakeClaims{claim: c, adjudication: a})
	rec := do(h, call{method: http.MethodGet, path: "/v1/claims/" + newClaimID.String() + "/adjudication", auth: "Bearer " + token(t, platform.RoleReviewer, "rev-1")})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body)
	}
	var got struct {
		ExcludedLines json.RawMessage `json:"excludedLines"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ExcludedLines == nil {
		t.Fatalf("no excludedLines in %s", rec.Body)
	}
	assertJSON(t, got.ExcludedLines, `[{
		"id": "01931111-2222-7333-8444-0000000000a2",
		"label": "B2-L001",
		"description": "Inj. Vancomycin 1 g",
		"serviceDate": "2026-10-02",
		"amountPaise": 84000,
		"duplicateOf": "B1-L010",
		"source": {"documentId": "01931111-2222-7333-8444-000000000001", "page": 3}
	}]`)
}

// TestGetAdjudicationNotFound: a claim with no adjudication (the engine
// couldn't run it, or it hasn't reached one) and an unknown claim are 404s.
func TestGetAdjudicationNotFound(t *testing.T) {
	h, _ := newAPI(t, &fakeClaims{claim: storedClaim("alice")})
	tok := "Bearer " + token(t, platform.RoleReviewer, "rev-1")
	problemOf(t, do(h, call{method: http.MethodGet, path: "/v1/claims/" + newClaimID.String() + "/adjudication", auth: tok}),
		http.StatusNotFound, "not_found")
	problemOf(t, do(h, call{method: http.MethodGet, path: "/v1/claims/01931111-2222-7333-8444-999999999999/adjudication", auth: tok}),
		http.StatusNotFound, "not_found")
}

// TestGetClaimShowsReasonsAndTotals: from in_review a claim carries its review
// reasons, and once it has an adjudication its totals; a claim routed with no
// engine run carries its reasons and no totals.
func TestGetClaimShowsReasonsAndTotals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		review claims.Review
		want   string
	}{
		{"computed", claims.Review{HasTask: true, Reasons: []string{"high_value"}, HasTotals: true,
			ClaimedPaise: 12500000, PayablePaise: 750000, DeductedPaise: 50000},
			`{"reviewReasonCodes": ["high_value"], "totals": {"claimedPaise": 12500000, "payablePaise": 750000, "deductedPaise": 50000}}`},
		{"not computable", claims.Review{HasTask: true, Reasons: []string{"no_stay", "not_computable"}},
			`{"reviewReasonCodes": ["no_stay", "not_computable"]}`},
		{"a clean claim's task", claims.Review{HasTask: true, Reasons: []string{}}, `{"reviewReasonCodes": []}`},
		{"no task yet", claims.Review{}, `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := storedClaim("alice")
			c.Status = claims.StatusInReview
			h, _ := newAPI(t, &fakeClaims{claim: c, review: tc.review})
			rec := do(h, call{method: http.MethodGet, path: "/v1/claims/" + newClaimID.String(), auth: "Bearer " + token(t, platform.RoleReviewer, "rev-1")})
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
			}
			var got, want map[string]json.RawMessage
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
				t.Fatal(err)
			}
			for _, k := range []string{"reviewReasonCodes", "totals"} {
				w, wok := want[k]
				g, gok := got[k]
				if wok != gok {
					t.Errorf("%s present %v, want %v", k, gok, wok)
					continue
				}
				if wok {
					assertJSON(t, g, string(w))
				}
			}
		})
	}
}

func TestGetClaimShowsItsRequestForDocuments(t *testing.T) {
	c := storedClaim("alice")
	c.Status = claims.StatusAwaitingDocuments
	asked := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	store := &fakeClaims{claim: c, request: claims.DocumentRequest{
		ID: uuid.MustParse("01931111-2222-7333-8444-0000000000f1"), ClaimID: c.ID, Types: []string{"claim_form", "kyc"},
		WaitSeconds: 86400, CreatedAt: asked, DueAt: asked.Add(24 * time.Hour),
	}}
	h, _ := newAPI(t, store)
	rec := do(h, call{method: http.MethodGet, path: "/v1/claims/" + newClaimID.String(), auth: "Bearer " + token(t, platform.RoleSubmitter, "alice")})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body)
	}
	var body struct {
		Status          string `json:"status"`
		DocumentRequest *struct {
			Types       []string  `json:"types"`
			RequestedAt time.Time `json:"requestedAt"`
			DueAt       time.Time `json:"dueAt"`
		} `json:"documentRequest"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	r := body.DocumentRequest
	if body.Status != "awaiting_documents" || r == nil || len(r.Types) != 2 || r.Types[1] != "kyc" || !r.DueAt.Equal(asked.Add(24*time.Hour)) || !r.RequestedAt.Equal(asked) {
		t.Errorf("claim = %+v", body)
	}

	// A claim never asked has no documentRequest at all.
	h, _ = newAPI(t, &fakeClaims{claim: storedClaim("alice")})
	rec = do(h, call{method: http.MethodGet, path: "/v1/claims/" + newClaimID.String(), auth: "Bearer " + token(t, platform.RoleSubmitter, "alice")})
	if strings.Contains(rec.Body.String(), "documentRequest") {
		t.Errorf("a claim never asked shows a request: %s", rec.Body)
	}
}
