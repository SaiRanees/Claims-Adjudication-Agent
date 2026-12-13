package datagen

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/jpeg"
	"strings"

	"github.com/signintech/gopdf"
)

// Degraded scans (week 8, session 3; ADR 0028): a packet's every page turned into a picture of
// the page with one thing wrong with it, as a bad scan or a phone photo would have. The facts,
// the truth and the words on the pages are the scenario's own: nothing changes but how well the
// page can be read, and that it has no text layer.
//
// Everything here is integer arithmetic. A float can round differently on another platform, and
// the same scenario has to give the same bytes on Linux and Windows, so each degradation is a
// small integer algorithm, and the sine and cosine come from a fixed-point series. The settings
// are fixed below before any model has seen a degraded page, and are not tuned on a result.

// Degradation names one thing wrong with a scan.
type Degradation string

// The degradations.
const (
	DegradeRotate      Degradation = "rotate"       // the page lies a little turned
	DegradeSkew        Degradation = "skew"         // the page is sheared, as a sheet fed in crooked is
	DegradeBlur        Degradation = "blur"         // out of focus
	DegradeNoise       Degradation = "noise"        // grain
	DegradeLowContrast Degradation = "low-contrast" // faded ink on grey paper
)

// Degradations lists them, in the order the set's rule assigns them.
func Degradations() []Degradation {
	return []Degradation{DegradeRotate, DegradeSkew, DegradeBlur, DegradeNoise, DegradeLowContrast}
}

// The settings. A page is drawn at 1240 by 1754 pixels, A4 at 150 dots an inch.
const (
	degradeWidth  = 1240
	degradeHeight = 1754
	// rotateMilliDegrees turns the page by 2 degrees.
	rotateMilliDegrees = 2000
	// skewDenominator shifts a row by one pixel for every 28 pixels it lies from the page's
	// middle: about 31 pixels at the top and bottom edges.
	skewDenominator = 28
	// blurRadius is each pass's reach, in pixels, and a page is blurred by two passes.
	blurRadius = 1
	// noiseAmplitude is the most a pixel moves, from 0 to 255.
	noiseAmplitude uint64 = 36
	// The ink becomes this dark and the paper this light, on a scale where 0 is black.
	contrastInk, contrastPaper = 90, 200
	// photoQuality is a photo's JPEG quality.
	photoQuality = 75
)

// PageRenderer draws each page of a PDF in grayscale, none larger than the bound. documents.PDFium
// is one. It is an interface so that the generator needs no PDF reader of its own.
type PageRenderer interface {
	RenderGray(ctx context.Context, data []byte, maxWidth, maxHeight int) ([]*image.Gray, error)
}

// Degrade returns p with every file's pages replaced by pictures of them, damaged as d says: each
// file becomes an image-only PDF of its pages, or, when photo is set and the file is one page, a
// JPEG, as a phone would take of a sheet of paper. The names, the order and the truth are p's.
// id seeds the grain, so the same packet and degradation always give the same bytes.
func Degrade(ctx context.Context, rd PageRenderer, p Packet, id string, d Degradation, photo bool) (Packet, error) {
	if !validDegradation(d) {
		return Packet{}, fmt.Errorf("datagen: no degradation %q", d)
	}
	out := Packet{Truth: p.Truth, Planted: p.Planted}
	for _, f := range p.Files {
		pages, err := rd.RenderGray(ctx, f.Data, degradeWidth, degradeHeight)
		if err != nil {
			return Packet{}, fmt.Errorf("datagen: draw %s: %w", f.Name, err)
		}
		for i, pg := range pages {
			pages[i] = degradePage(pg, d, seedFor(id, f.Name, i+1))
		}
		file := RenderedFile{Name: f.Name}
		if photo && len(pages) == 1 {
			var b bytes.Buffer
			if err := jpeg.Encode(&b, pages[0], &jpeg.Options{Quality: photoQuality}); err != nil {
				return Packet{}, fmt.Errorf("datagen: photo of %s: %w", f.Name, err)
			}
			file.Data, file.Photo = b.Bytes(), true
		} else if file.Data, err = imagePDF(pages); err != nil {
			return Packet{}, fmt.Errorf("datagen: scan of %s: %w", f.Name, err)
		}
		out.Files = append(out.Files, file)
	}
	return out, nil
}

func validDegradation(d Degradation) bool {
	for _, v := range Degradations() {
		if v == d {
			return true
		}
	}
	return false
}

// seedFor is the grain's seed: FNV-1a over the packet, the file and the page.
func seedFor(id, file string, page int) uint64 {
	h := fnv.New64a()
	_, _ = fmt.Fprintf(h, "%s\x00%s\x00%d", id, file, page)
	return h.Sum64()
}

func degradePage(img *image.Gray, d Degradation, seed uint64) *image.Gray {
	switch d {
	case DegradeRotate:
		sin, cos := sinCosQ16(rotateMilliDegrees)
		return affine(img, cos, sin, -sin, cos)
	case DegradeSkew:
		return affine(img, 1<<16, (1<<16)/skewDenominator, 0, 1<<16)
	case DegradeBlur:
		return boxBlur(boxBlur(img, blurRadius), blurRadius)
	case DegradeNoise:
		return addNoise(img, seed, noiseAmplitude)
	case DegradeLowContrast:
		return lowContrast(img, contrastInk, contrastPaper)
	}
	return img
}

// imagePDF writes one A4 page for each picture, the picture filling it. Like newPDF it has
// nothing that varies between runs: no protection, no creation date and uncompressed content
// streams. The pictures themselves are PNG-compressed by gopdf, so the pinned hashes of the
// degraded packets guard compress/flate as the clean ones do.
func imagePDF(pages []*image.Gray) ([]byte, error) {
	if len(pages) == 0 {
		return nil, errors.New("no pages")
	}
	pdf := &gopdf.GoPdf{}
	pdf.Start(gopdf.Config{Unit: gopdf.UnitPT, PageSize: *gopdf.PageSizeA4})
	pdf.SetNoCompression()
	for _, pg := range pages {
		pdf.AddPage()
		if err := pdf.ImageFrom(pg, 0, 0, &gopdf.Rect{W: gopdf.PageSizeA4.W, H: gopdf.PageSizeA4.H}); err != nil {
			return nil, err
		}
	}
	return pdf.GetBytesPdfReturnErr()
}

// sinCosQ16 returns the sine and cosine of an angle given in thousandths of a degree, as Q16
// fixed-point numbers (65536 is 1). They come from the series to the seventh power, in Q30, so
// they are exact to a few parts in 65536 for an angle up to about 10 degrees and are the same on
// every platform.
func sinCosQ16(milliDegrees int64) (sin, cos int64) {
	const piQ30 = 3373259426 // pi * 2^30, rounded
	x := milliDegrees * piQ30 / 180000
	x2 := x * x >> 30
	sin, term := x, x
	for _, k := range []int64{2 * 3, 4 * 5, 6 * 7} {
		term = -(term * x2 >> 30) / k
		sin += term
	}
	cos, term = 1<<30, 1<<30
	for _, k := range []int64{1 * 2, 3 * 4, 5 * 6} {
		term = -(term * x2 >> 30) / k
		cos += term
	}
	return sin >> 14, cos >> 14
}

// affine resamples img so that the output pixel (x, y) is the value at
// (cx + a(x-cx) + b(y-cy), cy + c(x-cx) + d(y-cy)), where (cx, cy) is the picture's middle and
// the matrix is in Q16, by bilinear interpolation. What falls outside the picture is paper.
func affine(img *image.Gray, a, b, c, d int64) *image.Gray {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	out := image.NewGray(image.Rect(0, 0, w, h))
	cx, cy := int64(w)<<15, int64(h)<<15
	for y := range h {
		dy := int64(y)<<16 - cy
		for x := range w {
			dx := int64(x)<<16 - cx
			sx := cx + (a*dx+b*dy)>>16
			sy := cy + (c*dx+d*dy)>>16
			out.Pix[y*out.Stride+x] = bilinear(img, sx, sy)
		}
	}
	return out
}

// bilinear reads img at a point in Q16 coordinates, with a weight of 0 to 255 for each side.
func bilinear(img *image.Gray, sx, sy int64) uint8 {
	x0, y0 := int(sx>>16), int(sy>>16)
	wx, wy := int((sx-int64(x0)<<16)>>8), int((sy-int64(y0)<<16)>>8)
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	at := func(x, y int) int {
		if x < 0 || y < 0 || x >= w || y >= h {
			return 255
		}
		return int(img.Pix[y*img.Stride+x])
	}
	v := at(x0, y0)*(256-wx)*(256-wy) + at(x0+1, y0)*wx*(256-wy) +
		at(x0, y0+1)*(256-wx)*wy + at(x0+1, y0+1)*wx*wy
	return grayByte[(v+1<<15)>>16]
}

// boxBlur averages each pixel with its neighbours within radius, along the rows and then down
// the columns, repeating the edge.
func boxBlur(img *image.Gray, radius int) *image.Gray {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	n := 2*radius + 1
	pass := func(src *image.Gray, alongRow bool) *image.Gray {
		dst := image.NewGray(src.Bounds())
		for y := range h {
			for x := range w {
				sum := 0
				for k := -radius; k <= radius; k++ {
					xx, yy := x, y
					if alongRow {
						xx = min(max(x+k, 0), w-1)
					} else {
						yy = min(max(y+k, 0), h-1)
					}
					sum += int(src.Pix[yy*src.Stride+xx])
				}
				dst.Pix[y*dst.Stride+x] = grayByte[(sum+n/2)/n]
			}
		}
		return dst
	}
	return pass(pass(img, true), false)
}

// addNoise moves each pixel by a random amount in -amplitude to amplitude, the mean of two draws
// so that small moves are likelier, from splitmix64 seeded with seed. The sums stay unsigned: a
// draw is 0 to 2*amplitude, and amplitude comes off the mean afterwards.
func addNoise(img *image.Gray, seed uint64, amplitude uint64) *image.Gray {
	out := image.NewGray(img.Bounds())
	state := seed
	span := 2*amplitude + 1
	for i, v := range img.Pix {
		state += 0x9e3779b97f4a7c15
		z := state
		z = (z ^ z>>30) * 0xbf58476d1ce4e5b9
		z = (z ^ z>>27) * 0x94d049bb133111eb
		z ^= z >> 31
		moved := uint64(v) + (z&0xffff%span+z>>16&0xffff%span)/2
		if moved < amplitude {
			moved = amplitude // a dark pixel can't go below black
		}
		out.Pix[i] = grayByte[min(moved-amplitude, 255)]
	}
	return out
}

// lowContrast maps black to ink and white to paper, linearly.
func lowContrast(img *image.Gray, ink, paper int) *image.Gray {
	out := image.NewGray(img.Bounds())
	for i, v := range img.Pix {
		out.Pix[i] = grayByte[min(max(ink+int(v)*(paper-ink)/255, 0), 255)]
	}
	return out
}

// grayByte[i] is the byte i. Pixels are looked up in it rather than converted from an int, so
// that no conversion in this file can overflow: every index is clamped or a mean of bytes.
var grayByte = func() []byte {
	var hexed strings.Builder
	for i := range 256 {
		_, _ = fmt.Fprintf(&hexed, "%02x", i)
	}
	b, err := hex.DecodeString(hexed.String())
	if err != nil || len(b) != 256 {
		panic("datagen: the byte table is wrong")
	}
	return b
}()
