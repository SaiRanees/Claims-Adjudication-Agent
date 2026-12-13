package documents

import (
	"context"
	"fmt"
	"image"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/requests"
)

// RenderGray renders every page of data in grayscale, each at the largest size that fits within
// maxWidth by maxHeight pixels and keeps the page's shape, as a page's fingerprint is rendered
// (a larger bound gives a sharper picture). It opens data as ReadPages does, and a file PDFium
// can't read gives ErrUnreadable.
//
// The images are copies: nothing in them points into the PDFium module. The generator's
// degraded scans (internal/datagen) are drawn from them.
func (p *PDFium) RenderGray(ctx context.Context, data []byte, maxWidth, maxHeight int) ([]*image.Gray, error) {
	if maxWidth < 1 || maxHeight < 1 {
		return nil, fmt.Errorf("documents: render bound %d by %d", maxWidth, maxHeight)
	}
	var pages []*image.Gray
	err := p.with(ctx, func(inst pdfium.Pdfium) error {
		doc, err := open(inst, data)
		if err != nil {
			return err
		}
		defer closeDocument(inst, doc)
		count, err := inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc})
		if err != nil {
			return fmt.Errorf("%w: page count: %w", ErrUnreadable, err)
		}
		if count.PageCount < 1 {
			return fmt.Errorf("%w: no pages", ErrUnreadable)
		}
		for i := range count.PageCount {
			page := requests.Page{ByIndex: &requests.PageByIndex{Document: doc, Index: i}}
			img, err := renderGray(inst, page, maxWidth, maxHeight)
			if err != nil {
				return fmt.Errorf("%w: page %d: %w", ErrUnreadable, i+1, err)
			}
			pages = append(pages, img)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return pages, nil
}

// renderGray renders one page and copies its pixels out of the module.
func renderGray(inst pdfium.Pdfium, page requests.Page, maxWidth, maxHeight int) (*image.Gray, error) {
	r, err := inst.RenderPageInPixels(&requests.RenderPageInPixels{
		Page: page, Width: maxWidth, Height: maxHeight, ImageFormat: requests.RenderImageFormatGrayscale,
	})
	if err != nil {
		return nil, fmt.Errorf("render: %w", err)
	}
	// In WebAssembly mode the pixels live in the module until Cleanup.
	defer r.Cleanup()
	src, ok := r.Result.RenderedImage.(*image.Gray)
	if !ok {
		return nil, fmt.Errorf("render: got %T, want a grayscale image", r.Result.RenderedImage)
	}
	b := src.Bounds()
	dst := image.NewGray(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := range b.Dy() {
		from := src.PixOffset(b.Min.X, b.Min.Y+y)
		copy(dst.Pix[y*dst.Stride:y*dst.Stride+b.Dx()], src.Pix[from:from+b.Dx()])
	}
	return dst, nil
}
