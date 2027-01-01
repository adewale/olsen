package database

import (
	"context"
	"database/sql"
	"errors"

	"github.com/adewale/olsen/pkg/models"
)

// Preview statuses and reasons stored alongside the photo, in the same
// transaction as the thumbnails. Legacy rows initially have unknown status.
const (
	PreviewUnknown = "unknown"
	PreviewReady   = "ready"
	PreviewSkipped = "skipped"
	PreviewRetry   = "retry"

	PreviewFileSize       = "file_size"
	PreviewDimensions     = "dimensions"
	PreviewRawUnavailable = "raw_unavailable"
	PreviewDecodeFailed   = "decode_failed"
)

func previewStatus(photo *models.PhotoMetadata, reason string) string {
	switch reason {
	case PreviewFileSize, PreviewDimensions:
		return PreviewSkipped
	case PreviewRawUnavailable, PreviewDecodeFailed:
		return PreviewRetry
	}
	if len(photo.Thumbnails) > 0 {
		return PreviewReady
	}
	return PreviewUnknown
}

// PhotoState describes the row observed before reading the source. Its zero
// value denotes an absent path. The ID also detects deletion and reinsertion.
type PhotoState struct {
	ID, Revision                           int64
	FileHash, PreviewStatus, PreviewReason string
	HasThumbnail                           bool
}

// GetPhotoState reads all skip and write preconditions in one SQLite snapshot.
func (db *DB) GetPhotoState(ctx context.Context, path string) (PhotoState, error) {
	var s PhotoState
	err := db.QueryRowContext(ctx, `SELECT id, revision, file_hash, preview_status, preview_reason,
        EXISTS (SELECT 1 FROM thumbnails WHERE photo_id = photos.id AND length(data) > 0)
        FROM photos WHERE file_path = ?`, path).Scan(&s.ID, &s.Revision, &s.FileHash,
		&s.PreviewStatus, &s.PreviewReason, &s.HasThumbnail)
	if errors.Is(err, sql.ErrNoRows) {
		return PhotoState{}, nil
	}
	return s, err
}

// ErrPhotoChanged requires a fresh read of the catalog and source. The
// competing writer's photo and derived data are left intact.
var ErrPhotoChanged = errors.New("photo changed during indexing")

// SaveIndexedPhoto writes only if the observed path is still absent, or
// still has exactly the same row ID and revision.
func (db *DB) SaveIndexedPhoto(ctx context.Context, photo *models.PhotoMetadata, seen PhotoState, reason string) error {
	return db.savePhoto(ctx, photo, seen.ID != 0, &seen, reason)
}
