package indexer

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/adewale/olsen/internal/database"
	"github.com/adewale/olsen/internal/testsupport"
	"github.com/adewale/olsen/pkg/models"
)

func sourceEngine(t *testing.T, path string) *Engine {
	t.Helper()
	db, err := database.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(db, 1)
	t.Cleanup(func() { engine.Close(); db.Close() })
	return engine
}

func replaceJPEG(t *testing.T, path string, width int, top color.RGBA) string {
	t.Helper()
	img := createTestImage(width, 160, []color.RGBA{top, {G: 255, A: 255}, {R: 128, B: 128, A: 255}})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	hash, err := calculateFileHash(path)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

// Interleave another operation at a pipeline cancellation checkpoint. This
// exercises the real file and DB operations deterministically without sleeps.
type sourceCheckpoint struct {
	context.Context
	calls atomic.Int32
	at    int32
	run   func()
}

func (c *sourceCheckpoint) Err() error {
	if c.calls.Add(1) == c.at {
		c.run()
	}
	return c.Context.Err()
}

func TestIndexFileReplacement(t *testing.T) {
	for _, tc := range []struct {
		name         string
		at           int32
		secondWriter bool
	}{
		{"after hash", 1, false},
		{"after decode", 3, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "input.jpg")
			dbPath := filepath.Join(dir, "catalog.db")
			a, b := sourceEngine(t, dbPath), sourceEngine(t, dbPath)
			testsupport.InsertPhotos(t, a.db, testsupport.NewPhoto().WithPath(path).WithHash("old").Build())
			before, err := a.db.GetPhotoState(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			replaceJPEG(t, path, 240, color.RGBA{R: 255, A: 255})

			var want string
			checkpoint := &sourceCheckpoint{Context: t.Context(), at: tc.at, run: func() {
				want = replaceJPEG(t, path, 320, color.RGBA{B: 255, A: 255})
				if tc.secondWriter {
					perf, err := b.processFile(t.Context(), path)
					if err != nil || !perf.WasUpdated {
						t.Fatalf("second writer: %+v, %v", perf, err)
					}
				}
			}}
			perf, err := a.processFile(checkpoint, path)
			if err != nil {
				t.Fatal(err)
			}
			if want == "" || perf.WasSkipped != tc.secondWriter {
				t.Fatalf("retry did not observe winning file: %+v", perf)
			}
			var id, rev int64
			var hash string
			var width int
			var thumb []byte
			if err := a.db.QueryRow(`SELECT id,revision,file_hash,width,data FROM photos JOIN thumbnails ON photo_id=id
                WHERE file_path=? AND size=?`, path, models.ThumbnailTiny).Scan(&id, &rev, &hash, &width, &thumb); err != nil {
				t.Fatal(err)
			}
			img, err := jpeg.Decode(bytes.NewReader(thumb))
			if err != nil {
				t.Fatal(err)
			}
			r, _, blue, _ := img.At(2, 2).RGBA()
			if id != before.ID || rev != before.Revision+1 || hash != want || width != 320 || blue <= r {
				t.Fatalf("expected one update to blue image: id=%d revision=%d hash=%s width=%d red=%d blue=%d", id, rev, hash, width, r, blue)
			}
		})
	}
}

func TestPreviewRetryAfterRawUpgrade(t *testing.T) {
	e := sourceEngine(t, ":memory:")
	path := filepath.Join("..", "..", "testdata", "raw", "ramp.dng")
	hash, err := calculateFileHash(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	// Seed the standard build's result when this test runs with LibRaw.
	if IsRawSupported() {
		p := testsupport.NewPhoto().WithPath(path).WithHash(hash).Build()
		if err := e.db.SaveIndexedPhoto(ctx, p, database.PhotoState{}, database.PreviewRawUnavailable); err != nil {
			t.Fatal(err)
		}
	} else if _, err := e.processFile(ctx, path); err != nil {
		t.Fatal(err)
	}
	before, err := e.db.GetPhotoState(ctx, path)
	if err != nil || before.HasThumbnail || before.PreviewStatus != database.PreviewRetry || before.PreviewReason != database.PreviewRawUnavailable {
		t.Fatalf("metadata-only state: %+v, %v", before, err)
	}
	perf, err := e.processFile(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	after, err := e.db.GetPhotoState(ctx, path)
	if err != nil || after.ID != before.ID || after.FileHash != hash {
		t.Fatalf("photo identity: %+v, %v", after, err)
	}
	if IsRawSupported() {
		if !perf.WasUpdated || !after.HasThumbnail || after.PreviewStatus != database.PreviewReady || after.PreviewReason != "" {
			t.Fatalf("missing preview after upgrade: %+v", after)
		}
	} else if !perf.WasSkipped || after != before {
		t.Fatalf("unchanged decoder: %+v", after)
	}
	if perf, err := e.processFile(ctx, path); err != nil || !perf.WasSkipped {
		t.Fatalf("unchanged retry: %+v, %v", perf, err)
	}
}

func TestPreviewMissingOrSkipped(t *testing.T) {
	e := sourceEngine(t, ":memory:")
	path := filepath.Join(t.TempDir(), "input.jpg")
	hash := replaceJPEG(t, path, 320, color.RGBA{R: 255, A: 255})
	ctx := t.Context()
	testsupport.InsertPhotos(t, e.db, testsupport.NewPhoto().WithPath(path).WithHash(hash).Build())
	for _, kind := range []string{"legacy row", "lost thumbnail"} {
		if _, err := e.db.Exec("DELETE FROM thumbnails"); err != nil {
			t.Fatal(err)
		}
		if perf, err := e.processFile(ctx, path); err != nil || !perf.WasUpdated {
			t.Fatalf("%s: %+v, %v", kind, perf, err)
		}
		if s, err := e.db.GetPhotoState(ctx, path); err != nil || !s.HasThumbnail || s.PreviewStatus != database.PreviewReady {
			t.Fatalf("%s: %+v, %v", kind, s, err)
		}
	}

	// Alter the JPEG header so the dimension limit fires before pixel allocation.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(data, []byte{0xff, 0xc0})
	if i < 0 {
		t.Fatal("missing JPEG frame header")
	}
	binary.BigEndian.PutUint16(data[i+5:], 11000)
	binary.BigEndian.PutUint16(data[i+7:], 11000)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.processFile(ctx, path); err != nil {
		t.Fatal(err)
	}
	if s, err := e.db.GetPhotoState(ctx, path); err != nil || s.HasThumbnail || s.PreviewStatus != database.PreviewSkipped || s.PreviewReason != database.PreviewDimensions {
		t.Fatalf("oversized: %+v, %v", s, err)
	}
	if perf, err := e.processFile(ctx, path); err != nil || !perf.WasSkipped {
		t.Fatalf("oversized retry: %+v, %v", perf, err)
	}
}

func TestRawSnapshotCleanup(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "original.dng")
	data := []byte("synthetic test data")
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := decodeRawSnapshot(ctx, root, src, data); !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected cancellation error %v", err)
	}
	// Invalid RAW data exercises the metadata-only fallback and cleanup
	// after both the RAW and embedded JPEG decoders return errors.
	if IsRawSupported() {
		e := sourceEngine(t, ":memory:")
		for i := range 2 {
			perf, err := e.processFile(t.Context(), src)
			if err != nil || perf.WasSkipped || perf.WasUpdated != (i == 1) {
				t.Fatalf("RAW decode attempt %d: %+v, %v", i, perf, err)
			}
			state, err := e.db.GetPhotoState(t.Context(), src)
			if err != nil || state.PreviewStatus != database.PreviewRetry || state.PreviewReason != database.PreviewDecodeFailed {
				t.Fatalf("failed decoder: %+v, %v", state, err)
			}
		}
	}
	files, err := os.ReadDir(tmp)
	if err != nil || len(files) != 0 {
		t.Fatalf("temporary files after cancellation or decode error: %v, %v", files, err)
	}

	// Simulate a scanner with source and temp directories in different
	// subdirectories of the same photo tree.
	if _, err := rawTempDir(filepath.Dir(tmp), src); err == nil {
		t.Fatal("temporary directory inside the indexed tree was accepted")
	}
	t.Setenv("TMPDIR", root)
	t.Setenv("TMP", root)
	t.Setenv("TEMP", root)
	if _, err := rawTempDir("", src); err == nil {
		t.Fatal("temporary directory equal to the source directory was accepted")
	}
}

func TestPreviewSkippedFileSize(t *testing.T) {
	if testing.Short() {
		t.Skip("streams a sparse 500 MiB file")
	}
	e := sourceEngine(t, ":memory:")
	path := filepath.Join(t.TempDir(), "large.dng")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, maxFileSizeBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := e.processFile(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	s, err := e.db.GetPhotoState(t.Context(), path)
	if err != nil || s.HasThumbnail || s.PreviewStatus != database.PreviewSkipped || s.PreviewReason != database.PreviewFileSize || len(s.FileHash) != 64 {
		t.Fatalf("oversized file: %+v, %v", s, err)
	}
}
