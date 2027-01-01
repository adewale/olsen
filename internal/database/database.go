// Package database provides SQLite database operations for the Olsen photo indexer.
//
// It implements a portable catalog design where all metadata, thumbnails, and color
// palettes are stored in a single SQLite file with WAL mode enabled for concurrent
// read access. The database schema supports photos, bursts, duplicates, tags, and
// collections.
package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/adewale/olsen/pkg/models"
)

// DB wraps the SQLite database connection
type DB struct {
	*sql.DB
	path string
}

// GetPath returns the database file path
func (db *DB) GetPath() string {
	return db.path
}

// schemaVersion is the current schema version, stored in PRAGMA user_version.
// Increment it and add a migration step in migrate() whenever the schema changes.
const schemaVersion = 1

// Open creates a new database connection and initializes the schema.
//
// PRAGMAs are passed as DSN parameters so they apply to every connection in
// the database/sql pool, not just the first one (per-connection PRAGMAs set
// via db.Exec would silently be missing on other pooled connections).
func Open(path string) (*DB, error) {
	dsn := path + "?_foreign_keys=1&_busy_timeout=5000&_journal_mode=WAL&_synchronous=NORMAL"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	// An in-memory SQLite database exists per connection; restrict the pool
	// to a single connection so all queries see the same database.
	if path == ":memory:" || strings.Contains(path, "mode=memory") {
		db.SetMaxOpenConns(1)
	}

	// Initialize schema
	if _, err := db.Exec(Schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to create schema: %w", err)
	}

	// Insert facet metadata
	if _, err := db.Exec(FacetMetadataInserts); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to insert facet metadata: %w", err)
	}

	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to migrate database: %w", err)
	}

	return &DB{DB: db, path: path}, nil
}

// migrate brings an existing database up to the current schema version using
// PRAGMA user_version. Version 0 is a fresh or pre-versioning database; the
// base schema uses CREATE TABLE IF NOT EXISTS so applying it is idempotent.
func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("failed to read user_version: %w", err)
	}

	if version > schemaVersion {
		return fmt.Errorf("database schema version %d is newer than supported version %d (upgrade olsen)", version, schemaVersion)
	}

	// Future migrations: add `if version < N { ...ALTER TABLE...; version = N }`
	// steps here, in order.

	if version != schemaVersion {
		if _, err := db.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
			return fmt.Errorf("failed to set user_version: %w", err)
		}
	}
	return nil
}

// InsertPhoto inserts a photo and its related data into the database
func (db *DB) InsertPhoto(photo *models.PhotoMetadata) error {
	return db.SavePhoto(context.Background(), photo, false)
}

// SavePhoto writes a photo and its derived data in one transaction. On update
// the existing row keeps its ID, tags, collections and burst references.
func (db *DB) SavePhoto(ctx context.Context, photo *models.PhotoMetadata, update bool) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // no-op if committed

	const columns = `(
			file_path, file_hash, file_size, last_modified, indexed_at,
			camera_make, camera_model, lens_make, lens_model,
			iso, aperture, shutter_speed, exposure_compensation, focal_length, focal_length_35mm,
			date_taken, date_digitized,
			width, height, orientation, color_space,
			latitude, longitude, altitude,
			dng_version, original_raw_filename,
			flash_fired, white_balance, focus_distance,
			time_of_day, season, focal_category, shooting_condition,
			perceptual_hash
		)`
	const values = `(
			?, ?, ?, ?, ?,
			?, ?, ?, ?,
			?, ?, ?, ?, ?, ?,
			?, ?,
			?, ?, ?, ?,
			?, ?, ?,
			?, ?,
			?, ?, ?,
			?, ?, ?, ?,
			?
		)`
	query := "INSERT INTO photos " + columns + " VALUES " + values + " RETURNING id"
	if update {
		// ?1 reuses the first bound parameter (file_path).
		query = "UPDATE photos SET " + columns + " = " + values +
			" WHERE file_path = ?1 RETURNING id"
	}

	var photoID int64
	err = tx.QueryRowContext(ctx, query,
		photo.FilePath, photo.FileHash, photo.FileSize, photo.LastModified, time.Now().UTC(),
		nullString(photo.CameraMake), nullString(photo.CameraModel), nullString(photo.LensMake), nullString(photo.LensModel),
		nullInt(photo.ISO), nullFloat(photo.Aperture), nullString(photo.ShutterSpeed), nullFloat(photo.ExposureCompensation), nullFloat(photo.FocalLength), nullInt(photo.FocalLength35mm),
		nullTime(photo.DateTaken), nullTime(photo.DateDigitized),
		nullInt(photo.Width), nullInt(photo.Height), nullInt(photo.Orientation), nullString(photo.ColourSpace),
		nullFloat(photo.Latitude), nullFloat(photo.Longitude), nullFloat(photo.Altitude),
		nullString(photo.DNGVersion), nullString(photo.OriginalRawFilename),
		photo.FlashFired, nullString(photo.WhiteBalance), nullFloat(photo.FocusDistance),
		nullString(photo.TimeOfDay), nullString(photo.Season), nullString(photo.FocalCategory), nullString(photo.ShootingCondition),
		nullString(photo.PerceptualHash),
	).Scan(&photoID)
	if err != nil {
		return fmt.Errorf("failed to save photo: %w", err)
	}

	if update {
		if err := deleteDerivedData(tx, photoID); err != nil {
			return err
		}
	}

	// Insert thumbnails
	for size, data := range photo.Thumbnails {
		_, err := tx.Exec(`
			INSERT INTO thumbnails (photo_id, size, data, format, quality)
			VALUES (?, ?, ?, 'jpeg', 85)
		`, photoID, string(size), data)
		if err != nil {
			return fmt.Errorf("failed to insert thumbnail %s: %w", size, err)
		}
	}

	// Insert colours
	for i, colour := range photo.DominantColours {
		_, err := tx.Exec(`
			INSERT INTO photo_colors (photo_id, color_order, red, green, blue, weight, hue, saturation, lightness)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, photoID, i, colour.Colour.R, colour.Colour.G, colour.Colour.B, colour.Weight, colour.HSL.H, colour.HSL.S, colour.HSL.L)
		if err != nil {
			return fmt.Errorf("failed to insert colour %d: %w", i, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}

// PhotoExists checks if a photo with the given file path already exists
func (db *DB) PhotoExists(filePath string) (bool, error) {
	var exists bool
	err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM photos WHERE file_path = ?)", filePath).Scan(&exists)
	return exists, err
}

// GetPhotoHash returns the file hash for a photo by file path
func (db *DB) GetPhotoHash(filePath string) (string, error) {
	var hash string
	err := db.QueryRow("SELECT file_hash FROM photos WHERE file_path = ?", filePath).Scan(&hash)
	return hash, err
}

func deleteDerivedData(tx *sql.Tx, photoID int64) error {
	if _, err := tx.Exec("DELETE FROM photo_colors WHERE photo_id = ?", photoID); err != nil {
		return fmt.Errorf("failed to delete photo colors: %w", err)
	}

	if _, err := tx.Exec("DELETE FROM thumbnails WHERE photo_id = ?", photoID); err != nil {
		return fmt.Errorf("failed to delete thumbnails: %w", err)
	}

	return nil
}

// DeletePhoto deletes a photo and all related data (thumbnails, colors, etc.) by file path
func (db *DB) DeletePhoto(filePath string) error {
	// Start transaction
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // no-op if committed

	// Get photo ID first
	var photoID int64
	err = tx.QueryRow("SELECT id FROM photos WHERE file_path = ?", filePath).Scan(&photoID)
	if err != nil {
		return fmt.Errorf("failed to get photo ID: %w", err)
	}

	// Delete related records explicitly rather than relying on FK cascades,
	// so cleanup works even on connections without foreign_keys enabled.
	if err := deleteDerivedData(tx, photoID); err != nil {
		return err
	}

	if _, err := tx.Exec("DELETE FROM photos WHERE id = ?", photoID); err != nil {
		return fmt.Errorf("failed to delete photo: %w", err)
	}

	// Commit transaction
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}

// GetPhotoCount returns the total number of photos in the database
func (db *DB) GetPhotoCount() (int, error) {
	var count int
	err := db.QueryRow("SELECT COUNT(*) FROM photos").Scan(&count)
	return count, err
}

// Helper functions to handle NULL values
func nullString(s string) interface{} {
	if s == "" {
		return nil
	}
	return s
}

func nullInt(i int) interface{} {
	if i == 0 {
		return nil
	}
	return i
}

func nullFloat(f float64) interface{} {
	if f == 0 {
		return nil
	}
	return f
}

func nullTime(t time.Time) interface{} {
	if t.IsZero() {
		return nil
	}
	return t
}
