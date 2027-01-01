package indexer

import (
	"context"
	"errors"
	"image"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/adewale/olsen/internal/database"
	"github.com/mattn/go-sqlite3"
)

func TestIndexWaitsForCommit(t *testing.T) {
	for _, mode := range []string{"deadline", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			createTestJPEGWithEXIF(t, filepath.Join(dir, "one.jpg"))

			// The fake clock advances through the real per-file deadline while
			// the SQLite commit hook holds the worker just before publication.
			synctest.Test(t, func(t *testing.T) {
				db, err := database.Open(":memory:")
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				engine := NewEngine(db, 1)
				defer engine.Close()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				entered, release := make(chan struct{}), make(chan struct{})
				conn, err := db.Conn(ctx)
				if err != nil {
					t.Fatal(err)
				}
				err = conn.Raw(func(driver any) error {
					driver.(*sqlite3.SQLiteConn).RegisterCommitHook(func() int {
						close(entered)
						<-release
						return 0
					})
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := conn.Close(); err != nil {
					t.Fatal(err)
				}

				done := make(chan error, 1)
				go func() { done <- engine.IndexDirectoryContext(ctx, dir) }()
				select {
				case <-entered:
				case err := <-done:
					t.Fatalf("index returned before entering COMMIT: %v", err)
				}
				var wantErr error
				if mode == "cancel" {
					cancel()
					wantErr = context.Canceled
				} else {
					time.Sleep(fileProcessingTimeout)
				}
				synctest.Wait()
				if len(done) != 0 {
					t.Error("indexing returned during COMMIT")
				}
				close(release)
				if err := <-done; !errors.Is(err, wantErr) {
					t.Errorf("index error = %v, want %v", err, wantErr)
				}
				if s := engine.GetStats(); s.FilesProcessed != 1 || s.FilesFailed != 0 || s.EndTime.IsZero() {
					t.Errorf("unexpected stats after commit: %+v", s)
				}
				if n, err := db.GetPhotoCount(); err != nil || n != 1 {
					t.Errorf("catalog contains %d photos, want 1, err=%v", n, err)
				}
			})
		})
	}
}

// A tiny image first reads pixels during the fallback JPEG encode, after
// the thumbnail pipeline's last cancellation check.
type slowFallbackImage struct {
	image.Image
	started bool
}

func (img *slowFallbackImage) At(x, y int) color.Color {
	if !img.started {
		img.started = true
		time.Sleep(fileProcessingTimeout + time.Second) // virtual time
	}
	return img.Image.At(x, y)
}

func TestIndexWaitsForFallbackEncoder(t *testing.T) {
	const magic = "OlsenTinyDeadline"
	image.RegisterFormat("slow-fallback", magic, func(io.Reader) (image.Image, error) {
		return &slowFallbackImage{Image: image.NewGray(image.Rect(0, 0, 16, 16))}, nil
	}, func(io.Reader) (image.Config, error) {
		return image.Config{ColorModel: color.GrayModel, Width: 16, Height: 16}, nil
	})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tiny.jpg"), []byte(magic), 0644); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "qa.jsonl")
	t.Setenv("THUMB_LOG_PATH", logPath)
	synctest.Test(t, func(t *testing.T) {
		db, err := database.Open(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		engine := NewEngine(db, 1)
		start := time.Now()
		if err := engine.IndexDirectory(dir); err != nil {
			t.Fatal(err)
		}
		if time.Since(start) < fileProcessingTimeout+time.Second {
			t.Error("indexing returned before the encoder finished")
		}
		if err := engine.Close(); err != nil {
			t.Fatal(err)
		}
		if s := engine.GetStats(); s.FilesFailed != 1 || s.FilesProcessed != 0 || s.ThumbnailsGenerated != 0 {
			t.Errorf("unexpected stats after timeout: %+v", s)
		}
		if data, err := os.ReadFile(logPath); err != nil || len(data) != 0 {
			t.Errorf("unexpected QA log %q, err=%v", data, err)
		}
	})
}

func TestIndexRunAccounting(t *testing.T) {
	db, err := database.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	engine := NewEngine(db, 1)
	defer engine.Close()
	engine.EnablePerfTracking()
	dir := t.TempDir()
	createTestJPEGWithEXIF(t, filepath.Join(dir, "one.jpg"))
	var callbacks int
	engine.SetProgressCallback(func(n, total int) {
		callbacks++
		if n != 1 || total != 1 {
			t.Errorf("progress %d/%d, want 1/1", n, total)
		}
	})
	for pass := range 2 {
		if err := engine.IndexDirectory(dir); err != nil {
			t.Fatal(err)
		}
		stats := engine.GetStats()
		if stats.FilesFound != 1 || stats.FilesProcessed != 1-pass || stats.FilesSkipped != pass || stats.EndTime.IsZero() {
			t.Errorf("pass %d: %+v", pass+1, stats)
		}
		if engine.GetPerfSummary().TotalPhotos != 1 || len(engine.GetPerfStats()) != 1 {
			t.Errorf("unexpected performance counts on pass %d", pass+1)
		}
	}
	if callbacks != 2 {
		t.Errorf("got %d progress updates, want 2", callbacks)
	}

	empty := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tt := range []struct {
		dir  string
		ctx  context.Context
		want error
	}{
		{empty, t.Context(), nil},
		{empty, ctx, context.Canceled},
		{filepath.Join(empty, "missing"), t.Context(), os.ErrNotExist},
	} {
		if err := engine.IndexDirectoryContext(tt.ctx, tt.dir); !errors.Is(err, tt.want) {
			t.Errorf("index error = %v, want %v", err, tt.want)
		}
		stats := engine.GetStats()
		if stats.FilesFound != 0 || stats.FilesProcessed != 0 || stats.FilesSkipped != 0 || stats.StartTime.IsZero() || stats.EndTime.Before(stats.StartTime) || engine.GetPerfSummary().TotalPhotos != 0 || len(engine.GetPerfStats()) != 0 {
			t.Errorf("incorrect accounting on early return: %+v", stats)
		}
	}
}
