package documents

import (
	"bytes"
	"errors"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents/fixtures"
)

// TestMergePages splits a file, merges ranges of its pages back and checks
// PDFium reads each range's pages in order with their own text.
func TestMergePages(t *testing.T) {
	p := testPDFium(t)
	data := fixtures.TextPDF(5)
	pages, err := Prepare(t.Context(), p, data)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct{ first, last int }{{1, 4}, {2, 3}, {5, 5}} {
		var pdfs [][]byte
		for _, pg := range pages[r.first-1 : r.last] {
			pdfs = append(pdfs, pg.PDF)
		}
		merged, err := MergePages(t.Context(), pdfs, MergeDeadline)
		if err != nil {
			t.Fatalf("pages %d to %d: %v", r.first, r.last, err)
		}
		texts, err := p.PageTexts(t.Context(), merged)
		if err != nil {
			t.Fatalf("pages %d to %d: %v", r.first, r.last, err)
		}
		if len(texts) != r.last-r.first+1 {
			t.Fatalf("pages %d to %d merged into %d pages", r.first, r.last, len(texts))
		}
		for i, text := range texts {
			if want := pages[r.first-1+i].Text; text != want {
				t.Errorf("pages %d to %d: page %d reads %q, want %q", r.first, r.last, i+1, text, want)
			}
		}
		if r.first == r.last && !bytes.Equal(merged, pages[r.first-1].PDF) {
			t.Error("a range of one page should be that page's PDF")
		}
	}
}

func TestMergePagesRejects(t *testing.T) {
	if _, err := MergePages(t.Context(), nil, MergeDeadline); err == nil {
		t.Error("merged no pages")
	}
	pdfs := [][]byte{fixtures.TextPDF(1), []byte("not a PDF")}
	if _, err := MergePages(t.Context(), pdfs, MergeDeadline); !errors.Is(err, ErrUnreadable) {
		t.Errorf("merging a broken page: %v, want ErrUnreadable", err)
	}
	pdfs = [][]byte{fixtures.TextPDF(1), fixtures.TextPDF(1)}
	if _, err := MergePages(t.Context(), pdfs, 0); !errors.Is(err, ErrUnreadable) {
		t.Errorf("merging past the deadline: %v, want ErrUnreadable", err)
	}
}
