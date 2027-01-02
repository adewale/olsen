package indexer

import (
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"testing"
)

// Hashes already stored in catalogs must stay comparable to newly indexed
// copies of the same pixels. Expected values were captured on 70ab2d8.
func TestPerceptualHashCatalogCompatibility(t *testing.T) {
	f, err := os.Open("../../testdata/photos/test1.jpg")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	photo, err := jpeg.Decode(f)
	if err != nil {
		t.Fatal(err)
	}

	// Cover the 4:2:0 layout of decoded JPEG thumbnails and other color models
	// with both upscaling and downscaling.
	jpegThumb := image.NewYCbCr(image.Rect(0, 0, 64, 43), image.YCbCrSubsampleRatio420)
	for i := range jpegThumb.Y {
		jpegThumb.Y[i] = uint8(i*i + i/9)
	}
	for i := range jpegThumb.Cb {
		jpegThumb.Cb[i] = uint8(i * 3)
		jpegThumb.Cr[i] = uint8(i / 5)
	}
	bounds := image.Rect(0, 0, 91, 53)
	rgb := image.NewRGBA(bounds)
	gray := image.NewGray(bounds)
	gray16 := image.NewGray16(bounds)
	for y := range bounds.Dy() {
		for x := range bounds.Dx() {
			rgb.SetRGBA(x, y, color.RGBA{R: uint8(x * y), G: uint8(3*x + y), B: uint8(7 * y), A: 255})
			gray.SetGray(x, y, color.Gray{Y: uint8(x*x + 3*y)})
			gray16.SetGray16(x, y, color.Gray16{Y: uint16(x*x + 17*y*y)})
		}
	}

	for _, tc := range []struct {
		name string
		src  image.Image
		want string
	}{
		{"JPEG", photo, "p:d52ad52ad52ad52a"},
		{"thumbnail", jpegThumb, "p:d5a005ff0057ea97"},
		{"RGBA", rgb, "p:94252b26ab3e3e3c"},
		{"Gray", gray, "p:80006daea86f9efd"},
		{"Gray16", gray16, "p:aa579255fe12a07a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ComputePerceptualHash(tc.src)
			if err != nil || got != tc.want {
				t.Fatalf("hash = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// The resizer passes through a 64×64 image, which can have a nonzero origin.
func TestPerceptualHashSubimage(t *testing.T) {
	full := image.NewRGBA(image.Rect(0, 0, 128, 128))
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := range 64 {
		for x := range 64 {
			pixel := color.RGBA{R: uint8(x * y), G: uint8(4 * y), B: uint8(4 * x), A: 255}
			img.SetRGBA(x, y, pixel)
			full.SetRGBA(x+64, y+64, pixel)
		}
	}
	want, err := ComputePerceptualHash(img)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ComputePerceptualHash(full.SubImage(image.Rect(64, 64, 128, 128)))
	if err != nil || got != want {
		t.Fatalf("subimage hash = %q, %v; want %q", got, err, want)
	}
}

func TestPerceptualHashRejectsMissingPixels(t *testing.T) {
	for _, src := range []image.Image{nil, image.NewGray(image.Rectangle{})} {
		if _, err := ComputePerceptualHash(src); err == nil {
			t.Fatalf("accepted %T without pixels", src)
		}
	}
}
