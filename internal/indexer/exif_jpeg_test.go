package indexer

import (
	"testing"
	"time"
)

// The EXIF decoder loads tag names and types from a YAML table. Check both
// the main image directory and its nested EXIF directory on a small JPEG.
func TestJPEGEXIFTagDecoding(t *testing.T) {
	m, err := ExtractMetadata("../../testdata/photos/test1.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if m.CameraMake != "Canon" || m.CameraModel != "EOS R" {
		t.Errorf("camera = %q %q, want Canon EOS R", m.CameraMake, m.CameraModel)
	}
	if m.ISO != 400 || m.Aperture != 4 || m.FocalLength != 50 {
		t.Errorf("got ISO %d, f/%g, %g mm, want ISO 400, f/4, 50 mm", m.ISO, m.Aperture, m.FocalLength)
	}
	if want := time.Date(2025, 2, 14, 14, 30, 0, 0, time.UTC); !m.DateTaken.Equal(want) {
		t.Errorf("capture date = %v, want %v", m.DateTaken, want)
	}
}
