//go:build linux || darwin

package indexer

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/adewale/olsen/internal/database"
)

func TestIndexSkipsNamedPipes(t *testing.T) {
	dir := t.TempDir()
	pipe := filepath.Join(dir, "pipe.jpg")
	if err := syscall.Mkfifo(pipe, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(pipe, filepath.Join(dir, "pipe-link.dng")); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "original")
	if err := os.WriteFile(target, []byte("photo"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "photo.jpg")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	files, err := sourceEngine(t, ":memory:").findDNGFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0] != link {
		t.Fatalf("discovered %v, want only %s", files, link)
	}
	src, err := readPhotoSource(link, database.PhotoState{})
	if err != nil || string(src.data) != "photo" {
		t.Fatalf("reading regular symlink: data %q, error %v", src.data, err)
	}

	// Replace the discovered photo before the worker opens it.
	if err := os.Rename(pipe, target); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := readPhotoSource(link, database.PhotoState{})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("worker accepted a named pipe as a photo")
		}
	case <-time.After(2 * time.Second):
		// Release the reader if a regression left it waiting for a writer.
		if f, err := os.OpenFile(target, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = f.Close()
		}
		t.Fatal("opening a named pipe blocked the worker")
	}
}
