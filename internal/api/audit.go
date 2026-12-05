package api

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/api/apigen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/audit"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/platform"
)

// ListAuditEvents returns one page of a claim's audit trail in chain order, oldest first, for
// the reviewer's page. Roles: reviewer, admin. The cursor is opaque: the last event's sequence
// number, encoded.
func (s *Server) ListAuditEvents(ctx context.Context, req apigen.ListAuditEventsRequestObject) (apigen.ListAuditEventsResponseObject, error) {
	caller, ok := principalFrom(ctx)
	if !ok {
		return nil, errors.New("no caller on an authenticated operation")
	}
	if caller.Role != platform.RoleReviewer && caller.Role != platform.RoleAdmin {
		return apigen.ListAuditEvents403ApplicationProblemPlusJSONResponse{
			ForbiddenApplicationProblemPlusJSONResponse: apigen.ForbiddenApplicationProblemPlusJSONResponse(
				forbiddenRole(ctx, "Only reviewers and admins can read a claim's audit trail.")),
		}, nil
	}
	limit := defaultPage
	if p := req.Params.Limit; p != nil {
		limit = int(*p)
	}
	var after int32
	if p := req.Params.Cursor; p != nil {
		seq, ok := decodeSeqCursor(*p)
		if !ok {
			return apigen.ListAuditEvents400ApplicationProblemPlusJSONResponse{
				BadRequestApplicationProblemPlusJSONResponse: apigen.BadRequestApplicationProblemPlusJSONResponse(
					validationFailed(ctx, apigen.FieldError{Pointer: "/query/cursor", Detail: "not a cursor this trail gave"})),
			}, nil
		}
		after = seq
	}
	if _, err := s.claims.Get(ctx, req.ClaimID); errors.Is(err, claims.ErrNotFound) {
		return apigen.ListAuditEvents404ApplicationProblemPlusJSONResponse{
			NotFoundApplicationProblemPlusJSONResponse: apigen.NotFoundApplicationProblemPlusJSONResponse(notFoundProblem(ctx)),
		}, nil
	} else if err != nil {
		return nil, fmt.Errorf("reading claim %s: %w", req.ClaimID, err)
	}
	// One event more than the page, to know whether another page follows.
	records, err := s.claims.AuditEvents(ctx, req.ClaimID, after, limit+1)
	if err != nil {
		return nil, fmt.Errorf("reading claim %s's audit events: %w", req.ClaimID, err)
	}
	page := apigen.AuditEventPage{Items: make([]apigen.AuditEvent, 0, min(len(records), limit))}
	for i, r := range records {
		if i == limit {
			next := encodeSeqCursor(records[limit-1].Seq)
			page.NextCursor = &next
			break
		}
		page.Items = append(page.Items, auditEventView(r))
	}
	return apigen.ListAuditEvents200JSONResponse(page), nil
}

// auditEventView is an event as the contract shows it. Details hold strings and int64s only
// (audit.Details), so every amount is written as an exact JSON integer.
func auditEventView(r audit.Record) apigen.AuditEvent {
	v := apigen.AuditEvent{
		Seq: r.Seq, OccurredAt: r.OccurredAt, ActorType: apigen.AuditEventActorType(r.Actor.Type), ActorID: r.Actor.ID,
		Action: r.Action, Details: make(map[string]any, len(r.Details)), Hash: hex.EncodeToString(r.Hash),
	}
	for k, d := range r.Details {
		v.Details[k] = d
	}
	if r.PrevHash != nil {
		prev := hex.EncodeToString(r.PrevHash)
		v.PrevHash = &prev
	}
	return v
}

// The trail's cursor is the last event's sequence number, base64url-encoded so that callers
// treat it as opaque.
func encodeSeqCursor(seq int32) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(int64(seq), 10)))
}

func decodeSeqCursor(c string) (int32, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return 0, false
	}
	seq, err := strconv.ParseInt(string(raw), 10, 32)
	if err != nil || seq < 1 || strconv.FormatInt(seq, 10) != string(raw) {
		return 0, false
	}
	return int32(seq), true
}
