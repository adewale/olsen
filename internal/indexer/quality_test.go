package indexer

import (
	"bytes"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/adewale/olsen/internal/database"
	"github.com/adewale/olsen/internal/quality"
)

func TestSampledQAOutput(t *testing.T) {
	dir := t.TempDir()
	img := image.NewGray(image.Rect(0, 0, 640, 48))
	for i := range img.Pix {
		img.Pix[i] = uint8(i)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sample.jpg"), buf.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("THUMB_QA_SAMPLE", "1")
	for _, disable := range []string{"0", "1"} {
		t.Run("disable="+disable, func(t *testing.T) {
			logPath := filepath.Join(t.TempDir(), "qa.jsonl")
			artifactDir := t.TempDir()
			t.Setenv("THUMB_LOG_PATH", logPath)
			t.Setenv("THUMB_QA_DIR", artifactDir)
			t.Setenv("THUMB_QA_DISABLE_ARTIFACTS", disable)
			db, err := database.Open(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			engine := NewEngine(db, 1)
			if err := engine.IndexDirectory(dir); err != nil {
				t.Fatal(err)
			}
			if err := engine.Close(); err != nil {
				t.Fatal(err)
			}
			if engine.GetStats().FilesProcessed != 1 {
				t.Fatal("image was not indexed")
			}
			data, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatal(err)
			}
			diag, err := quality.FromJSON(data)
			if err != nil {
				t.Fatal(err)
			}
			if !diag.Metrics.ExactMatch && diag.Metrics.PSNRVsRefDB == nil {
				t.Error("missing QA measurement")
			}
			for _, suffix := range []string{"_diag.json", "_resized.png", "_final.jpg"} {
				paths, err := filepath.Glob(filepath.Join(artifactDir, "*", diag.ImgID+suffix))
				if err != nil {
					t.Fatal(err)
				}
				if (len(paths) == 1) != (disable == "0") {
					t.Errorf("unexpected artifacts for %q: %v", suffix, paths)
				}
			}
		})
	}
}
