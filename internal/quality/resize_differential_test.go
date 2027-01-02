package quality

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"testing"

	"github.com/schankst/resize"
	xdraw "golang.org/x/image/draw"

	"github.com/adewale/olsen/pkg/models"
)

// makeStructuredImage produces an image with edges, texture, and gradients so
// SSIM comparisons are meaningful (flat images score ~1.0 trivially).
func makeStructuredImage(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			// Gradient base
			r := uint8(x * 255 / w)
			g := uint8(y * 255 / h)
			// Checkerboard texture for high-frequency content
			b := uint8(40)
			if (x/8+y/8)%2 == 0 {
				b = 215
			}
			// A few hard diagonal edges
			if (x+y)%97 < 3 {
				r, g, b = 255, 255, 255
			}
			img.Set(x, y, color.RGBA{r, g, b, 255})
		}
	}
	return img
}

func resizeWithXDraw(src image.Image, w, h int) image.Image {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Over, nil)
	return dst
}

func meanAbsLumaDiff(a, b image.Image) float64 {
	bounds := a.Bounds()
	var total float64
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			la := rgbaToGray(a.At(x, y))
			lb := rgbaToGray(b.At(x, y))
			d := la - lb
			if d < 0 {
				d = -d
			}
			total += d
		}
	}
	return total / float64(bounds.Dx()*bounds.Dy())
}

// Compare the production Lanczos3 implementation with an independent
// Catmull-Rom reference across several downsampling ratios.
func TestResizeLibrariesAgree(t *testing.T) {
	t.Parallel()

	src := makeStructuredImage(1024, 768)

	cases := []struct{ w, h int }{
		{512, 384},
		{256, 192},
		{64, 48},
	}

	for _, tc := range cases {
		actual, err := ResizeLongEdge(src, uint(tc.w), resize.Lanczos3)
		if err != nil {
			t.Fatal(err)
		}
		reference := resizeWithXDraw(src, tc.w, tc.h)

		if actual.Bounds().Dx() != reference.Bounds().Dx() || actual.Bounds().Dy() != reference.Bounds().Dy() {
			t.Fatalf("%dx%d: dimension mismatch: Lanczos3=%v CatmullRom=%v", tc.w, tc.h, actual.Bounds(), reference.Bounds())
		}

		ssim, err := ComputeSSIM(actual, reference)
		if err != nil {
			t.Fatalf("%dx%d: ComputeSSIM failed: %v", tc.w, tc.h, err)
		}
		lumaDiff := meanAbsLumaDiff(actual, reference)
		t.Logf("%dx%d: SSIM=%.4f meanLumaDiff=%.2f", tc.w, tc.h, ssim, lumaDiff)

		// Lanczos3 and CatmullRom are different kernels, so pixel-perfect
		// agreement is not expected; structural similarity must stay high
		// and average luminance must stay close.
		if ssim < 0.90 {
			t.Errorf("%dx%d: SSIM %.4f below 0.90 — resamplers have drifted apart", tc.w, tc.h, ssim)
		}
		if lumaDiff > 5.0 {
			t.Errorf("%dx%d: mean |luma| diff %.2f above 5.0 — resamplers have drifted apart", tc.w, tc.h, lumaDiff)
		}
	}
}

// The archived resizer rounded the short edge to zero on these inputs,
// producing JPEGs that the decoder could not open.
func TestNarrowThumbnailJPEGs(t *testing.T) {
	for _, bounds := range []image.Rectangle{image.Rect(0, 0, 2048, 2), image.Rect(0, 0, 2, 2048)} {
		src := image.NewGray(bounds)
		cfg := DefaultThumbnailConfig()
		thumbs, _, err := GenerateThumbnailsWithDiag(t.Context(), src, ImageMetadata{}, cfg)
		if err != nil {
			t.Fatal(err)
		}
		for size, edge := range map[models.ThumbnailSize]int{
			models.ThumbnailTiny: 64, models.ThumbnailSmall: 256,
			models.ThumbnailMedium: 512, models.ThumbnailLarge: 1024,
		} {
			img, err := jpeg.Decode(bytes.NewReader(thumbs[size]))
			if err != nil {
				t.Fatalf("%v, size %s: %v", bounds, size, err)
			}
			want := image.Pt(edge, 1)
			if bounds.Dy() > bounds.Dx() {
				want = image.Pt(1, edge)
			}
			if got := img.Bounds().Size(); got != want {
				t.Errorf("%v, size %s: got %v, want %v", bounds, size, got, want)
			}
		}
	}
}

func TestResizeRejectsInvalidInput(t *testing.T) {
	for _, src := range []image.Image{nil, image.NewGray(image.Rectangle{})} {
		if _, _, err := GenerateThumbnailsWithDiag(t.Context(), src, ImageMetadata{}, DefaultThumbnailConfig()); err == nil {
			t.Errorf("accepted empty source %T", src)
		}
	}
	src := image.NewGray(image.Rect(0, 0, 10, 5))
	for _, edge := range []uint{0, resize.MaxDimension + 1} {
		if _, err := ResizeLongEdge(src, edge, resize.Lanczos3); err == nil {
			t.Errorf("accepted invalid target size %d", edge)
		}
	}
}

func TestResizeFilterDiagnostics(t *testing.T) {
	cfg := DefaultThumbnailConfig()
	cfg.Filter, cfg.QASample = resize.Bilinear, 1
	src := makeStructuredImage(800, 480)
	_, diag, err := GenerateThumbnailsWithDiag(t.Context(), src, ImageMetadata{}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := diag.Pipeline.Resize.Filter; got != "Bilinear" {
		t.Errorf("resize filter = %q, want Bilinear", got)
	}
	if diag.Sample == nil {
		t.Fatal("missing QA reference")
	}
	ref, err := ResizeLongEdge(src, 512, resize.Lanczos3)
	if err != nil {
		t.Fatal(err)
	}
	if diff := meanAbsLumaDiff(ref, diag.Sample.Resized); diff != 0 {
		t.Errorf("QA reference drifted from Lanczos3 by %g luma", diff)
	}
}

// Check the full pipeline, including YCbCr sampling and JPEG encoding. The
// fixture averaged 0.9169 SSIM and 35.65 dB at 70ab2d8. Leave a little room
// for encoder changes across Go versions without pinning the compressed bytes.
func TestJPEGThumbnailQuality(t *testing.T) {
	data, err := os.ReadFile("../../testdata/photos/test2.jpg")
	if err != nil {
		t.Fatal(err)
	}
	src, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	thumbs, _, err := GenerateThumbnailsWithDiag(t.Context(), src, ImageMetadata{}, DefaultThumbnailConfig())
	if err != nil {
		t.Fatal(err)
	}
	for size, dimensions := range map[models.ThumbnailSize]image.Point{
		models.ThumbnailTiny: {X: 64, Y: 43}, models.ThumbnailSmall: {X: 256, Y: 171},
		models.ThumbnailMedium: {X: 512, Y: 342}, models.ThumbnailLarge: {X: 1024, Y: 683},
	} {
		got, err := jpeg.DecodeConfig(bytes.NewReader(thumbs[size]))
		if err != nil {
			t.Fatalf("size %s: %v", size, err)
		}
		if point := image.Pt(got.Width, got.Height); point != dimensions {
			t.Fatalf("size %s: got %v, want %v", size, point, dimensions)
		}
	}
	ssim, psnr, _ := scoreThumbnails(t, src, thumbs)
	if !(ssim >= 0.91 && psnr >= 35.3) {
		t.Errorf("mean SSIM %.4f, PSNR %.2f dB", ssim, psnr)
	}
}
