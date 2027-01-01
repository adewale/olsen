package indexer

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/adewale/olsen/internal/database"
)

// TestIntegrationIndexTestData tests indexing the testdata directory
func TestIntegrationIndexTestData(t *testing.T) {
	// Get path to testdata
	testDataPath := filepath.Join("..", "..", "testdata", "photos")

	// Check if testdata exists
	if _, err := os.Stat(testDataPath); os.IsNotExist(err) {
		t.Skip("Testdata directory not found, run: go run testdata/generate_fixtures.go")
	}

	// Create temporary database
	dbPath := filepath.Join(t.TempDir(), "integration_test.db")

	// Open database
	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatalf("Failed to open database: %v", err)
	}
	defer db.Close()

	// Create engine with 2 workers
	engine := NewEngine(db, 2)

	// Run indexing
	t.Logf("Indexing %s", testDataPath)
	err = engine.IndexDirectory(testDataPath)
	if err != nil {
		t.Fatalf("IndexDirectory failed: %v", err)
	}

	// Get stats
	stats := engine.GetStats()

	// Verify results
	if stats.FilesFound == 0 {
		t.Error("No files found in testdata")
	}

	if stats.FilesProcessed == 0 {
		t.Error("No files processed")
	}

	t.Logf("Found: %d, Processed: %d, Failed: %d", stats.FilesFound, stats.FilesProcessed, stats.FilesFailed)

	// Expected 4 files: test1.jpg, test2.jpg, scan1.bmp, subfolder/test3.jpg
	expectedFiles := 4
	if stats.FilesFound != expectedFiles {
		t.Errorf("Expected to find %d files, found %d", expectedFiles, stats.FilesFound)
	}

	// All files should be processed successfully
	if stats.FilesProcessed != stats.FilesFound {
		t.Errorf("Not all files processed: %d/%d", stats.FilesProcessed, stats.FilesFound)
	}

	if stats.FilesFailed != 0 {
		t.Errorf("Files failed: %d (expected 0)", stats.FilesFailed)
	}

	// Verify database has photos
	count, err := db.GetPhotoCount()
	if err != nil {
		t.Fatalf("Failed to get photo count: %v", err)
	}

	if count != stats.FilesProcessed {
		t.Errorf("Database photo count (%d) != files processed (%d)", count, stats.FilesProcessed)
	}

	t.Logf("Successfully indexed %d photos", count)

	// Verify thumbnails were generated
	if stats.ThumbnailsGenerated == 0 {
		t.Error("No thumbnails generated")
	}

	// Note: May be less than 4 sizes per photo if upscaling is prevented
	// Small images won't get larger thumbnail sizes
	minThumbnails := stats.FilesProcessed     // At least 1 per photo
	maxThumbnails := stats.FilesProcessed * 4 // Up to 4 sizes per photo
	if stats.ThumbnailsGenerated < minThumbnails || stats.ThumbnailsGenerated > maxThumbnails {
		t.Errorf("Expected %d-%d thumbnails, got %d", minThumbnails, maxThumbnails, stats.ThumbnailsGenerated)
	}

	t.Logf("Generated %d thumbnails for %d photos (avg %.1f sizes/photo)",
		stats.ThumbnailsGenerated, stats.FilesProcessed,
		float64(stats.ThumbnailsGenerated)/float64(stats.FilesProcessed))

	// Verify hashes were computed
	if stats.HashesComputed != stats.FilesProcessed {
		t.Errorf("Expected %d hashes, got %d", stats.FilesProcessed, stats.HashesComputed)
	}

	// Performance check
	duration := stats.Duration()
	rate := stats.PhotosPerSecond()
	t.Logf("Duration: %v, Rate: %.2f photos/second", duration, rate)

	if rate == 0 {
		t.Error("Invalid processing rate")
	}
}

// TestIntegrationReIndexing tests that re-indexing skips existing photos
func TestIntegrationReIndexing(t *testing.T) {
	// Get path to testdata
	testDataPath := filepath.Join("..", "..", "testdata", "photos")

	// Check if testdata exists
	if _, err := os.Stat(testDataPath); os.IsNotExist(err) {
		t.Skip("Testdata directory not found")
	}

	// Create temporary database
	dbPath := filepath.Join(t.TempDir(), "reindex_test.db")

	// Open database
	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatalf("Failed to open database: %v", err)
	}
	defer db.Close()

	// First indexing pass
	engine1 := NewEngine(db, 2)
	err = engine1.IndexDirectory(testDataPath)
	if err != nil {
		t.Fatalf("First indexing failed: %v", err)
	}

	stats1 := engine1.GetStats()
	t.Logf("First pass: Found %d, Processed %d", stats1.FilesFound, stats1.FilesProcessed)

	// Second indexing pass (should skip all existing photos)
	engine2 := NewEngine(db, 2)
	err = engine2.IndexDirectory(testDataPath)
	if err != nil {
		t.Fatalf("Second indexing failed: %v", err)
	}

	stats2 := engine2.GetStats()
	t.Logf("Second pass: Found %d, Processed %d", stats2.FilesFound, stats2.FilesProcessed)

	// Should find same number of files
	if stats2.FilesFound != stats1.FilesFound {
		t.Errorf("File count changed: %d -> %d", stats1.FilesFound, stats2.FilesFound)
	}

	// Second pass skips every file (unchanged hashes): they are counted as
	// skipped, not processed.
	if stats2.FilesSkipped != stats2.FilesFound {
		t.Errorf("Second pass: skipped %d, found %d", stats2.FilesSkipped, stats2.FilesFound)
	}
	if stats2.FilesProcessed != 0 {
		t.Errorf("Second pass: processed %d, expected 0 (all files unchanged)", stats2.FilesProcessed)
	}

	// Verify no thumbnails or hashes were regenerated
	if stats2.ThumbnailsGenerated > 0 {
		t.Errorf("Second pass generated %d thumbnails, expected 0", stats2.ThumbnailsGenerated)
	}

	// Database count should remain the same
	count, err := db.GetPhotoCount()
	if err != nil {
		t.Fatalf("Failed to get photo count: %v", err)
	}

	if count != stats1.FilesProcessed {
		t.Errorf("Database count changed: expected %d, got %d", stats1.FilesProcessed, count)
	}
}

// TestIntegrationFileTypeSupport tests that all supported formats are indexed
func TestIntegrationFileTypeSupport(t *testing.T) {
	testDataPath := filepath.Join("..", "..", "testdata", "photos")

	if _, err := os.Stat(testDataPath); os.IsNotExist(err) {
		t.Skip("Testdata directory not found")
	}

	// Create temporary database
	dbPath := filepath.Join(t.TempDir(), "filetype_test.db")

	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatalf("Failed to open database: %v", err)
	}
	defer db.Close()

	engine := NewEngine(db, 2)

	// Find all files
	files, err := engine.findDNGFiles(testDataPath)
	if err != nil {
		t.Fatalf("Failed to find files: %v", err)
	}

	// Check that we have files of each type
	hasJPEG := false
	hasBMP := false

	for _, file := range files {
		ext := filepath.Ext(file)
		switch ext {
		case ".jpg", ".jpeg":
			hasJPEG = true
		case ".bmp":
			hasBMP = true
		}
	}

	if !hasJPEG {
		t.Error("No JPEG files found in testdata")
	}

	if !hasBMP {
		t.Error("No BMP files found in testdata")
	}

	// Index all files
	err = engine.IndexDirectory(testDataPath)
	if err != nil {
		t.Fatalf("Indexing failed: %v", err)
	}

	stats := engine.GetStats()

	// All files should be processed successfully regardless of type
	if stats.FilesFailed > 0 {
		t.Errorf("Some files failed to index: %d", stats.FilesFailed)
	}

	t.Logf("Successfully indexed JPEG: %v, BMP: %v", hasJPEG, hasBMP)
}

// TestIntegrationThumbnailGeneration verifies thumbnails are stored in database
func TestIntegrationThumbnailGeneration(t *testing.T) {
	testDataPath := filepath.Join("..", "..", "testdata", "photos")

	if _, err := os.Stat(testDataPath); os.IsNotExist(err) {
		t.Skip("Testdata directory not found")
	}

	dbPath := filepath.Join(t.TempDir(), "thumbnail_test.db")

	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatalf("Failed to open database: %v", err)
	}
	defer db.Close()

	engine := NewEngine(db, 2)
	err = engine.IndexDirectory(testDataPath)
	if err != nil {
		t.Fatalf("Indexing failed: %v", err)
	}

	// Query thumbnails table
	var thumbnailCount int
	err = db.QueryRow("SELECT COUNT(*) FROM thumbnails").Scan(&thumbnailCount)
	if err != nil {
		t.Fatalf("Failed to query thumbnails: %v", err)
	}

	stats := engine.GetStats()

	// Note: May be less than 4 sizes per photo if upscaling is prevented
	// Small images won't get larger thumbnail sizes
	minThumbnails := stats.FilesProcessed     // At least 1 per photo
	maxThumbnails := stats.FilesProcessed * 4 // Up to 4 sizes per photo

	if thumbnailCount < minThumbnails || thumbnailCount > maxThumbnails {
		t.Errorf("Expected %d-%d thumbnail rows, got %d", minThumbnails, maxThumbnails, thumbnailCount)
	}

	t.Logf("Generated %d thumbnails for %d photos (avg %.1f sizes/photo)",
		thumbnailCount, stats.FilesProcessed,
		float64(thumbnailCount)/float64(stats.FilesProcessed))

	// Verify each size has reasonable counts (may be less than FilesProcessed due to upscaling prevention)
	sizes := []string{"64", "256", "512", "1024"}
	for _, size := range sizes {
		var count int
		err = db.QueryRow("SELECT COUNT(*) FROM thumbnails WHERE size = ?", size).Scan(&count)
		if err != nil {
			t.Fatalf("Failed to query size %s: %v", size, err)
		}

		if count > stats.FilesProcessed {
			t.Errorf("Size %s: got %d thumbnails (more than %d photos)", size, count, stats.FilesProcessed)
		}

		t.Logf("Size %s: %d thumbnails", size, count)
	}
}

// TestIntegrationColorExtraction verifies colors are extracted and stored
func TestIntegrationColorExtraction(t *testing.T) {
	testDataPath := filepath.Join("..", "..", "testdata", "photos")

	if _, err := os.Stat(testDataPath); os.IsNotExist(err) {
		t.Skip("Testdata directory not found")
	}

	dbPath := filepath.Join(t.TempDir(), "color_test.db")

	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatalf("Failed to open database: %v", err)
	}
	defer db.Close()

	engine := NewEngine(db, 2)
	err = engine.IndexDirectory(testDataPath)
	if err != nil {
		t.Fatalf("Indexing failed: %v", err)
	}

	// Query colors table
	var colorCount int
	err = db.QueryRow("SELECT COUNT(*) FROM photo_colors").Scan(&colorCount)
	if err != nil {
		t.Fatalf("Failed to query colors: %v", err)
	}

	stats := engine.GetStats()

	// Verify we have colors stored
	if colorCount == 0 {
		t.Error("No colors extracted")
	}

	// Log the actual count for debugging
	t.Logf("Color count: %d for %d photos (%.1f colors/photo)",
		colorCount, stats.FilesProcessed, float64(colorCount)/float64(stats.FilesProcessed))

	// Verify HSL values are populated
	var hslCount int
	err = db.QueryRow("SELECT COUNT(*) FROM photo_colors WHERE hue IS NOT NULL AND saturation IS NOT NULL AND lightness IS NOT NULL").Scan(&hslCount)
	if err != nil {
		t.Fatalf("Failed to query HSL values: %v", err)
	}

	if hslCount != colorCount {
		t.Errorf("Not all colors have HSL values: %d/%d", hslCount, colorCount)
	}

	t.Logf("All %d colors with HSL values verified", colorCount)
}

// BenchmarkIntegrationIndexing benchmarks the full indexing pipeline
func BenchmarkIntegrationIndexing(b *testing.B) {
	testDataPath := filepath.Join("..", "..", "testdata", "photos")

	if _, err := os.Stat(testDataPath); os.IsNotExist(err) {
		b.Skip("Testdata directory not found")
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dbPath := filepath.Join(b.TempDir(), fmt.Sprintf("bench_%d.db", i))

		db, err := database.Open(dbPath)
		if err != nil {
			b.Fatalf("Failed to open database: %v", err)
		}

		engine := NewEngine(db, 4)
		err = engine.IndexDirectory(testDataPath)
		if err != nil {
			b.Fatalf("Indexing failed: %v", err)
		}

		db.Close()
	}
}

// TestReIndexModifiedFile exercises a failed decode, a failed write, and a
// successful retry. The last good catalog entry must survive both failures.
func TestReIndexModifiedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "photo.jpg")
	createTestJPEGWithEXIF(t, path)

	db, err := database.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	index := func(processed, updated, failed int) {
		t.Helper()
		engine := NewEngine(db, 1)
		defer engine.Close()
		if err := engine.IndexDirectory(dir); err != nil {
			t.Fatal(err)
		}
		stats := engine.GetStats()
		if stats.FilesProcessed != processed || stats.FilesUpdated != updated || stats.FilesFailed != failed {
			t.Fatalf("processed/updated/failed = %d/%d/%d, want %d/%d/%d",
				stats.FilesProcessed, stats.FilesUpdated, stats.FilesFailed, processed, updated, failed)
		}
	}
	index(1, 0, 0)
	if _, err := db.Exec(`
		INSERT INTO tags (name) VALUES ('favorite');
		INSERT INTO photo_tags (photo_id, tag_id) SELECT photos.id, tags.id FROM photos, tags;
	`); err != nil {
		t.Fatal(err)
	}

	// Joining the tag and generated data also checks that neither relationship
	// is lost on rollback, and that the tag survives successful replacement.
	snapshot := func() (string, []byte) {
		t.Helper()
		var hash string
		var thumb []byte
		if err := db.QueryRow(`
			SELECT p.file_hash, t.data FROM photos p
			JOIN photo_tags pt ON pt.photo_id = p.id
			JOIN thumbnails t ON t.photo_id = p.id
			JOIN photo_colors c ON c.photo_id = p.id
			WHERE p.file_path = ? ORDER BY t.size LIMIT 1
		`, path).Scan(&hash, &thumb); err != nil {
			t.Fatal(err)
		}
		return hash, thumb
	}
	oldHash, oldThumb := snapshot()
	checkOriginal := func() {
		t.Helper()
		hash, thumb := snapshot()
		if hash != oldHash || !bytes.Equal(thumb, oldThumb) {
			t.Fatal("failed re-index changed the catalog entry")
		}
	}

	if err := os.WriteFile(path, []byte("broken JPEG"), 0644); err != nil {
		t.Fatal(err)
	}
	index(0, 0, 1)
	checkOriginal()

	writeModifiedTestJPEG(t, path)
	if _, err := db.Exec(`
		CREATE TRIGGER fail_thumbnail BEFORE INSERT ON thumbnails
		BEGIN SELECT RAISE(ABORT, 'test write failure'); END;
	`); err != nil {
		t.Fatal(err)
	}
	index(0, 0, 1)
	checkOriginal()

	if _, err := db.Exec("DROP TRIGGER fail_thumbnail"); err != nil {
		t.Fatal(err)
	}
	index(1, 1, 0)
	hash, thumb := snapshot()
	if hash == oldHash || bytes.Equal(thumb, oldThumb) {
		t.Error("successful re-index did not refresh the photo and thumbnail")
	}
	if count, err := db.GetPhotoCount(); err != nil || count != 1 {
		t.Errorf("GetPhotoCount() = %d, %v, want 1, nil", count, err)
	}
}

// writeModifiedTestJPEG overwrites path with a visually different JPEG so the
// file hash changes.
func writeModifiedTestJPEG(t *testing.T, path string) {
	t.Helper()

	img := image.NewRGBA(image.Rect(0, 0, 120, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 120; x++ {
			img.Set(x, y, color.RGBA{32, uint8(255 - x), uint8(y * 3), 255})
		}
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("Failed to encode JPEG: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0644); err != nil {
		t.Fatalf("Failed to write JPEG: %v", err)
	}
}
