package indexer

import (
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"io"
	"log"
	"os"
	"path/filepath"

	"github.com/adewale/olsen/internal/database"
)

// photoSource owns the bytes shared by the hash, EXIF reader and decoder.
// A streamed hash suffices for unchanged or oversized files.
type photoSource struct {
	info      os.FileInfo
	hash      string
	data      []byte
	unchanged bool
}

func (src photoSource) validate(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(src.info, info) || src.info.Size() != info.Size() || !src.info.ModTime().Equal(info.ModTime()) {
		return database.ErrPhotoChanged
	}
	return nil
}

func canSkipPreview(seen database.PhotoState) bool {
	// A migrated row with a real thumbnail is already complete. Retry
	// missing legacy previews, even when the content hash has not changed.
	return seen.HasThumbnail || seen.PreviewStatus == database.PreviewSkipped ||
		(seen.PreviewReason == database.PreviewRawUnavailable && !IsRawSupported())
}

func readPhotoSource(path string, seen database.PhotoState) (photoSource, error) {
	var src photoSource
	f, err := openPhotoSource(path)
	if err != nil {
		return src, err
	}
	defer f.Close()
	src.info, err = f.Stat()
	if err != nil {
		return src, err
	}
	if !src.info.Mode().IsRegular() {
		return src, fmt.Errorf("not a regular file: %s", path)
	}
	size := src.info.Size()
	canSkip := canSkipPreview(seen)
	if size > maxFileSizeBytes || canSkip {
		h := sha256.New()
		if _, err := io.CopyN(h, f, size); err != nil {
			if err == io.EOF {
				return src, database.ErrPhotoChanged
			}
			return src, err
		}
		src.hash = fmt.Sprintf("%x", h.Sum(nil))
		src.unchanged = canSkip && seen.FileHash == src.hash
		if src.unchanged || size > maxFileSizeBytes {
			return src, src.validate(path)
		}
	}

	// EXIF already requires a full buffer. Read it once from the open file,
	// including for decoders whose APIs would otherwise reopen the path.
	src.data = make([]byte, size)
	if _, err := f.ReadAt(src.data, 0); err != nil {
		if err == io.EOF {
			return src, database.ErrPhotoChanged
		}
		return src, err
	}
	src.hash = fmt.Sprintf("%x", sha256.Sum256(src.data))
	return src, src.validate(path)
}

// Never create a temporary file in the indexed tree, including when a
// symlink or a custom TMPDIR points back into the photo directory.
func rawTempDir(root, path string) (string, error) {
	realPath := func(path string) (string, error) {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return "", err
		}
		return filepath.Abs(resolved)
	}
	dir, err := realPath(os.TempDir())
	if err != nil {
		return "", err
	}
	target, err := realPath(path)
	if err != nil {
		return "", err
	}
	for _, source := range []string{root, filepath.Dir(path), filepath.Dir(target)} {
		if source == "" {
			continue
		}
		parent, err := realPath(source)
		if err != nil {
			return "", err
		}
		if filepath.VolumeName(parent) != filepath.VolumeName(dir) {
			continue
		}
		rel, err := filepath.Rel(parent, dir)
		if err != nil {
			return "", err
		}
		if filepath.IsLocal(rel) {
			return "", fmt.Errorf("temporary directory %q is inside the photo directory; choose a separate temporary directory for RAW decoding", dir)
		}
	}
	return dir, nil
}

// Both LibRaw adapters require a path. Give them a private 0600 copy of
// the exact snapshot, including when falling back to the embedded JPEG.
func decodeRawSnapshot(ctx context.Context, root, path string, data []byte) (image.Image, error) {
	dir, err := rawTempDir(root, path)
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, "olsen-raw-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := os.Remove(f.Name()); err != nil {
			log.Printf("Removing RAW snapshot: %v", err)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	img, err := DecodeRaw(f.Name())
	if err == nil {
		return img, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	log.Printf("RAW image decode failed for %s: %v, trying embedded JPEG", filepath.Base(path), err)
	img, err = ExtractEmbeddedJPEG(f.Name())
	if err != nil {
		log.Printf("Embedded JPEG extraction failed for %s: %v, trying standard decode", filepath.Base(path), err)
		return nil, nil
	}
	return img, nil
}
