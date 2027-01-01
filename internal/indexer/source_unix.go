//go:build unix

package indexer

import (
	"os"
	"syscall"
)

func openPhotoSource(path string) (*os.File, error) {
	// A photo can be replaced by a FIFO after discovery. Don't wait for
	// a writer before we can check the opened file's type.
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
