package quality

import (
	"bytes"
	"crypto/sha256"
	"image"
	"image/jpeg"
	"os"
	"testing"

	"golang.org/x/image/draw"

	"github.com/adewale/olsen/pkg/models"
)

// BenchmarkThumbnailPipeline times one complete set of four JPEGs from a
// decoded source, as in the indexer. Decode and quality scoring are untimed.
func BenchmarkThumbnailPipeline(b *testing.B) {
	b.Run("JPEG", func(b *testing.B) {
		data, err := os.ReadFile("../../testdata/photos/test2.jpg")
		if err != nil {
			b.Fatal(err)
		}
		src, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			b.Fatal(err)
		}
		benchmarkThumbnails(b, src)
	})
	b.Run("JPEG6MP", func(b *testing.B) {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, makeStructuredImage(3072, 2048), &jpeg.Options{Quality: 90}); err != nil {
			b.Fatal(err)
		}
		src, err := jpeg.Decode(&buf)
		if err != nil {
			b.Fatal(err)
		}
		benchmarkThumbnails(b, src)
	})
	b.Run("RGBA", func(b *testing.B) {
		benchmarkThumbnails(b, makeStructuredImage(3200, 2400))
	})
	b.Run("Gray", func(b *testing.B) {
		src := image.NewGray(image.Rect(0, 0, 1440, 2160))
		for i := range src.Pix {
			x, y := i%src.Stride, i/src.Stride
			src.Pix[i] = uint8((x+y)/8 + 40*((x/9+y/13)%2))
		}
		benchmarkThumbnails(b, src)
	})
}

func benchmarkThumbnails(b *testing.B, src image.Image) {
	cfg := DefaultThumbnailConfig()
	ctx := b.Context()
	b.ReportAllocs()
	var thumbs map[models.ThumbnailSize][]byte
	for b.Loop() {
		var err error
		thumbs, _, err = GenerateThumbnailsWithDiag(ctx, src, ImageMetadata{}, cfg)
		if err != nil {
			b.Fatal(err)
		}
	}

	ssim, psnr, encodedBytes := scoreThumbnails(b, src, thumbs)
	b.ReportMetric(ssim, "SSIM")
	b.ReportMetric(psnr, "PSNR-dB")
	b.ReportMetric(float64(encodedBytes), "JPEG-B/op")
}

// Use the same independent reference on both revisions. Score decoded
// JPEGs so that chroma subsampling and compression count towards error.
func scoreThumbnails(t testing.TB, src image.Image, thumbs map[models.ThumbnailSize][]byte) (ssim, psnr float64, encodedBytes int) {
	t.Helper()
	for _, size := range []models.ThumbnailSize{models.ThumbnailTiny, models.ThumbnailSmall, models.ThumbnailMedium, models.ThumbnailLarge} {
		t.Logf("%s/%s JPEG SHA-256 %x", t.Name(), size, sha256.Sum256(thumbs[size]))
		delivered, err := jpeg.Decode(bytes.NewReader(thumbs[size]))
		if err != nil {
			t.Fatal(err)
		}
		ref := image.NewRGBA(delivered.Bounds())
		draw.CatmullRom.Scale(ref, ref.Bounds(), src, src.Bounds(), draw.Src, nil)
		s, err := ComputeSSIM(ref, delivered)
		if err != nil {
			t.Fatal(err)
		}
		p, err := ComputePSNR(ref, delivered)
		if err != nil {
			t.Fatal(err)
		}
		ssim += s
		psnr += p
		encodedBytes += len(thumbs[size])
	}
	return ssim / 4, psnr / 4, encodedBytes
}
