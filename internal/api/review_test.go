package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/api/apigen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
)

var (
	taskID = uuid.MustParse("01934444-5555-7666-8777-000000000001")
	lineA  = uuid.MustParse("01934444-5555-7666-8777-0000000000a1")
)

func reviewTask() claims.ReviewTask {
	v := int32(2)
	return claims.ReviewTask{ID: taskID, ClaimID: newClaimID, AdjudicationVersion: &v, Reasons: []string{"high_value"},
		Status: claims.TaskOpen, CreatedAt: createdAt, AwaitsDecision: true, ClaimedPaise: 13708800}
}

// TestReviewRoles: a reviewer lists, leases and decides; an admin only lists; a submitter does
// none of the three.
func TestReviewRoles(t *testing.T) {
	decide := `{"outcome":"approve","reasonCodes":["verified"],"claimVersion":3}`
	for _, tt := range []struct {
		role       platform.Role
		method     string
		path, body string
		want       int
	}{
		{platform.RoleReviewer, http.MethodGet, "/v1/review-tasks", "", http.StatusOK},
		{platform.RoleAdmin, http.MethodGet, "/v1/review-tasks", "", http.StatusOK},
		{platform.RoleSubmitter, http.MethodGet, "/v1/review-tasks", "", http.StatusForbidden},
		{platform.RoleReviewer, http.MethodPost, "/v1/review-tasks/" + taskID.String() + "/claim", "", http.StatusOK},
		{platform.RoleAdmin, http.MethodPost, "/v1/review-tasks/" + taskID.String() + "/claim", "", http.StatusForbidden},
		{platform.RoleSubmitter, http.MethodPost, "/v1/review-tasks/" + taskID.String() + "/claim", "", http.StatusForbidden},
		{platform.RoleReviewer, http.MethodPost, "/v1/review-tasks/" + taskID.String() + "/decision", decide, http.StatusOK},
		{platform.RoleAdmin, http.MethodPost, "/v1/review-tasks/" + taskID.String() + "/decision", decide, http.StatusForbidden},
		{platform.RoleSubmitter, http.MethodPost, "/v1/review-tasks/" + taskID.String() + "/decision", decide, http.StatusForbidden},
	} {
		t.Run(fmt.Sprintf("%s %s %s", tt.role, tt.method, tt.path), func(t *testing.T) {
			store := &fakeClaims{task: reviewTask(), tasks: []claims.ReviewTask{reviewTask()}}
			h, _ := newAPI(t, store)
			rec := do(h, call{method: tt.method, path: tt.path, body: tt.body, auth: "Bearer " + token(t, tt.role, "person-1")})
			if tt.want == http.StatusForbidden {
				problemOf(t, rec, http.StatusForbidden, "role_not_allowed")
				if store.leasedBy != "" || store.decision != nil {
					t.Error("a refused caller reached the store")
				}
				return
			}
			if rec.Code != tt.want {
				t.Fatalf("status %d, want %d; body %s", rec.Code, tt.want, rec.Body)
			}
		})
	}
}

func TestListReviewTasksPassesItsFilterAndCursor(t *testing.T) {
	store := &fakeClaims{tasks: []claims.ReviewTask{reviewTask()}, next: "next-page"}
	h, _ := newAPI(t, store)
	rec := do(h, call{method: http.MethodGet, path: "/v1/review-tasks?status=open&reasonCode=high_value&limit=7&cursor=abc",
		auth: "Bearer " + token(t, platform.RoleReviewer, "rev-1")})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if want := (claims.TaskFilter{Status: "open", Reason: "high_value", After: "abc", Limit: 7}); store.filter != want {
		t.Errorf("filter %+v, want %+v", store.filter, want)
	}
	var page apigen.ReviewTaskPage
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || *page.Items[0].AdjudicationVersion != 2 || page.Items[0].ClaimedPaise != 13708800 ||
		page.NextCursor == nil || *page.NextCursor != "next-page" {
		t.Errorf("page %+v", page)
	}

	do(h, call{method: http.MethodGet, path: "/v1/review-tasks?claimId=" + newClaimID.String(), auth: "Bearer " + token(t, platform.RoleReviewer, "rev-1")})
	if store.filter.ClaimID == nil || *store.filter.ClaimID != newClaimID {
		t.Errorf("the claim filter is %v, want %s", store.filter.ClaimID, newClaimID)
	}

	do(h, call{method: http.MethodGet, path: "/v1/review-tasks", auth: "Bearer " + token(t, platform.RoleAdmin, "admin-1")})
	if store.filter.Limit != 50 || store.filter.Status != "" {
		t.Errorf("the default filter is %+v, want a page of 50 of every undecided task", store.filter)
	}

	store.reviewErr = claims.ErrBadCursor
	p := problemOf(t, do(h, call{method: http.MethodGet, path: "/v1/review-tasks?cursor=zz", auth: "Bearer " + token(t, platform.RoleReviewer, "rev-1")}),
		http.StatusBadRequest, "validation_failed")
	if !slices.Contains(pointers(p), "/query/cursor") {
		t.Errorf("pointers %q", pointers(p))
	}
}

// TestReviewStoreErrors: each refusal of the store is its problem.
func TestReviewStoreErrors(t *testing.T) {
	lease := call{method: http.MethodPost, path: "/v1/review-tasks/" + taskID.String() + "/claim"}
	decision := call{method: http.MethodPost, path: "/v1/review-tasks/" + taskID.String() + "/decision",
		body: fmt.Sprintf(`{"outcome":"correct","reasonCodes":["misread_amount"],"claimVersion":3,
			"changes":[{"lineItemId":%q,"field":"amountPaise","value":"700000"}]}`, lineA)}
	for _, tt := range []struct {
		name    string
		call    call
		err     error
		status  int
		code    string
		pointer string
	}{
		{"leasing a task that doesn't exist", lease, claims.ErrTaskNotFound, http.StatusNotFound, "not_found", ""},
		{"leasing one's own claim", lease, claims.ErrOwnClaim, http.StatusForbidden, "own_claim", ""},
		{"leasing another's task", lease, claims.ErrTaskLeased, http.StatusConflict, "task_leased", ""},
		{"leasing a decided task", lease, claims.ErrTaskDecided, http.StatusConflict, "task_decided", ""},
		{"deciding without the lease", decision, claims.ErrTaskLeased, http.StatusConflict, "task_leased", ""},
		{"deciding a decided task", decision, claims.ErrTaskDecided, http.StatusConflict, "task_decided", ""},
		{"deciding on a stale version", decision, claims.ErrStaleVersion, http.StatusConflict, "stale_version", ""},
		{"approving nothing", decision, claims.ErrNothingToApprove, http.StatusConflict, "nothing_to_approve", ""},
		{"deciding with no workflow waiting", decision, claims.ErrNoWaitingWorkflow, http.StatusConflict, "no_waiting_workflow", ""},
		{"deciding one's own claim", decision, claims.ErrOwnClaim, http.StatusForbidden, "own_claim", ""},
		{"a line the claim doesn't have", decision, &claims.LineError{Change: 0}, http.StatusUnprocessableEntity, "unknown_line", "/changes/0/lineItemId"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := &fakeClaims{task: reviewTask(), reviewErr: tt.err}
			h, _ := newAPI(t, store)
			c := tt.call
			c.auth = "Bearer " + token(t, platform.RoleReviewer, "rev-1")
			p := problemOf(t, do(h, c), tt.status, tt.code)
			if tt.pointer != "" && !slices.Contains(pointers(p), tt.pointer) {
				t.Errorf("pointers %q, want %s", pointers(p), tt.pointer)
			}
		})
	}
}

// TestDecisionsTheClosedListsRefuse are refused before the store sees them: 422 with a pointer
// at the change or the reason code, or 400 when the contract's own enum refuses the field.
func TestDecisionsTheClosedListsRefuse(t *testing.T) {
	line := fmt.Sprintf(`"lineItemId":%q,`, lineA)
	for _, tt := range []struct {
		name, body string
		status     int
		code       string
		pointer    string
	}{
		{"a correction can't change a category",
			`{"outcome":"correct","reasonCodes":["misread_amount"],"claimVersion":3,"changes":[{` + line + `"field":"category","value":"diagnostics"}]}`,
			http.StatusUnprocessableEntity, "change_not_allowed", "/changes/0"},
		{"an approval changes nothing",
			`{"outcome":"approve","reasonCodes":["verified"],"claimVersion":3,"changes":[{` + line + `"field":"amountPaise","value":"1"}]}`,
			http.StatusUnprocessableEntity, "change_not_allowed", "/changes/0"},
		{"a correction needs a change", `{"outcome":"correct","reasonCodes":["misread_amount"],"claimVersion":3}`,
			http.StatusUnprocessableEntity, "change_not_allowed", "/changes"},
		{"a reason code outside the outcome's list",
			`{"outcome":"approve","reasonCodes":["wrong_category"],"claimVersion":3}`,
			http.StatusUnprocessableEntity, "reason_code_not_allowed", "/reasonCodes/0"},
		{"a line field without its line",
			`{"outcome":"correct","reasonCodes":["misread_date"],"claimVersion":3,"changes":[{"field":"serviceDate","value":"2026-10-02"}]}`,
			http.StatusUnprocessableEntity, "change_not_allowed", "/changes/0"},
		{"a value in the wrong format",
			`{"outcome":"correct","reasonCodes":["misread_amount"],"claimVersion":3,"changes":[{` + line + `"field":"amountPaise","value":"₹7,000"}]}`,
			http.StatusUnprocessableEntity, "change_not_allowed", "/changes/0"},
		{"a field the contract doesn't list",
			`{"outcome":"override","reasonCodes":["wrong_category"],"claimVersion":3,"changes":[{` + line + `"field":"payablePaise","value":"0"}]}`,
			http.StatusBadRequest, "validation_failed", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := &fakeClaims{task: reviewTask()}
			h, _ := newAPI(t, store)
			p := problemOf(t, do(h, call{method: http.MethodPost, path: "/v1/review-tasks/" + taskID.String() + "/decision", body: tt.body,
				auth: "Bearer " + token(t, platform.RoleReviewer, "rev-1")}), tt.status, tt.code)
			if tt.pointer != "" && !slices.Contains(pointers(p), tt.pointer) {
				t.Errorf("pointers %q, want %s", pointers(p), tt.pointer)
			}
			if store.decision != nil {
				t.Error("the store saw a decision the closed lists refuse")
			}
		})
	}
}

func TestDecideReviewTaskPassesTheDecision(t *testing.T) {
	decided := reviewTask()
	decided.Status, decided.Outcome = claims.TaskDecided, ptr("override")
	at := createdAt.Add(time.Hour)
	decided.DecidedAt = &at
	store := &fakeClaims{task: decided}
	h, _ := newAPI(t, store)
	rec := do(h, call{method: http.MethodPost, path: "/v1/review-tasks/" + taskID.String() + "/decision",
		auth: "Bearer " + token(t, platform.RoleReviewer, "rev-1"),
		body: fmt.Sprintf(`{"outcome":"override","reasonCodes":["wrong_category","wrong_condition"],"claimVersion":3,"note":"ICU line",
			"changes":[{"lineItemId":%q,"field":"category","value":"icu-charges"},{"field":"preExisting","value":"false"}]}`, lineA)})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	d := store.decision
	if d == nil || d.Reviewer != "rev-1" || d.Outcome != "override" || d.ClaimVersion != 3 || *d.Note != "ICU line" ||
		!slices.Equal(d.Reasons, []string{"wrong_category", "wrong_condition"}) || len(d.Changes) != 2 ||
		*d.Changes[0].LineItemID != lineA || d.Changes[0].Field != "category" || d.Changes[1].LineItemID != nil {
		t.Fatalf("decision %+v", d)
	}
	var view apigen.ReviewTask
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Status != "decided" || view.Outcome == nil || *view.Outcome != "override" || view.DecidedAt == nil {
		t.Errorf("view %+v", view)
	}
}

func ptr[T any](v T) *T { return &v }
