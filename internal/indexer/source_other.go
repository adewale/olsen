//go:build !unix

package indexer

import "os"

func openPhotoSource(path string) (*os.File, error) {
	return os.Open(path)
}
