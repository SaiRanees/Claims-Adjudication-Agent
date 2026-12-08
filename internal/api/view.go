package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/api/apigen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
)

// renderCreated is the response to a create. The store keeps it under the idempotency key,
// so a retry gets the same body.
func renderCreated(c claims.Claim) (claims.Response, error) {
	body, err := json.Marshal(claimView(c, nil, nil))
	if err != nil {
		return claims.Response{}, fmt.Errorf("encoding the claim: %w", err)
	}
	return claims.Response{Status: http.StatusCreated, Body: body}, nil
}

// requestHash is SHA-256 over the operation and the decoded request. Hashing the decoded
// request, re-encoded in the generated struct's fixed field order, means a retry that
// formats the same JSON differently still counts as the same request.
func requestHash(operation string, request any) ([32]byte, error) {
	canonical, err := json.Marshal(request)
	if err != nil {
		return [32]byte{}, fmt.Errorf("encoding the request for its hash: %w", err)
	}
	return sha256.Sum256(append([]byte(operation+"\n"), canonical...)), nil
}

func claimView(c claims.Claim, docs []claims.Document, events []claims.StatusEvent) apigen.Claim {
	view := apigen.Claim{
		ID:                 c.ID,
		MemberID:           c.MemberID,
		Status:             apigen.ClaimStatus(c.Status),
		AdmittedOn:         openapi_types.Date{Time: c.AdmittedOn},
		DischargedOn:       openapi_types.Date{Time: c.DischargedOn},
		HospitalName:       c.HospitalName,
		ClaimedAmountPaise: c.ClaimedAmountPaise,
		Version:            c.Version,
		Documents:          make([]apigen.Document, 0, len(docs)),
		Timeline:           timeline(c, events),
		CreatedAt:          c.CreatedAt.UTC(),
		UpdatedAt:          c.UpdatedAt.UTC(),
		SubmittedAt:        utc(c.SubmittedAt),
		DecidedAt:          utc(c.DecidedAt),
	}
	for _, d := range docs {
		view.Documents = append(view.Documents, documentView(d))
	}
	return view
}

// reviewView adds the review's reasons, once the claim has a task, and its totals, once it
// has an adjudication.
func reviewView(view *apigen.Claim, rv claims.Review) {
	if rv.HasTask {
		reasons := append(make([]apigen.ReasonCode, 0, len(rv.Reasons)), rv.Reasons...)
		view.ReviewReasonCodes = &reasons
	}
	if rv.HasTotals {
		view.Totals = &apigen.ClaimTotals{ClaimedPaise: rv.ClaimedPaise, PayablePaise: rv.PayablePaise, DeductedPaise: rv.DeductedPaise}
	}
}

// adjudicationView is a stored adjudication as the contract shows it. The engine's flags are
// stored as rules.Flag encodes them, and a line flag's lineId is the line's label.
func adjudicationView(a claims.Adjudication) (apigen.Adjudication, error) {
	var flags []struct {
		Code        string `json:"code"`
		LineID      string `json:"lineId"`
		FigurePaise *int64 `json:"figurePaise"`
	}
	if err := json.Unmarshal(a.Flags, &flags); err != nil {
		return apigen.Adjudication{}, fmt.Errorf("decoding the engine's flags: %w", err)
	}
	view := apigen.Adjudication{
		ClaimID: a.ClaimID, Version: a.Version, RulePack: a.RulePack, ClaimedPaise: a.ClaimedPaise,
		PayablePaise: a.PayablePaise, CreatedAt: a.CreatedAt.UTC(),
		LineItems: make([]apigen.LineItem, 0, len(a.Lines)), Adjustments: make([]apigen.Adjustment, 0, len(a.Adjustments)),
		ReasonCodes: make([]apigen.ReasonCode, 0, len(a.Reasons)), Flags: make([]apigen.EngineFlag, 0, len(flags)),
	}
	view.ReasonCodes = append(view.ReasonCodes, a.Reasons...)
	for _, f := range flags {
		ef := apigen.EngineFlag{Code: f.Code, FigurePaise: f.FigurePaise}
		if f.LineID != "" {
			label := f.LineID
			ef.LineLabel = &label
		}
		view.Flags = append(view.Flags, ef)
	}
	for _, l := range a.Lines {
		li := apigen.LineItem{
			ID: l.LineItemID, Label: l.Label, Description: l.Description, Category: l.Category,
			AmountPaise: l.BilledPaise, PayablePaise: l.PayablePaise, Confidence: l.Confidence,
			ClauseIds: nonNil(l.ClauseIDs), Flags: nonNil(l.Flags),
			Source: apigen.SourceRef{DocumentID: l.DocumentID, Page: l.Page},
		}
		if l.ServiceDate != nil {
			li.ServiceDate = &openapi_types.Date{Time: *l.ServiceDate}
		}
		view.LineItems = append(view.LineItems, li)
	}
	if len(a.Excluded) > 0 {
		excluded := make([]apigen.ExcludedLine, 0, len(a.Excluded))
		for _, l := range a.Excluded {
			el := apigen.ExcludedLine{
				ID: l.LineItemID, Label: l.Label, Description: l.Description, AmountPaise: l.AmountPaise,
				DuplicateOf: l.DuplicateOf, Source: apigen.SourceRef{DocumentID: l.DocumentID, Page: l.Page},
			}
			if l.ServiceDate != nil {
				el.ServiceDate = &openapi_types.Date{Time: *l.ServiceDate}
			}
			excluded = append(excluded, el)
		}
		view.ExcludedLines = &excluded
	}
	for _, adj := range a.Adjustments {
		view.Adjustments = append(view.Adjustments, apigen.Adjustment{
			ID: adj.ID, LineItemID: adj.LineItemID, RuleID: adj.RuleID, ClauseID: adj.ClauseID,
			DeductedPaise: adj.DeductedPaise, Explanation: adj.Explanation,
		})
	}
	return view, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// timeline lists every status the claim has had, oldest first, from its audit events (week 6,
// session 3). The events record no claim version, so only the current status carries one, from
// the claim row. When the last event isn't the claim's current status (the create response,
// built before any event is read, or a row a test moved by hand), the row's status ends the
// list, at its creation for a draft and its last update otherwise.
func timeline(c claims.Claim, events []claims.StatusEvent) []apigen.ClaimStatusEvent {
	out := make([]apigen.ClaimStatusEvent, 0, len(events)+1)
	for _, e := range events {
		out = append(out, apigen.ClaimStatusEvent{Status: apigen.ClaimStatus(e.Status), At: e.At.UTC()})
	}
	if n := len(out); n == 0 || out[n-1].Status != apigen.ClaimStatus(c.Status) {
		at := c.UpdatedAt
		if c.Status == claims.StatusDraft {
			at = c.CreatedAt
		}
		out = append(out, apigen.ClaimStatusEvent{Status: apigen.ClaimStatus(c.Status), At: at.UTC()})
	}
	v := c.Version
	out[len(out)-1].Version = &v
	return out
}

// uploadView is a registered file and how to upload it.
func uploadView(r documents.Registered) apigen.DocumentUpload {
	return apigen.DocumentUpload{
		Document: documentView(r.Document),
		Upload: apigen.UploadInstructions{
			Method:    apigen.PUT,
			URL:       r.Upload.URL,
			Headers:   r.Upload.Headers,
			ExpiresAt: r.Upload.ExpiresAt.UTC(),
		},
	}
}

func documentView(d claims.Document) apigen.Document {
	view := apigen.Document{
		ID:          d.ID,
		ClaimID:     d.ClaimID,
		Status:      apigen.DocumentStatus(d.Status),
		FileName:    d.FileName,
		ContentType: apigen.DocumentContentType(d.ContentType),
		SizeBytes:   d.SizeBytes,
		Sha256:      hex.EncodeToString(d.SHA256),
		PageCount:   d.PageCount,
		CreatedAt:   d.CreatedAt.UTC(),
		UploadedAt:  utc(d.UploadedAt),
		CheckedAt:   utc(d.CheckedAt),
	}
	if d.RejectionReason != nil {
		reason := apigen.DocumentRejectionReason(*d.RejectionReason)
		view.RejectionReason = &reason
	}
	return view
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// requestView is the claim's one request for documents as the contract shows it (ADR 0025).
func requestView(r claims.DocumentRequest) *apigen.DocumentRequest {
	types := make([]apigen.DocumentRequestTypes, len(r.Types))
	for i, t := range r.Types {
		types[i] = apigen.DocumentRequestTypes(t)
	}
	return &apigen.DocumentRequest{Types: types, RequestedAt: r.CreatedAt.UTC(), DueAt: r.DueAt.UTC()}
}
