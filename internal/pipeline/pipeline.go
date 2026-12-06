package pipeline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/agent"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// Objects is the part of the object store the steps use.
type Objects interface {
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Put(ctx context.Context, key, contentType string, body io.Reader, size int64) error
}

// Pipeline holds what the claims-queue steps need: the claim store, the object store, and
// PDFium's sandbox.
type Pipeline struct {
	Store   *claims.Store
	Objects Objects
	PDFium  *documents.PDFium
	// Config names each job's model, prompt and schema. The normalisation steps rebuild the
	// extraction requests from it to find their stored responses; it is zero for a Pipeline
	// that only prepares and groups.
	Config llm.Config
	// Log receives the operator's note when a claim fails. Nil means slog's default.
	Log *slog.Logger
	// AgentMode is AGENT_MODE: how a claim's lines are classified, single (the default) or loop.
	AgentMode string
	// AgentLimits bound a loop run; zero means agent.DefaultLimits. Tests shorten them.
	AgentLimits agent.LoopLimits
	// DocumentsWait is DOCUMENTS_WAIT: how long a claim asked for missing documents waits for them
	// (ADR 0025). Zero is an error when a claim needs asking, never a default.
	DocumentsWait time.Duration
}

// Errors the steps return for states a retry can't fix.
var (
	// ErrNotPrepared: a step needs a file's pages and the file has none stored.
	ErrNotPrepared = errors.New("the document has no stored pages")
	// ErrNotClassified: grouping needs every page's answer and one is missing.
	ErrNotClassified = errors.New("a page has no stored classification")
	// ErrObjectChanged: the stored PDF isn't the one the check accepted.
	ErrObjectChanged = errors.New("the stored PDF is not the one that was checked")
)

// BeginValidation moves a submitted claim to validating, with its audit event. A claim
// already validating is left as it is.
func (p *Pipeline) BeginValidation(ctx context.Context, claimID uuid.UUID) error {
	_, err := p.Store.MoveStatus(ctx, claimID, claims.StatusValidating, "")
	return err
}

// FailClaim moves a claim whose step ran out of retries to failed, with a reason code, and
// logs it for an operator. A claim already failed is left as it is.
func (p *Pipeline) FailClaim(ctx context.Context, claimID uuid.UUID, reason string) error {
	if _, err := p.Store.MoveStatus(ctx, claimID, claims.StatusFailed, reason); err != nil {
		return err
	}
	log := p.Log
	if log == nil {
		log = slog.Default()
	}
	log.ErrorContext(ctx, "a claim failed and needs an operator", "claimId", claimID.String(), "reason", reason)
	return nil
}

// AcceptedFiles returns the IDs of the claim's accepted files in claim order.
func (p *Pipeline) AcceptedFiles(ctx context.Context, claimID uuid.UUID) ([]uuid.UUID, error) {
	docs, err := p.Store.AcceptedDocuments(ctx, claimID)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, len(docs))
	for i, d := range docs {
		ids[i] = d.ID
	}
	return ids, nil
}

// PrepareFile splits an accepted file into pages, reads each with PDFium and commits
// document_pages, marking each page that repeats an earlier page of the claim. A file
// already prepared returns at once. Files must be prepared in claim order, because a repeat
// points at a page already stored.
func (p *Pipeline) PrepareFile(ctx context.Context, claimID, documentID uuid.UUID) error {
	doc, err := p.acceptedFile(ctx, claimID, documentID)
	if err != nil {
		return err
	}
	if have, err := p.Store.Pages(ctx, claimID, documentID); err != nil {
		return err
	} else if len(have) > 0 {
		return nil
	}
	data, err := readPDF(ctx, p.Objects, doc)
	if err != nil {
		return err
	}
	pages, err := documents.Prepare(ctx, p.PDFium, data)
	if err != nil {
		return fmt.Errorf("preparing file %s: %w", documentID, err)
	}
	earlier, err := p.Store.EarlierPageFingerprints(ctx, claimID, documentID)
	if err != nil {
		return err
	}
	fps := make([]documents.PageFingerprint, 0, len(earlier)+len(pages))
	for _, e := range earlier {
		fps = append(fps, documents.PageFingerprint{
			ID: documents.PageID{File: e.DocumentID.String(), Page: e.PageNumber}, Fingerprint: e.Fingerprint})
	}
	for _, pg := range pages {
		fps = append(fps, documents.PageFingerprint{
			ID: documents.PageID{File: documentID.String(), Page: pg.Number}, Fingerprint: pg.Fingerprint})
	}
	repeats, err := documents.Repeats(fps)
	if err != nil {
		return fmt.Errorf("finding the repeats in file %s: %w", documentID, err)
	}
	rows := make([]claims.PageRow, len(pages))
	for i, pg := range pages {
		spans := make([]documents.TextSpan, len(pg.Spans))
		for j, s := range pg.Spans {
			s.Text = cleanText(s.Text)
			spans[j] = s
		}
		raw, err := json.Marshal(spans)
		if err != nil {
			return fmt.Errorf("encoding file %s's page %d: %w", documentID, pg.Number, err)
		}
		row := claims.PageRow{
			PageNumber: pg.Number, Fingerprint: pg.Fingerprint, HasTextLayer: pg.HasTextLayer,
			Text: cleanText(pg.Text), Spans: raw,
		}
		if r := repeats[len(earlier)+i]; r != nil {
			id, err := uuid.Parse(r.File)
			if err != nil {
				return fmt.Errorf("a repeated page's file %q: %w", r.File, err)
			}
			page := r.Page
			row.RepeatsDocumentID, row.RepeatsPage = &id, &page
		}
		rows[i] = row
	}
	if _, err := p.Store.SavePages(ctx, claimID, documentID, rows); err != nil {
		return err
	}
	return nil
}

// GroupClaim splits every page of the claim into parts with the function the eval uses and
// commits document_parts. A claim already grouped returns at once. Every page needs its
// stored classification.
func (p *Pipeline) GroupClaim(ctx context.Context, claimID uuid.UUID) error {
	pages, err := p.classifiedPages(ctx, claimID)
	if err != nil {
		return err
	}
	parts, err := jobs.Group(pages)
	if err != nil {
		return fmt.Errorf("grouping claim %s: %w", claimID, err)
	}
	rows := make([]claims.PartRow, len(parts))
	for i, part := range parts {
		docID, err := uuid.Parse(part.File)
		if err != nil {
			return fmt.Errorf("a part's file %q: %w", part.File, err)
		}
		id, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("making a part ID: %w", err)
		}
		row := claims.PartRow{
			ID: id, DocumentID: docID, Type: string(part.Type), FirstPage: part.FirstPage, LastPage: part.LastPage,
			DocumentNumber: cappedNumber(part.DocumentNumber),
		}
		for _, r := range part.Relabelled {
			row.Relabelled = append(row.Relabelled, int32(r)) //nolint:gosec // a page of a file of at most 500 pages
		}
		rows[i] = row
	}
	_, err = p.Store.SaveParts(ctx, claimID, rows)
	return err
}

// classifiedPages reads every page of the claim's accepted files, in claim order, as the eval
// has it after classification: each page's stored answer (a failed one as type other) and the
// earlier page it repeats. Every page needs its stored classification.
func (p *Pipeline) classifiedPages(ctx context.Context, claimID uuid.UUID) ([]jobs.ClassifiedPage, error) {
	docs, err := p.Store.AcceptedDocuments(ctx, claimID)
	if err != nil {
		return nil, err
	}
	var pages []jobs.ClassifiedPage
	for _, doc := range docs {
		rows, err := p.Store.Pages(ctx, claimID, doc.ID)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			return nil, fmt.Errorf("file %s: %w", doc.ID, ErrNotPrepared)
		}
		answers, err := p.Store.Extractions(ctx, claimID, doc.ID, jobs.JobPageClassification)
		if err != nil {
			return nil, err
		}
		// The rows come by first page and then oldest first, so a later answer for a page
		// (a changed prompt or model) is the one that counts.
		byPage := map[int]claims.ExtractionRow{}
		for _, a := range answers {
			byPage[a.FirstPage] = a
		}
		for _, row := range rows {
			a, ok := byPage[row.PageNumber]
			if !ok {
				return nil, fmt.Errorf("file %s page %d: %w", doc.ID, row.PageNumber, ErrNotClassified)
			}
			c, err := classifiedFromStored(pageInput(doc, row), a)
			if err != nil {
				return nil, err
			}
			if row.RepeatsDocumentID != nil && row.RepeatsPage != nil {
				c.RepeatOf = &documents.PageID{File: row.RepeatsDocumentID.String(), Page: *row.RepeatsPage}
			}
			pages = append(pages, c)
		}
	}
	return pages, nil
}

// maxDocumentNumber is document_parts.document_number's length limit.
const maxDocumentNumber = 200

// cappedNumber is a part's document number as the table keeps it: not empty, and at most
// maxDocumentNumber characters.
func cappedNumber(n *string) *string {
	if n == nil {
		return nil
	}
	s := cleanText(*n)
	if utf8.RuneCountInString(s) > maxDocumentNumber {
		s = string([]rune(s)[:maxDocumentNumber])
	}
	if s == "" {
		return nil
	}
	return &s
}

// acceptedFile reads a file of the claim and requires it to be accepted.
func (p *Pipeline) acceptedFile(ctx context.Context, claimID, documentID uuid.UUID) (claims.Document, error) {
	doc, err := p.Store.DocumentForCheck(ctx, claimID, documentID)
	if err != nil {
		return claims.Document{}, err
	}
	if doc.Status != claims.DocumentAccepted || len(doc.PDFSHA256) != sha256.Size {
		return claims.Document{}, fmt.Errorf("file %s is %s: %w", documentID, doc.Status, claims.ErrNotAccepted)
	}
	return doc, nil
}

// readPDF reads the PDF the check accepted, and requires it to be the same bytes: the
// original for a PDF, the one-page-per-photo PDF for a photo.
func readPDF(ctx context.Context, objects Objects, doc claims.Document) ([]byte, error) {
	key := documents.OriginalKey(doc.ClaimID, doc.ID)
	if doc.ContentType != "application/pdf" {
		key = documents.PDFKey(doc.ClaimID, doc.ID)
	}
	body, err := objects.Open(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("opening file %s: %w", doc.ID, err)
	}
	defer func() { _ = body.Close() }()
	data, err := io.ReadAll(io.LimitReader(body, maxPDFBytes+1))
	if err != nil {
		return nil, fmt.Errorf("reading file %s: %w", doc.ID, err)
	}
	if sum := sha256.Sum256(data); len(data) > maxPDFBytes || !bytes.Equal(sum[:], doc.PDFSHA256) {
		return nil, fmt.Errorf("file %s: %w", doc.ID, ErrObjectChanged)
	}
	return data, nil
}

// pageInput is a stored page as the classification request names it: by its file's PDF
// SHA-256, never by a row ID (ADR 0017). The file is named by its ID, which no request or
// hash covers.
func pageInput(doc claims.Document, row claims.PageRow) jobs.PageInput {
	return jobs.PageInput{
		ID:         documents.PageID{File: doc.ID.String(), Page: row.PageNumber},
		FileSHA256: fileSHA(doc),
		Photo:      isPhoto(doc),
		Page: documents.Page{PageRead: documents.PageRead{
			Number: row.PageNumber, Text: row.Text, HasTextLayer: row.HasTextLayer, Fingerprint: row.Fingerprint,
		}},
	}
}

// classificationChecks is what a stored classification records about its answer: whether it
// decoded, and if not, a code. Never the output.
type classificationChecks struct {
	Decoded bool   `json:"decoded"`
	Reason  string `json:"reason,omitempty"`
}

// classifiedFromStored reads a stored answer the way the eval reads a fresh one: an answer
// that decoded gives the page's type and markers, one that didn't gives a page of type other.
func classifiedFromStored(in jobs.PageInput, a claims.ExtractionRow) (jobs.ClassifiedPage, error) {
	hash := hex.EncodeToString(a.RequestHash[:])
	var checks classificationChecks
	if err := json.Unmarshal(a.Checks, &checks); err != nil {
		return jobs.ClassifiedPage{}, fmt.Errorf("file %s page %d: the stored checks: %w", in.ID.File, in.ID.Page, err)
	}
	if !checks.Decoded {
		return jobs.FailedClassification(in, hash), nil
	}
	var out jobs.PageClassification
	if err := json.Unmarshal(a.Output, &out); err != nil {
		return jobs.ClassifiedPage{}, fmt.Errorf("file %s page %d: the stored answer: %w", in.ID.File, in.ID.Page, err)
	}
	return jobs.ClassifiedFrom(in, out, hash), nil
}

// cleanText makes text something Postgres stores: no NUL bytes, valid UTF-8, and at most
// the table's size limit.
func cleanText(s string) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "�")
	if len(s) > maxPageText {
		s = strings.ToValidUTF8(s[:maxPageText], "")
	}
	return s
}

// maxPDFBytes bounds what a step reads of a stored PDF: an upload is at most 25 MiB, and a
// photo's PDF is a little larger than the photo.
const maxPDFBytes = 100 << 20

// maxPageText is document_pages.text's size limit in bytes.
const maxPageText = 1 << 20
