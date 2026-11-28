package documents

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/api"
)

// RangeDerivation is the derivation version of a page range sent for
// line-item extraction: the range's one-page PDFs, as Prepare split them,
// merged in order by pdfcpu (ADR 0014). A request names the range by its
// file's SHA-256, its page numbers and this version, never by the merged
// bytes. Bump it by hand when the way a range is made changes, and
// re-record.
const RangeDerivation = 1

// MergeDeadline bounds pdfcpu's merging one range.
const MergeDeadline = 30 * time.Second

// MergePages merges one-page PDFs, in order, into one PDF with pdfcpu,
// under deadline. One page is returned as it is. The pages must come from
// Prepare, so PDFium has already accepted their file (ADR 0013). A
// failure, or a panic pdfcpu doesn't recover itself, is ErrUnreadable.
func MergePages(ctx context.Context, pages [][]byte, deadline time.Duration) ([]byte, error) {
	switch len(pages) {
	case 0:
		return nil, errors.New("documents: no pages to merge")
	case 1:
		return pages[0], nil
	}
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	type result struct {
		pdf []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		defer func() {
			if p := recover(); p != nil {
				r = result{err: fmt.Errorf("%w: pdfcpu panic: %v", ErrUnreadable, p)}
			}
			done <- r
		}()
		r.pdf, r.err = merge(ctx, pages)
	}()
	select {
	case r := <-done:
		return r.pdf, r.err
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: pdfcpu: %w", ErrUnreadable, ctx.Err())
	}
}

func merge(ctx context.Context, pages [][]byte) ([]byte, error) {
	in := make([]io.ReadSeeker, len(pages))
	for i, p := range pages {
		in[i] = bytes.NewReader(p)
	}
	var out bytes.Buffer
	if err := api.MergeRaw(ctx, in, &out, false, pdfcpuConfig()); err != nil {
		return nil, fmt.Errorf("%w: pdfcpu merge: %w", ErrUnreadable, err)
	}
	return out.Bytes(), nil
}
