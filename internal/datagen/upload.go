package datagen

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/api/apigen"
)

// The upload client (week 4, session 5) puts a rendered packet through the public API as a
// submitter would: create the claim, register each file, PUT it to its signed URL, complete it,
// wait for the worker's checks and submit. It speaks only HTTP to the API and the object store's
// signed URLs, never to a database or a queue, so what it does is what any client can do.

// ClaimFields are what a claim needs from a packet: the dates and amount its claim form prints.
type ClaimFields struct {
	Admitted     string // YYYY-MM-DD
	Discharged   string // YYYY-MM-DD
	ClaimedPaise int64
	// FromForm is false when the packet has no claim form, so the values are the spec's own.
	FromForm bool
}

// ClaimFieldsOf reads the claim form's admission date, discharge date and claimed amount from the
// packet's truth, which holds each as printed and as a value. A packet with no claim form gets the
// spec's values, which are what the form would have printed. A form that lacks one is an error.
func ClaimFieldsOf(s Spec, t Truth) (ClaimFields, error) {
	f := ClaimFields{Admitted: s.Facts.Admission, Discharged: s.Facts.Discharge, ClaimedPaise: s.ClaimForm.ClaimedAmount}
	for _, d := range t.Other {
		if d.Type != DocClaimForm {
			continue
		}
		got := map[string]string{}
		for _, fld := range d.Fields {
			got[fld.Name] = fld.Value
		}
		amount, err := strconv.ParseInt(got["claimed_amount"], 10, 64)
		if got["admission"] == "" || got["discharge"] == "" || err != nil || amount <= 0 {
			return ClaimFields{}, fmt.Errorf("the claim form of %s doesn't print an admission, a discharge and a claimed amount", s.ID)
		}
		return ClaimFields{Admitted: got["admission"], Discharged: got["discharge"], ClaimedPaise: amount, FromForm: true}, nil
	}
	return f, nil
}

// IdempotencyKey derives the key for creating a scenario's claim from the scenario and what the
// claim form prints, so running the upload again finds the claim it created (for the 24 hours the
// API keeps a key), and a changed packet can't be mistaken for the same request.
func IdempotencyKey(scenario string, f ClaimFields) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("claims-agent/upload/%s\n%s\n%s\n%d", scenario, f.Admitted, f.Discharged, f.ClaimedPaise)))
	return "datagen/" + scenario + "/" + hex.EncodeToString(sum[:8])
}

// UploadEvent reports a step of an upload. Step is "created", "registered", "uploaded",
// "checked", "waiting" or "submitted".
type UploadEvent struct {
	Step    string
	ClaimID uuid.UUID
	File    string
	Detail  string
}

// Uploader runs uploads against one API.
type Uploader struct {
	// BaseURL is the API's address, such as http://localhost:8080.
	BaseURL string
	// Token is a submitter's bearer token (go run ./cmd/dev token submitter <subject>).
	Token string
	// HTTP is the client to use; nil means http.DefaultClient.
	HTTP *http.Client
	// PollEvery is how often to ask whether the checks are done (default 500 ms), and
	// CheckTimeout how long to wait for them (default 10 minutes).
	PollEvery, CheckTimeout time.Duration
	// Progress, if set, is told of each step.
	Progress func(UploadEvent)
	// Member, if set, is the member the claim is made for, in place of the scenario's seeded one
	// (MemberID). The review acceptance test uses it to keep a finalized claim's ledger entries off
	// the seeded policy years (ADR 0024).
	Member uuid.UUID
	// Withhold names document types whose files are not sent: a file whose pages are all of these
	// types stays back, as a submitter who forgot it would leave it, so the claim is asked for it
	// (ADR 0025). The result lists what was held back.
	Withhold []DocumentType
}

// UploadedFile is one file of the packet after the upload.
type UploadedFile struct {
	Name       string
	DocumentID uuid.UUID
	Status     apigen.DocumentStatus
	Reason     string
}

// UploadResult is what an upload did.
type UploadResult struct {
	ClaimID uuid.UUID
	Status  apigen.ClaimStatus
	Files   []UploadedFile
	// AlreadySubmitted is set when the claim was past draft before the upload started: nothing
	// was sent.
	AlreadySubmitted bool
	// Withheld lists the files Uploader.Withhold kept back.
	Withheld []string
}

// APIError is a problem the API answered with.
type APIError struct {
	Status int
	Code   string
	Detail string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("the API answered %d %s: %s", e.Status, e.Code, e.Detail)
}

// Upload sends a rendered packet for the scenario, and returns once the claim is submitted. It can
// be run again: the claim is created once per idempotency key, files the API already holds are not
// sent again, and a claim already submitted is left alone. A file the worker rejects stops the
// upload before the submission, with an error naming the file and why; the result still lists it.
func (u *Uploader) Upload(ctx context.Context, s Spec, p Packet) (UploadResult, error) {
	fields, err := ClaimFieldsOf(s, p.Truth)
	if err != nil {
		return UploadResult{}, err
	}
	member := MemberID(s.ID)
	if u.Member != uuid.Nil {
		member = u.Member
	}
	var claim apigen.Claim
	err = u.call(ctx, http.MethodPost, "/v1/claims", http.Header{"Idempotency-Key": {IdempotencyKey(s.ID, fields)}},
		createClaimBody{
			MemberID: member.String(), AdmittedOn: fields.Admitted, DischargedOn: fields.Discharged,
			HospitalName: s.Hospital.Name, ClaimedAmountPaise: fields.ClaimedPaise,
		}, &claim, http.StatusOK, http.StatusCreated)
	if err != nil {
		return UploadResult{}, fmt.Errorf("creating the claim: %w", err)
	}
	res := UploadResult{ClaimID: claim.ID}
	u.say(UploadEvent{Step: "created", ClaimID: claim.ID})

	// The create response may be the first one, replayed, so read the claim as it is now.
	if claim, err = u.claim(ctx, claim.ID); err != nil {
		return res, err
	}
	res.Status = claim.Status
	if claim.Status != apigen.ClaimStatusDraft {
		res.AlreadySubmitted = true
		res.Files = filesOf(claim.Documents, nil)
		return res, nil
	}

	send, held := p.Files, p.FilesOfTypes(u.Withhold...)
	if len(held) > 0 {
		send = nil
		for _, f := range p.Files {
			if !slices.ContainsFunc(held, func(h RenderedFile) bool { return h.Name == f.Name }) {
				send = append(send, f)
			}
		}
		for _, h := range held {
			res.Withheld = append(res.Withheld, h.Name)
		}
	}
	p.Files = send
	for _, f := range p.Files {
		if err := u.send(ctx, claim, f); err != nil {
			return res, fmt.Errorf("sending %s: %w", f.Name, err)
		}
	}
	if claim, err = u.waitForChecks(ctx, claim.ID, p.Files); err != nil {
		return res, err
	}
	res.Files = filesOf(claim.Documents, p.Files)
	var rejected []string
	for _, f := range res.Files {
		switch f.Status {
		case apigen.DocumentStatusAccepted:
			u.say(UploadEvent{Step: "checked", ClaimID: claim.ID, File: f.Name, Detail: string(f.Status)})
		case apigen.DocumentStatusPendingUpload, apigen.DocumentStatusUploaded, apigen.DocumentStatusRejected:
			rejected = append(rejected, fmt.Sprintf("%s (%s %s)", f.Name, f.Status, f.Reason))
		}
	}
	if len(rejected) > 0 {
		return res, fmt.Errorf("not submitting: %s", strings.Join(rejected, ", "))
	}

	var submitted apigen.Claim
	if err := u.call(ctx, http.MethodPost, "/v1/claims/"+claim.ID.String()+"/submit", nil, nil, &submitted, http.StatusAccepted); err != nil {
		return res, fmt.Errorf("submitting the claim: %w", err)
	}
	res.Status = submitted.Status
	u.say(UploadEvent{Step: "submitted", ClaimID: claim.ID, Detail: string(submitted.Status)})
	return res, nil
}

type createClaimBody struct {
	MemberID           string `json:"memberId"`
	AdmittedOn         string `json:"admittedOn"`
	DischargedOn       string `json:"dischargedOn"`
	HospitalName       string `json:"hospitalName"`
	ClaimedAmountPaise int64  `json:"claimedAmountPaise"`
}

// send registers one file, PUTs it to its signed URL and completes it, unless the API already
// holds it: a file whose copy is uploaded or accepted is skipped.
func (u *Uploader) send(ctx context.Context, claim apigen.Claim, f RenderedFile) error {
	sum := sha256.Sum256(f.Data)
	digest := hex.EncodeToString(sum[:])
	for _, d := range claim.Documents {
		if d.Sha256 == digest && d.Status != apigen.DocumentStatusRejected && d.Status != apigen.DocumentStatusPendingUpload {
			return nil
		}
	}
	var reg apigen.DocumentUpload
	err := u.call(ctx, http.MethodPost, "/v1/claims/"+claim.ID.String()+"/documents", nil, apigen.CreateDocumentUploadRequest{
		ContentType: apigen.DocumentContentType("application/pdf"), FileName: f.Name, SizeBytes: int64(len(f.Data)), Sha256: digest,
	}, &reg, http.StatusOK, http.StatusCreated)
	if err != nil {
		return fmt.Errorf("registering: %w", err)
	}
	u.say(UploadEvent{Step: "registered", ClaimID: claim.ID, File: f.Name})
	if err := u.put(ctx, reg.Upload, f.Data); err != nil {
		return fmt.Errorf("uploading: %w", err)
	}
	u.say(UploadEvent{Step: "uploaded", ClaimID: claim.ID, File: f.Name})
	var done apigen.Document
	if err := u.call(ctx, http.MethodPost, "/v1/claims/"+claim.ID.String()+"/documents/"+reg.Document.ID.String()+"/complete",
		nil, nil, &done, http.StatusOK); err != nil {
		return fmt.Errorf("completing: %w", err)
	}
	return nil
}

// put sends a file's bytes to its signed URL, with the headers the signature covers.
func (u *Uploader) put(ctx context.Context, in apigen.UploadInstructions, data []byte) error {
	req, err := http.NewRequestWithContext(ctx, string(in.Method), in.URL, bytes.NewReader(data))
	if err != nil {
		return err
	}
	for k, v := range in.Headers {
		req.Header.Set(k, v)
	}
	resp, err := u.client().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("the object store answered %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// waitForChecks polls the claim until none of the packet's files is still waiting for its check.
func (u *Uploader) waitForChecks(ctx context.Context, id uuid.UUID, files []RenderedFile) (apigen.Claim, error) {
	every, limit := u.PollEvery, u.CheckTimeout
	if every <= 0 {
		every = 500 * time.Millisecond
	}
	if limit <= 0 {
		limit = 10 * time.Minute
	}
	deadline := time.Now().Add(limit)
	for {
		claim, err := u.claim(ctx, id)
		if err != nil {
			return apigen.Claim{}, err
		}
		waiting := 0
		for _, f := range filesOf(claim.Documents, files) {
			if f.Status == apigen.DocumentStatusUploaded || f.Status == apigen.DocumentStatusPendingUpload {
				waiting++
			}
		}
		if waiting == 0 {
			return claim, nil
		}
		if time.Now().After(deadline) {
			return claim, fmt.Errorf("%d file(s) still unchecked after %s: is the relay delivering and the worker running (go run ./cmd/dev app)?", waiting, limit)
		}
		u.say(UploadEvent{Step: "waiting", ClaimID: id, Detail: fmt.Sprintf("%d file(s) unchecked", waiting)})
		select {
		case <-ctx.Done():
			return claim, ctx.Err()
		case <-time.After(every):
		}
	}
}

// filesOf lists the packet's files as the claim holds them, in the packet's order. A file may have
// a rejected copy and a later one; the live copy, which isn't rejected, wins. With no packet, it
// lists every document.
func filesOf(docs []apigen.Document, files []RenderedFile) []UploadedFile {
	toFile := func(d apigen.Document) UploadedFile {
		f := UploadedFile{Name: d.FileName, DocumentID: d.ID, Status: d.Status}
		if d.RejectionReason != nil {
			f.Reason = string(*d.RejectionReason)
		}
		return f
	}
	if files == nil {
		out := make([]UploadedFile, len(docs))
		for i, d := range docs {
			out[i] = toFile(d)
		}
		return out
	}
	var out []UploadedFile
	for _, f := range files {
		sum := sha256.Sum256(f.Data)
		digest := hex.EncodeToString(sum[:])
		i := slices.IndexFunc(docs, func(d apigen.Document) bool { return d.Sha256 == digest && d.Status != apigen.DocumentStatusRejected })
		if i < 0 {
			i = slices.IndexFunc(docs, func(d apigen.Document) bool { return d.Sha256 == digest })
		}
		if i < 0 {
			out = append(out, UploadedFile{Name: f.Name, Status: apigen.DocumentStatusPendingUpload, Reason: "not registered"})
			continue
		}
		out = append(out, toFile(docs[i]))
	}
	return out
}

func (u *Uploader) claim(ctx context.Context, id uuid.UUID) (apigen.Claim, error) {
	var c apigen.Claim
	if err := u.call(ctx, http.MethodGet, "/v1/claims/"+id.String(), nil, nil, &c, http.StatusOK); err != nil {
		return apigen.Claim{}, fmt.Errorf("reading the claim: %w", err)
	}
	return c, nil
}

// call sends one request to the API and decodes a successful answer into out. A 429 is waited out
// as Retry-After says, a few times; any other status not in ok is an *APIError.
func (u *Uploader) call(ctx context.Context, method, path string, header http.Header, in, out any, ok ...int) error {
	target, err := url.JoinPath(u.BaseURL, path)
	if err != nil {
		return err
	}
	var body []byte
	if in != nil {
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	for attempt := 0; ; attempt++ {
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, target, reader)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+u.Token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range header {
			req.Header[k] = v
		}
		resp, err := u.client().Do(req)
		if err != nil {
			return err
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return readErr
		}
		switch {
		case slices.Contains(ok, resp.StatusCode):
			if out == nil {
				return nil
			}
			if err := json.Unmarshal(data, out); err != nil {
				return fmt.Errorf("decoding the %d answer: %w", resp.StatusCode, err)
			}
			return nil
		case resp.StatusCode == http.StatusTooManyRequests && attempt < 5:
			wait := time.Second
			if secs, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && secs > 0 {
				wait = time.Duration(secs) * time.Second
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		default:
			return problemError(resp.StatusCode, data)
		}
	}
}

// problemError turns an error answer into an *APIError, reading its problem body if it has one.
func problemError(status int, body []byte) error {
	var p apigen.Problem
	e := &APIError{Status: status}
	if err := json.Unmarshal(body, &p); err == nil {
		if p.Code != nil {
			e.Code = *p.Code
		}
		if p.Detail != nil {
			e.Detail = *p.Detail
		}
	}
	if e.Code == "" && e.Detail == "" {
		e.Detail = strings.TrimSpace(string(body[:min(len(body), 200)]))
	}
	return e
}

func (u *Uploader) client() *http.Client {
	if u.HTTP != nil {
		return u.HTTP
	}
	return http.DefaultClient
}

func (u *Uploader) say(e UploadEvent) {
	if u.Progress != nil {
		u.Progress(e)
	}
}

// FilesOfTypes returns the packet's files whose pages are all of the given types, in the packet's
// order: a whole file that shows only those documents. No types gives none.
func (p Packet) FilesOfTypes(types ...DocumentType) []RenderedFile {
	if len(types) == 0 {
		return nil
	}
	var out []RenderedFile
	for _, f := range p.Files {
		i := slices.IndexFunc(p.Truth.Files, func(t TruthFile) bool { return t.Name == f.Name })
		if i < 0 || len(p.Truth.Files[i].Pages) == 0 {
			continue
		}
		all := true
		for _, pg := range p.Truth.Files[i].Pages {
			if !slices.Contains(types, pg.Type) {
				all = false
				break
			}
		}
		if all {
			out = append(out, f)
		}
	}
	return out
}

// Resubmit answers a request for documents (ADR 0025): it sends the files to the claim, waits for
// their checks and submits the claim again. The claim must be awaiting_documents; an API that
// answers otherwise stops it with the problem. A file the worker rejects stops it before the
// submission.
func (u *Uploader) Resubmit(ctx context.Context, claimID uuid.UUID, files []RenderedFile) (UploadResult, error) {
	claim, err := u.claim(ctx, claimID)
	if err != nil {
		return UploadResult{}, err
	}
	res := UploadResult{ClaimID: claimID, Status: claim.Status}
	for _, f := range files {
		if err := u.send(ctx, claim, f); err != nil {
			return res, fmt.Errorf("sending %s: %w", f.Name, err)
		}
	}
	if claim, err = u.waitForChecks(ctx, claimID, files); err != nil {
		return res, err
	}
	res.Files = filesOf(claim.Documents, files)
	for _, f := range res.Files {
		if f.Status != apigen.DocumentStatusAccepted {
			return res, fmt.Errorf("not submitting: %s (%s %s)", f.Name, f.Status, f.Reason)
		}
		u.say(UploadEvent{Step: "checked", ClaimID: claimID, File: f.Name, Detail: string(f.Status)})
	}
	var submitted apigen.Claim
	if err := u.call(ctx, http.MethodPost, "/v1/claims/"+claimID.String()+"/submit", nil, nil, &submitted, http.StatusAccepted); err != nil {
		return res, fmt.Errorf("submitting the claim again: %w", err)
	}
	res.Status = submitted.Status
	u.say(UploadEvent{Step: "submitted", ClaimID: claimID, Detail: string(submitted.Status)})
	return res, nil
}
