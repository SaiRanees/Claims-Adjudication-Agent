package datagen

import (
	"bytes"
	"context"
	"image"
	"math"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
)

// TestSinCosQ16: the fixed-point series agrees with the standard library to a few parts in
// 65536, which is all a 2 degree turn needs, and gives the same bits everywhere.
func TestSinCosQ16(t *testing.T) {
	for _, milli := range []int64{0, 500, 1000, 2000, 5000, 10000, -2000} {
		sin, cos := sinCosQ16(milli)
		rad := float64(milli) / 1000 * math.Pi / 180
		wantSin, wantCos := math.Sin(rad)*65536, math.Cos(rad)*65536
		if math.Abs(float64(sin)-wantSin) > 3 || math.Abs(float64(cos)-wantCos) > 3 {
			t.Errorf("%d thousandths of a degree: sin %d cos %d, want about %.1f and %.1f", milli, sin, cos, wantSin, wantCos)
		}
	}
	if sin, cos := sinCosQ16(2000); sin != 2287 || cos != 65496 {
		t.Errorf("2 degrees: sin %d cos %d, want 2287 and 65496 (pinned: every platform gets these bits)", sin, cos)
	}
}

// TestPixelOperations: each operation on a small picture, with the numbers worked by hand.
func TestPixelOperations(t *testing.T) {
	t.Run("low contrast maps black to ink and white to paper", func(t *testing.T) {
		img := image.NewGray(image.Rect(0, 0, 3, 1))
		copy(img.Pix, []byte{0, 255, 128})
		// 90 + 128*110/255 = 90 + 55 = 145, the division truncating.
		if got, want := lowContrast(img, 90, 200).Pix, []byte{90, 200, 145}; !bytes.Equal(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})
	t.Run("a box blur averages along the rows and then down the columns", func(t *testing.T) {
		img := image.NewGray(image.Rect(0, 0, 3, 3))
		img.Pix[4] = 90 // one dark spot in the middle of a black sheet
		// Along: the middle row, with its edges repeated, is 90/3 = 30 at every pixel, the others
		// stay 0. Down: each column is 0, 30, 0, so each pixel is 30/3 = 10.
		want := bytes.Repeat([]byte{10}, 9)
		if got := boxBlur(img, 1).Pix; !bytes.Equal(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})
	t.Run("noise stays within its amplitude, is the same twice and never goes below black", func(t *testing.T) {
		img := image.NewGray(image.Rect(0, 0, 64, 64))
		for i := range img.Pix {
			img.Pix[i] = 128
		}
		a, b := addNoise(img, 7, 36), addNoise(img, 7, 36)
		if !bytes.Equal(a.Pix, b.Pix) {
			t.Fatal("the same seed gave different grain")
		}
		if bytes.Equal(a.Pix, addNoise(img, 8, 36).Pix) {
			t.Error("another seed gave the same grain")
		}
		moved := false
		for _, v := range a.Pix {
			if v < 128-36 || v > 128+36 {
				t.Fatalf("a pixel moved to %d, more than 36 from 128", v)
			}
			moved = moved || v != 128
		}
		if !moved {
			t.Error("the grain moved nothing")
		}
		for _, v := range addNoise(image.NewGray(image.Rect(0, 0, 8, 8)), 1, 36).Pix {
			if v > 36 {
				t.Fatalf("a black pixel went to %d", v)
			}
		}
	})
	t.Run("an identity matrix changes nothing", func(t *testing.T) {
		img := image.NewGray(image.Rect(0, 0, 4, 4))
		copy(img.Pix, []byte{0, 10, 20, 30, 40, 50, 60, 70, 80, 90, 100, 110, 120, 130, 140, 150})
		if got := affine(img, 1<<16, 0, 0, 1<<16); !bytes.Equal(got.Pix, img.Pix) {
			t.Errorf("identity gave %v, want %v", got.Pix, img.Pix)
		}
	})
	t.Run("a shear reads from beside the pixel, and outside the picture is paper", func(t *testing.T) {
		img := image.NewGray(image.Rect(0, 0, 4, 4))
		copy(img.Pix, []byte{0, 10, 20, 30, 40, 50, 60, 70, 80, 90, 100, 110, 120, 130, 140, 150})
		// The middle is row 2, so row y reads x + (y-2): row 0 two pixels to the left, row 3
		// one to the right.
		got := affine(img, 1<<16, 1<<16, 0, 1<<16).Pix
		if got[0] != 255 || got[1] != 255 || got[2] != 0 || got[12] != 130 {
			t.Errorf("sheared %v: want paper, paper, 0 on row 0 and 130 at the row 3's start", got)
		}
	})
}

// degradedExample renders the example packet and degrades it.
func degradedExample(t *testing.T, d Degradation, photo bool) (clean, degraded Packet) {
	t.Helper()
	clean, err := Render(exampleSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	degraded, err = Degrade(context.Background(), newTestPDFium(t), clean, "example", d, photo)
	if err != nil {
		t.Fatal(err)
	}
	return clean, degraded
}

// TestDegradeMakesScans: for every degradation, each file comes back under its own name with the
// page count it had and no text layer, the same bytes on a second run, and bytes the other
// degradations don't give. The truth is the clean packet's.
func TestDegradeMakesScans(t *testing.T) {
	pdfium := newTestPDFium(t)
	var rotated Packet
	seen := map[string]Degradation{}
	for _, d := range Degradations() {
		clean, deg := degradedExample(t, d, false)
		if len(deg.Files) != len(clean.Files) {
			t.Fatalf("%s: %d files, want %d", d, len(deg.Files), len(clean.Files))
		}
		if deg.Truth.Scenario != clean.Truth.Scenario || len(deg.Truth.Files) != len(clean.Truth.Files) {
			t.Errorf("%s: the truth changed", d)
		}
		for i, f := range deg.Files {
			if f.Name != clean.Files[i].Name || f.Photo {
				t.Errorf("%s: file %d is %q (photo %v), want %q", d, i, f.Name, f.Photo, clean.Files[i].Name)
			}
			cleanTexts, err := pdfium.PageTexts(context.Background(), clean.Files[i].Data)
			if err != nil {
				t.Fatal(err)
			}
			texts, err := pdfium.PageTexts(context.Background(), f.Data)
			if err != nil {
				t.Fatalf("%s: %s: %v", d, f.Name, err)
			}
			if len(texts) != len(cleanTexts) {
				t.Errorf("%s: %s has %d pages, want %d", d, f.Name, len(texts), len(cleanTexts))
			}
			for p, text := range texts {
				if documents.HasTextLayer(text) {
					t.Errorf("%s: %s page %d still has a text layer: %q", d, f.Name, p+1, text)
				}
			}
		}
		digest := sum(deg.Files[0].Data)
		if other, dup := seen[digest]; dup {
			t.Errorf("%s and %s give the same bytes", d, other)
		}
		seen[digest] = d
		if d == DegradeRotate {
			rotated = deg
		}
	}
	_, again := degradedExample(t, DegradeRotate, false)
	for i := range rotated.Files {
		if !bytes.Equal(rotated.Files[i].Data, again.Files[i].Data) {
			t.Errorf("rotate gave different bytes for %s the second time", rotated.Files[i].Name)
		}
	}
}

// TestDegradePhotos: a file of one page can be a JPEG that the photo path accepts; a file of
// several pages stays an image-only PDF, since a photo is a single picture.
func TestDegradePhotos(t *testing.T) {
	clean, deg := degradedExample(t, DegradeBlur, true)
	pdfium := newTestPDFium(t)
	var photos int
	for i, f := range deg.Files {
		pages, err := pdfium.PageCount(context.Background(), clean.Files[i].Data, 50)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case pages == 1 && !f.Photo:
			t.Errorf("%s has one page and isn't a photo", f.Name)
		case pages > 1 && f.Photo:
			t.Errorf("%s has %d pages and is a photo", f.Name, pages)
		case f.Photo:
			photos++
			if _, _, _, err := documents.ImageHeader(f.Data); err != nil {
				t.Errorf("%s: the photo path refuses it: %v", f.Name, err)
			}
			if !bytes.HasPrefix(f.Data, []byte{0xff, 0xd8}) {
				t.Errorf("%s isn't a JPEG", f.Name)
			}
		}
	}
	t.Logf("%d of %d files are photos", photos, len(deg.Files))
}
