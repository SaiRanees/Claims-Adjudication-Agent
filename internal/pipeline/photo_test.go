package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents/fixtures"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// pageRequest is the classification request a stored page of doc makes, and its hash.
func pageRequest(t *testing.T, cfg llm.Config, doc claims.Document, pdf []byte) (llm.Request, string) {
	t.Helper()
	in := pageInput(doc, claims.PageRow{PageNumber: 1, Text: "", Fingerprint: "f"})
	in.Page.PDF = pdf
	req, err := jobs.ClassificationRequest(cfg, in, 0)
	if err != nil {
		t.Fatal(err)
	}
	h, err := llm.RequestHash(req)
	if err != nil {
		t.Fatal(err)
	}
	return req, h
}

// TestAPhotoIsNamedByItsUpload: a photo prepared twice, its PDF built each time with different
// bytes, names its page the same way both times: by the upload's SHA-256 and a derivation that
// counts the photo's conversion. Named by the PDF's SHA-256, as before session 3, the two would
// differ. A PDF upload's page is still named by its pdf_sha256 and the page derivation alone,
// so no recorded request moves.
func TestAPhotoIsNamedByItsUpload(t *testing.T) {
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	jpg := fixtures.JPEG(t, 40, 30, 1)
	pdf, err := documents.PhotoToPDF(context.Background(), jpg, 0, documents.PhotoDeadline)
	if err != nil {
		t.Fatal(err)
	}
	upload := sha256.Sum256(jpg)
	first, second := sha256.Sum256(pdf), sha256.Sum256(append([]byte{}, append(pdf, '\n')...))
	docs := []claims.Document{
		{ContentType: "image/jpeg", SHA256: upload[:], PDFSHA256: first[:]},
		{ContentType: "image/jpeg", SHA256: upload[:], PDFSHA256: second[:]},
	}
	var hashes []string
	for _, d := range docs {
		req, h := pageRequest(t, cfg, d, pdf)
		o := req.Parts[0].Origin
		if o.FileSHA256 != hex.EncodeToString(upload[:]) || o.Derivation != documents.PhotoDerived(documents.PageDerivation) {
			t.Errorf("a photo's page is named %s derivation %d, want the upload's SHA-256 and derivation %d",
				o.FileSHA256, o.Derivation, documents.PhotoDerived(documents.PageDerivation))
		}
		hashes = append(hashes, h)
	}
	if hashes[0] != hashes[1] {
		t.Errorf("the same photo prepared twice made two requests: %s and %s", hashes[0], hashes[1])
	}

	// A PDF upload: named by its own SHA-256, which is its pdf_sha256, at the page derivation.
	p := fixtures.TextPDF(1)
	sum := sha256.Sum256(p)
	req, _ := pageRequest(t, cfg, claims.Document{ContentType: "application/pdf", SHA256: sum[:], PDFSHA256: sum[:]}, p)
	if o := req.Parts[0].Origin; o.FileSHA256 != hex.EncodeToString(sum[:]) || o.Derivation != documents.PageDerivation {
		t.Errorf("a PDF's page is named %s derivation %d, want its SHA-256 at derivation %d", o.FileSHA256, o.Derivation, documents.PageDerivation)
	}
	if documents.PhotoDerived(documents.PageDerivation) == documents.PageDerivation ||
		documents.PhotoDerived(documents.RangeDerivation) == documents.RangeDerivation {
		t.Error("a photo's derivation can't be told from a PDF's")
	}
}
