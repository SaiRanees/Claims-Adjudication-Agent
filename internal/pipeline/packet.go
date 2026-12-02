package pipeline

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// ErrNotAPart: the part named isn't one of the claim's, or isn't of the type the step reads.
var ErrNotAPart = errors.New("the claim has no such part of that type")

// loader reads what extraction needs from the stored rows and the object store: the claim, a
// file's pages with their text, and each page as a one-page PDF. Everything it reads is cached
// for the step's life, so a part of a file already read costs no second read.
type loader struct {
	store   *claims.Store
	objects Objects
	claimID uuid.UUID

	claim *claims.Claim
	docs  map[uuid.UUID]claims.Document
	rows  map[uuid.UUID][]claims.PageRow
	pdfs  map[uuid.UUID][][]byte
}

func newLoader(store *claims.Store, objects Objects, claimID uuid.UUID) *loader {
	return &loader{store: store, objects: objects, claimID: claimID,
		docs: map[uuid.UUID]claims.Document{}, rows: map[uuid.UUID][]claims.PageRow{}, pdfs: map[uuid.UUID][][]byte{}}
}

// admission is the claim's own admission date, which anchors a two-digit year in what a bill
// or a summary prints.
func (l *loader) admission(ctx context.Context) (rules.Date, error) {
	if l.claim == nil {
		c, err := l.store.Get(ctx, l.claimID)
		if err != nil {
			return rules.Date{}, err
		}
		l.claim = &c
	}
	return calendarDate(l.claim.AdmittedOn)
}

// calendarDate is a date column's day as the rules package's date.
func calendarDate(t time.Time) (rules.Date, error) {
	return rules.NewDate(t.Year(), t.Month(), t.Day())
}

// fileSHA is the SHA-256 that names a file in a request: the PDF's, which for a PDF upload is
// the upload's (ADR 0014).
// fileSHA is the SHA-256 a request names a file by (ADR 0014; week 5, session 3): a PDF upload's
// own, which is its pdf_sha256, and a photo's own, the upload's, never the SHA-256 of the PDF made
// from it, whose bytes depend on how that PDF is built. isPhoto says which, so the request counts
// the photo's conversion in its derivation.
func fileSHA(doc claims.Document) string {
	if isPhoto(doc) {
		return hex.EncodeToString(doc.SHA256)
	}
	return hex.EncodeToString(doc.PDFSHA256)
}

func isPhoto(doc claims.Document) bool { return doc.ContentType != "application/pdf" }

// document reads an accepted file of the claim.
func (l *loader) document(ctx context.Context, id uuid.UUID) (claims.Document, error) {
	if d, ok := l.docs[id]; ok {
		return d, nil
	}
	d, err := (&Pipeline{Store: l.store}).acceptedFile(ctx, l.claimID, id)
	if err != nil {
		return claims.Document{}, err
	}
	l.docs[id] = d
	return d, nil
}

// pageRows reads a file's stored pages.
func (l *loader) pageRows(ctx context.Context, id uuid.UUID) ([]claims.PageRow, error) {
	if r, ok := l.rows[id]; ok {
		return r, nil
	}
	r, err := l.store.Pages(ctx, l.claimID, id)
	if err != nil {
		return nil, err
	}
	if len(r) == 0 {
		return nil, fmt.Errorf("file %s: %w", id, ErrNotPrepared)
	}
	l.rows[id] = r
	return r, nil
}

// pagePDFs reads a file's PDF and splits it into one-page PDFs, the same way preparation did.
func (l *loader) pagePDFs(ctx context.Context, doc claims.Document) ([][]byte, error) {
	if p, ok := l.pdfs[doc.ID]; ok {
		return p, nil
	}
	rows, err := l.pageRows(ctx, doc.ID)
	if err != nil {
		return nil, err
	}
	data, err := readPDF(ctx, l.objects, doc)
	if err != nil {
		return nil, err
	}
	split, err := documents.SplitPages(ctx, data, documents.SplitDeadline)
	if err != nil {
		return nil, fmt.Errorf("splitting file %s: %w", doc.ID, err)
	}
	if len(split) != len(rows) {
		return nil, fmt.Errorf("file %s: split into %d pages, %d stored: %w", doc.ID, len(split), len(rows), ErrObjectChanged)
	}
	l.pdfs[doc.ID] = split
	return split, nil
}

// pages builds the prepared pages of a part, as documents.Prepare gave them to the eval: the
// text, spans and fingerprint stored for each page, and its one-page PDF.
func (l *loader) pages(ctx context.Context, doc claims.Document, first, last int) ([]documents.Page, error) {
	rows, err := l.pageRows(ctx, doc.ID)
	if err != nil {
		return nil, err
	}
	pdfs, err := l.pagePDFs(ctx, doc)
	if err != nil {
		return nil, err
	}
	if first < 1 || last < first || last > len(rows) {
		return nil, fmt.Errorf("file %s has %d pages, not %d to %d", doc.ID, len(rows), first, last)
	}
	var out []documents.Page
	for n := first; n <= last; n++ {
		row := rows[n-1]
		if row.PageNumber != n {
			return nil, fmt.Errorf("file %s: stored page %d is numbered %d", doc.ID, n, row.PageNumber)
		}
		var spans []documents.TextSpan
		if err := json.Unmarshal(row.Spans, &spans); err != nil {
			return nil, fmt.Errorf("file %s page %d: the stored spans: %w", doc.ID, n, err)
		}
		out = append(out, documents.Page{
			PageRead: documents.PageRead{Number: n, Text: row.Text, Spans: spans, HasTextLayer: row.HasTextLayer, Fingerprint: row.Fingerprint},
			PDF:      pdfs[n-1],
		})
	}
	return out, nil
}

// part finds one of the claim's parts, of one of the types.
func (l *loader) part(ctx context.Context, id uuid.UUID, types ...jobs.PageType) (claims.PartRow, error) {
	rows, err := l.store.Parts(ctx, l.claimID)
	if err != nil {
		return claims.PartRow{}, err
	}
	for _, r := range rows {
		if r.ID != id {
			continue
		}
		for _, t := range types {
			if jobs.PageType(r.Type) == t {
				return r, nil
			}
		}
	}
	return claims.PartRow{}, fmt.Errorf("part %s of claim %s: %w", id, l.claimID, ErrNotAPart)
}

// jobsPart is a stored part as the extraction functions name it: its file by the document's ID
// (ADR 0017: no request or hash covers it).
func jobsPart(r claims.PartRow) jobs.Part {
	p := jobs.Part{File: r.DocumentID.String(), Type: jobs.PageType(r.Type), FirstPage: r.FirstPage,
		LastPage: r.LastPage, DocumentNumber: r.DocumentNumber}
	for _, n := range r.Relabelled {
		p.Relabelled = append(p.Relabelled, int(n))
	}
	return p
}

// billInput builds the bill to extract from a stored part.
func (l *loader) billInput(ctx context.Context, r claims.PartRow) (jobs.BillInput, error) {
	adm, err := l.admission(ctx)
	if err != nil {
		return jobs.BillInput{}, err
	}
	doc, err := l.document(ctx, r.DocumentID)
	if err != nil {
		return jobs.BillInput{}, err
	}
	pages, err := l.pages(ctx, doc, r.FirstPage, r.LastPage)
	if err != nil {
		return jobs.BillInput{}, err
	}
	return jobs.BillInput{Part: jobsPart(r), FileSHA256: fileSHA(doc), Photo: isPhoto(doc), Pages: pages, Admission: adm}, nil
}

// factsInput builds the discharge summary to read from a stored part.
func (l *loader) factsInput(ctx context.Context, r claims.PartRow) (jobs.FactsInput, error) {
	adm, err := l.admission(ctx)
	if err != nil {
		return jobs.FactsInput{}, err
	}
	doc, err := l.document(ctx, r.DocumentID)
	if err != nil {
		return jobs.FactsInput{}, err
	}
	pages, err := l.pages(ctx, doc, r.FirstPage, r.LastPage)
	if err != nil {
		return jobs.FactsInput{}, err
	}
	return jobs.FactsInput{Part: jobsPart(r), FileSHA256: fileSHA(doc), Photo: isPhoto(doc), Pages: pages, Admission: adm}, nil
}
