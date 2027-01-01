package indexer

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mattn/go-sqlite3"

	"github.com/adewale/olsen/internal/database"
)

// BurstDetector detects burst photo sequences
type BurstDetector struct {
	db            *database.DB
	maxTimeDelta  time.Duration // Maximum time between burst photos
	maxFocalDelta float64       // Maximum focal length difference (mm)
	minBurstSize  int           // Minimum photos to qualify as burst
}

// NewBurstDetector creates a new burst detector with default settings
func NewBurstDetector(db *database.DB) *BurstDetector {
	return &BurstDetector{
		db:            db,
		maxTimeDelta:  2 * time.Second, // Per spec: within 2 seconds
		maxFocalDelta: 5.0,             // Per spec: ±5mm focal length
		minBurstSize:  3,               // Per spec: 3+ photos
	}
}

// Photo represents a photo for burst detection
type Photo struct {
	ID          int
	FilePath    string
	DateTaken   time.Time
	CameraMake  string
	CameraModel string
	FocalLength float64
}

// DetectBursts finds all burst sequences in the database
func (bd *BurstDetector) DetectBursts() ([][]int, error) {
	return bd.detectBursts(bd.db)
}

func (bd *BurstDetector) detectBursts(db interface {
	Query(string, ...any) (*sql.Rows, error)
}) ([][]int, error) {
	// Only compare photos with enough EXIF data to verify a match.
	rows, err := db.Query(`
		SELECT id, file_path, date_taken, camera_make, camera_model, focal_length
		FROM photos
		WHERE date_taken IS NOT NULL
		  AND TRIM(camera_make) <> '' AND TRIM(camera_model) <> ''
		  AND focal_length > 0
		ORDER BY date_taken, id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var photos []Photo
	for rows.Next() {
		var p Photo
		if err := rows.Scan(&p.ID, &p.FilePath, &p.DateTaken, &p.CameraMake, &p.CameraModel, &p.FocalLength); err != nil {
			return nil, err
		}
		// The SQLite driver returns zero time for unparseable DATETIME values.
		if !p.DateTaken.IsZero() {
			photos = append(photos, p)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return bd.findBurstSequences(photos), nil
}

// findBurstSequences finds burst sequences in a list of photos
func (bd *BurstDetector) findBurstSequences(photos []Photo) [][]int {
	if len(photos) < bd.minBurstSize {
		return nil
	}

	var bursts [][]int
	used := make([]bool, len(photos))
	for i := range photos {
		if used[i] {
			continue
		}
		burst := []int{i}

		// Try to extend burst from this starting point
		for j := i + 1; j < len(photos); j++ {
			last := photos[burst[len(burst)-1]]
			if photos[j].DateTaken.Sub(last.DateTaken) > bd.maxTimeDelta {
				break // Photos are ordered by date, so no later photo can match.
			}
			if !used[j] && bd.canExtendBurst(photos, burst, j) {
				burst = append(burst, j)
			}
		}

		// If we found a valid burst, record it
		if len(burst) >= bd.minBurstSize {
			// Convert indices to photo IDs
			burstIDs := make([]int, len(burst))
			for k, idx := range burst {
				burstIDs[k] = photos[idx].ID
				// Another camera may have taken shots between these members.
				used[idx] = true
			}
			bursts = append(bursts, burstIDs)
		}
	}

	return bursts
}

// canExtendBurst checks if a photo can extend an existing burst sequence
func (bd *BurstDetector) canExtendBurst(photos []Photo, burst []int, candidateIdx int) bool {
	lastIdx := burst[len(burst)-1]
	last := photos[lastIdx]
	candidate := photos[candidateIdx]

	// Check time delta (from last photo in burst)
	timeDelta := candidate.DateTaken.Sub(last.DateTaken)
	if timeDelta < 0 || timeDelta > bd.maxTimeDelta {
		return false
	}

	// Check camera match (must be same camera)
	if candidate.CameraMake != last.CameraMake || candidate.CameraModel != last.CameraModel {
		return false
	}

	// Check focal length (must be within tolerance)
	focalDelta := abs(candidate.FocalLength - last.FocalLength)
	return focalDelta <= bd.maxFocalDelta
}

// abs returns the absolute value of a float64
func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

// Analyze detects and replaces groups in the same SQLite snapshot. A WAL
// reader cannot upgrade a stale snapshot to a writer, so retry the entire
// analysis on contention, never just its writes.
func (bd *BurstDetector) Analyze() (int, error) {
	for attempt := 0; ; attempt++ {
		count, err := bd.analyze(nil)
		var sqliteErr sqlite3.Error
		if attempt >= 2 || !errors.As(err, &sqliteErr) || sqliteErr.Code != sqlite3.ErrBusy {
			return count, err
		}
	}
}

// SaveBursts checks a previously detected batch against the current catalog
// before replacing any groups. This also rejects a stale empty batch.
func (bd *BurstDetector) SaveBursts(bursts [][]int) error {
	_, err := bd.analyze(&bursts)
	return err
}

func (bd *BurstDetector) analyze(expected *[][]int) (int, error) {
	tx, err := bd.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	bursts, err := bd.detectBursts(tx)
	if err != nil {
		return 0, err
	}
	if expected != nil && !slices.EqualFunc(bursts, *expected, slices.Equal[[]int]) {
		return 0, errors.New("burst analysis is stale or invalid")
	}
	if err := bd.saveBursts(tx, bursts); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(bursts), nil
}

func (bd *BurstDetector) saveBursts(tx *sql.Tx, bursts [][]int) error {
	if _, err := tx.Exec(`
		UPDATE photos SET burst_group_id = NULL, burst_sequence = NULL,
		                  burst_count = NULL, is_burst_representative = FALSE
		WHERE burst_group_id IS NOT NULL
	`); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM burst_groups"); err != nil {
		return err
	}

	for _, burst := range bursts {
		if len(burst) < bd.minBurstSize {
			return fmt.Errorf("burst requires at least %d photos", bd.minBurstSize)
		}
		// Use the representative photo for a stable ID across repeated runs.
		burstGroupID := fmt.Sprintf("burst-%d", burst[0])
		var dateTaken, lastDateTaken time.Time
		var cameraMake, cameraModel string
		err := tx.QueryRow(`
			SELECT date_taken, camera_make, camera_model
			FROM photos WHERE id = ?
		`, burst[0]).Scan(&dateTaken, &cameraMake, &cameraModel)
		if err != nil {
			return err
		}
		err = tx.QueryRow(`
			SELECT date_taken FROM photos WHERE id = ?
		`, burst[len(burst)-1]).Scan(&lastDateTaken)
		if err != nil {
			return err
		}
		if dateTaken.IsZero() || lastDateTaken.Before(dateTaken) {
			return fmt.Errorf("invalid date range for %s", burstGroupID)
		}
		timeSpan := lastDateTaken.Sub(dateTaken).Seconds()

		// Insert burst group
		_, err = tx.Exec(`
			INSERT INTO burst_groups (
				id, photo_count, date_taken, camera_make, camera_model,
				representative_photo_id, time_span_seconds
			) VALUES (?, ?, ?, ?, ?, ?, ?)
		`, burstGroupID, len(burst), dateTaken, cameraMake, cameraModel, burst[0], timeSpan)
		if err != nil {
			return err
		}

		// Update photos with burst metadata
		for position, photoID := range burst {
			result, err := tx.Exec(`
				UPDATE photos
				SET burst_group_id = ?,
				    burst_sequence = ?,
				    burst_count = ?,
				    is_burst_representative = ?
				WHERE id = ? AND burst_group_id IS NULL
			`, burstGroupID, position, len(burst), position == 0, photoID)
			if err != nil {
				return err
			}
			count, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if count != 1 {
				return fmt.Errorf("missing or repeated photo %d in %s", photoID, burstGroupID)
			}
		}
	}

	return nil
}

// GetBurstStats returns statistics about detected bursts
func (bd *BurstDetector) GetBurstStats() (int, int, error) {
	var burstCount int
	err := bd.db.QueryRow("SELECT COUNT(*) FROM burst_groups").Scan(&burstCount)
	if err != nil {
		return 0, 0, err
	}

	var photoCount int
	err = bd.db.QueryRow("SELECT COUNT(*) FROM photos WHERE burst_group_id IS NOT NULL").Scan(&photoCount)
	if err != nil {
		return 0, 0, err
	}

	return burstCount, photoCount, nil
}

// BurstGroup represents a detected burst group
type BurstGroup struct {
	ID        string
	PhotoIDs  []int
	CreatedAt time.Time
}

// GetAllBursts retrieves all burst groups from the database
func (bd *BurstDetector) GetAllBursts() ([]BurstGroup, error) {
	// Read groups and members in one query. In-memory catalogs only have one
	// connection, so a second query while iterating rows would block forever.
	rows, err := bd.db.Query(`
		SELECT b.id, b.created_at, p.id
		FROM burst_groups b JOIN photos p ON p.burst_group_id = b.id
		ORDER BY b.date_taken, b.id, p.burst_sequence
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var groups []BurstGroup
	for rows.Next() {
		var g BurstGroup
		var photoID int
		if err := rows.Scan(&g.ID, &g.CreatedAt, &photoID); err != nil {
			return nil, err
		}
		if len(groups) == 0 || groups[len(groups)-1].ID != g.ID {
			groups = append(groups, g)
		}
		group := &groups[len(groups)-1]
		group.PhotoIDs = append(group.PhotoIDs, photoID)
	}
	return groups, rows.Err()
}
