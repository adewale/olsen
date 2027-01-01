//go:build cgo && (use_seppedelanghe_libraw || use_golibraw)

package indexer

import (
	"image"
	"testing"
)

// ramp.dng is a 96x64 uncompressed 16-bit RGGB image with no preview.
// Its samples increase from 2048 at the origin by 400 per column and
// 200 per row. A decoder that returns black pixels must fail this test.
func TestUncompressedDNGWorksCorrectly(t *testing.T) {
	img, err := DecodeRaw("../../testdata/raw/ramp.dng")
	if err != nil {
		t.Fatal(err)
	}
	if got := img.Bounds(); got != image.Rect(0, 0, 96, 64) {
		t.Fatalf("unexpected decoded bounds: %v", got)
	}
	_, dark, _, _ := img.At(8, 8).RGBA()
	_, light, _, _ := img.At(88, 58).RGBA()
	if dark >= light || light < 0x8000 {
		t.Errorf("expected an increasing brightness ramp, got %d -> %d", dark, light)
	}
}
