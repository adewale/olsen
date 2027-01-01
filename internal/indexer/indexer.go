// Package indexer implements the core photo indexing engine with concurrent processing.
//
// It extracts EXIF metadata, generates aspect-ratio-preserving thumbnails, analyzes
// color palettes, computes perceptual hashes, and infers additional metadata like
// time of day and season. The engine uses a worker pool pattern for parallel file
// processing and guarantees read-only access to photo files.
package indexer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/adewale/olsen/internal/database"
	"github.com/adewale/olsen/internal/quality"
	"github.com/adewale/olsen/pkg/models"
)

// Processing limits to prevent resource exhaustion
const (
	maxImagePixels         = 100_000_000       // 100 megapixels
	maxFileSizeBytes       = 500 * 1024 * 1024 // 500 MiB
	fileProcessingTimeout  = 60 * time.Second  // Timeout per file
	estimatedBytesPerPhoto = 250 * 1024        // 250KB estimate for database (metadata + thumbnails + colors)
)

// ProgressCallback is called with progress updates
type ProgressCallback func(processed, total int)

// Engine is the main indexer engine
type Engine struct {
	db               *database.DB
	workerCount      int
	stats            models.IndexStats
	mu               sync.Mutex
	running          bool
	sourceRoot       string
	progressCallback ProgressCallback
	perfTracking     bool
	perfStats        []models.PerfStats
	perfSummary      models.PerfSummary
	qualityConfig    quality.ThumbnailConfig
	qualityLogger    *quality.Logger
	artifactManager  *quality.ArtifactManager
}

// NewEngine creates a new indexer engine
func NewEngine(db *database.DB, workerCount int) *Engine {
	if workerCount <= 0 {
		workerCount = 4
	}

	// Initialize quality configuration from environment variables
	qualityConfig := quality.DefaultThumbnailConfig()

	// Check for QA sampling environment variable
	qaSampleRate := os.Getenv("THUMB_QA_SAMPLE")
	if qaSampleRate != "" {
		var rate float64
		if _, err := fmt.Sscanf(qaSampleRate, "%f", &rate); err == nil {
			qualityConfig.QASample = rate
			log.Printf("Quality sampling enabled: %.1f%%", rate*100)
		}
	}

	// Check for QA directory
	qaDir := os.Getenv("THUMB_QA_DIR")
	if qaDir != "" {
		qualityConfig.QADir = qaDir
	}

	// Check for disable artifacts flag
	if os.Getenv("THUMB_QA_DISABLE_ARTIFACTS") == "1" {
		qualityConfig.QADisableArtifacts = true
	}

	// Initialize quality logger
	logPath := os.Getenv("THUMB_LOG_PATH")
	qualityLogger, err := quality.NewLogger(logPath)
	if err != nil {
		log.Printf("Warning: Failed to initialize quality logger: %v", err)
	}

	// Initialize artifact manager
	artifactManager, err := quality.NewArtifactManager(
		qualityConfig.QADir,
		qualityConfig.QASample > 0 && !qualityConfig.QADisableArtifacts,
	)
	if err != nil {
		log.Printf("Warning: Failed to initialize artifact manager: %v", err)
	}

	return &Engine{
		db:              db,
		workerCount:     workerCount,
		qualityConfig:   qualityConfig,
		qualityLogger:   qualityLogger,
		artifactManager: artifactManager,
		stats: models.IndexStats{
			StartTime: time.Now(),
		},
	}
}

// SetProgressCallback sets the progress callback function
func (e *Engine) SetProgressCallback(callback ProgressCallback) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.progressCallback = callback
}

// EnablePerfTracking enables detailed performance tracking
func (e *Engine) EnablePerfTracking() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.perfTracking = true
	e.perfStats = make([]models.PerfStats, 0)
}

// IndexDirectory recursively indexes all DNG files in a directory
func (e *Engine) IndexDirectory(rootPath string) error {
	return e.IndexDirectoryContext(context.Background(), rootPath)
}

// IndexDirectoryContext recursively indexes all supported files in a
// directory. Each run has its own stats. A canceled run waits for the workers
// to stop at stage boundaries or finish a commit in progress, then returns
// ctx.Err(). The same engine can be reused after the run returns.
func (e *Engine) IndexDirectoryContext(ctx context.Context, rootPath string) error {
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return fmt.Errorf("indexing is already in progress")
	}
	e.running = true
	e.sourceRoot = rootPath
	e.stats = models.IndexStats{StartTime: time.Now()}
	e.perfStats = nil
	e.perfSummary = models.PerfSummary{}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.stats.EndTime = time.Now()
		e.running = false
		e.mu.Unlock()
	}()

	if err := ctx.Err(); err != nil {
		return err
	}
	log.Printf("Starting indexing of %s with %d workers\n", rootPath, e.workerCount)

	files, err := e.findDNGFilesContext(ctx, rootPath)
	if err != nil {
		return fmt.Errorf("failed to find photos: %w", err)
	}

	e.mu.Lock()
	e.stats.FilesFound = len(files)
	e.mu.Unlock()

	log.Printf("Found %d photos\n", len(files))

	if len(files) == 0 {
		return ctx.Err()
	}

	// Check disk space before starting
	estimatedSize := uint64(len(files)) * estimatedBytesPerPhoto
	dbPath := e.db.GetPath()
	if err := checkDiskSpace(dbPath, estimatedSize); err != nil {
		return err
	}

	// Create work channel and worker pool
	workChan := make(chan string, 100)
	var wg sync.WaitGroup

	// Start workers
	for i := 0; i < e.workerCount; i++ {
		wg.Add(1)
		go e.worker(ctx, i, workChan, &wg)
	}

	// Send work to workers, stopping early if cancelled
feed:
	for _, file := range files {
		select {
		case workChan <- file:
		case <-ctx.Done():
			break feed
		}
	}
	close(workChan)

	// Wait for all workers to finish
	wg.Wait()

	if err := ctx.Err(); err != nil {
		log.Printf("Indexing interrupted: %v", err)
		return err
	}

	// Print summary
	log.Printf("\nIndexing complete!")
	log.Printf("  Files found: %d\n", e.stats.FilesFound)
	log.Printf("  Files processed: %d\n", e.stats.FilesProcessed)
	log.Printf("  Files skipped: %d\n", e.stats.FilesSkipped)
	log.Printf("  Files updated: %d\n", e.stats.FilesUpdated)
	log.Printf("  Files failed: %d\n", e.stats.FilesFailed)
	log.Printf("  Thumbnails generated: %d\n", e.stats.ThumbnailsGenerated)
	log.Printf("  Duration: %v\n", e.stats.Duration())
	log.Printf("  Rate: %.2f photos/second\n", e.stats.PhotosPerSecond())

	return nil
}

// worker processes files from the work channel
func (e *Engine) worker(ctx context.Context, id int, workChan <-chan string, wg *sync.WaitGroup) {
	defer wg.Done()

	for filePath := range workChan {
		// Drain remaining work without processing once cancelled
		if ctx.Err() != nil {
			continue
		}

		// Process file with timeout
		perfStats, err := e.processFileWithTimeout(ctx, filePath)
		if err != nil && ctx.Err() != nil {
			continue // interrupted, not a real failure
		}
		if err != nil {
			log.Printf("Worker %d: Failed to process %s: %v\n", id, filePath, err)
		}

		e.mu.Lock()
		if err != nil {
			e.stats.FilesFailed++
			if e.perfTracking {
				perfStats.Error = err.Error()
				e.perfStats = append(e.perfStats, perfStats)
				e.perfSummary.TotalPhotos++
				e.perfSummary.FailedPhotos++
			}
		} else {
			if perfStats.WasSkipped {
				e.stats.FilesSkipped++
			} else {
				e.stats.FilesProcessed++
			}
			if perfStats.WasUpdated {
				e.stats.FilesUpdated++
			}
			if e.perfTracking {
				e.perfStats = append(e.perfStats, perfStats)
				e.updatePerfSummary(perfStats)
			}
		}

		// Progress covers every file with a final disposition
		// (processed, skipped, or failed).
		done := e.stats.FilesProcessed + e.stats.FilesSkipped + e.stats.FilesFailed
		total := e.stats.FilesFound
		callback := e.progressCallback

		// Report progress every 100 files (legacy logging)
		if done%100 == 0 {
			log.Printf("Progress: %d/%d files processed (%.1f%%)\n",
				done, total, float64(done)/float64(total)*100)
		}
		e.mu.Unlock()

		// Call progress callback if set
		if callback != nil {
			callback(done, total)
		}
	}
}

// processFileWithTimeout requests cancellation at the deadline. Keep the
// work on the worker itself so it cannot outlive wg.Wait or report a timeout
// while SQLite finishes a successful commit.
func (e *Engine) processFileWithTimeout(ctx context.Context, filePath string) (models.PerfStats, error) {
	ctx, cancel := context.WithTimeout(ctx, fileProcessingTimeout)
	defer cancel()
	return e.processFile(ctx, filePath)
}

// processFile retries a replaced source or a concurrent catalog write from
// scratch. A continuously changing input must not monopolize a worker.
func (e *Engine) processFile(ctx context.Context, filePath string) (models.PerfStats, error) {
	const maxAttempts = 3
	startTime := time.Now()
	for attempt := 1; ; attempt++ {
		perf, err := e.processFileAttempt(ctx, filePath)
		if !errors.Is(err, database.ErrPhotoChanged) || attempt == maxAttempts {
			perf.TotalTime = time.Since(startTime)
			return perf, err
		}
	}
}

func (e *Engine) processFileAttempt(ctx context.Context, filePath string) (models.PerfStats, error) {
	perf := models.PerfStats{FilePath: filePath}
	// Observe the catalog before opening the source. A writer that commits
	// at any later stage invalidates our entire attempt.
	seen, err := e.db.GetPhotoState(ctx, filePath)
	if err != nil {
		return perf, fmt.Errorf("failed to read photo state: %w", err)
	}
	hashStart := time.Now()
	src, err := readPhotoSource(filePath, seen)
	perf.HashTime = time.Since(hashStart)
	if err != nil {
		return perf, fmt.Errorf("failed to read photo: %w", err)
	}
	perf.FileSize = src.info.Size()
	if err := ctx.Err(); err != nil {
		return perf, err
	}
	if src.unchanged {
		perf.WasSkipped = true
		return perf, nil
	}

	ext := strings.ToLower(filepath.Ext(filePath))
	isRawFile := ext == ".dng" || ext == ".cr2" || ext == ".nef" || ext == ".raf" || ext == ".arw"
	var img image.Image

	metadataStart := time.Now()
	var metadata *models.PhotoMetadata
	if len(src.data) > 0 {
		metadata, _ = extractMetadata(filePath, src.info, src.data)
	}
	if metadata == nil {
		metadata = &models.PhotoMetadata{
			FilePath:     filePath,
			FileSize:     src.info.Size(),
			LastModified: src.info.ModTime(),
			IndexedAt:    time.Now(),
		}
	}
	metadata.FileHash = src.hash
	perf.MetadataTime = time.Since(metadataStart)

	save := func(reason string) (models.PerfStats, error) {
		if err := ctx.Err(); err != nil {
			return perf, err
		}
		if err := src.validate(filePath); err != nil {
			return perf, err
		}
		dbStart := time.Now()
		if err := e.db.SaveIndexedPhoto(ctx, metadata, seen, reason); err != nil {
			return perf, fmt.Errorf("failed to save photo: %w", err)
		}
		perf.WasUpdated = seen.ID != 0
		perf.DatabaseTime = time.Since(dbStart)
		if metadata.PerceptualHash != "" {
			e.mu.Lock()
			e.stats.ThumbnailsGenerated += len(metadata.Thumbnails)
			e.stats.HashesComputed++
			e.mu.Unlock()
		}
		return perf, nil
	}

	// Check file size limits before decoding
	if metadata.FileSize > maxFileSizeBytes {
		log.Printf("⚠️  Indexing file stats and hash only for %s (%.1f MiB exceeds %.1f MiB limit)",
			filepath.Base(filePath),
			float64(metadata.FileSize)/1024/1024,
			float64(maxFileSizeBytes)/1024/1024)

		return save(database.PreviewFileSize)
	}

	// Check image dimensions if available (after EXIF extraction)
	if metadata.Width > 0 && metadata.Height > 0 {
		pixels := int64(metadata.Width) * int64(metadata.Height)
		if pixels > maxImagePixels {
			log.Printf("⚠️  Skipping oversized image: %s (%dx%d = %.1f MP exceeds %.0f MP limit)",
				filepath.Base(filePath),
				metadata.Width, metadata.Height,
				float64(pixels)/1_000_000,
				float64(maxImagePixels)/1_000_000)

			return save(database.PreviewDimensions)
		}
	}

	// Image decoding
	decodeStart := time.Now()

	if err := ctx.Err(); err != nil {
		return perf, err
	}

	if isRawFile && IsRawSupported() {
		img, err = decodeRawSnapshot(ctx, e.sourceRoot, filePath, src.data)
		if err != nil {
			return perf, fmt.Errorf("failed to decode RAW snapshot: %w", err)
		}
	}

	if img == nil {
		// Guard the decode with a cheap header-only dimension check. The
		// EXIF-based megapixel check above only works when EXIF dimensions
		// are present; without this a crafted or EXIF-less image could force
		// an arbitrarily large allocation.
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(src.data)); err == nil {
			pixels := int64(cfg.Width) * int64(cfg.Height)
			if pixels > maxImagePixels {
				log.Printf("⚠️  Skipping oversized image: %s (%dx%d = %.1f MP exceeds %.0f MP limit)",
					filepath.Base(filePath),
					cfg.Width, cfg.Height,
					float64(pixels)/1_000_000,
					float64(maxImagePixels)/1_000_000)

				return save(database.PreviewDimensions)
			}
		}
		var decodeErr error
		img, _, decodeErr = image.Decode(bytes.NewReader(src.data))
		if decodeErr != nil {
			// For RAW files that can't be decoded, we can still store metadata
			if isRawFile {
				log.Printf("RAW file %s indexed with metadata only (no thumbnail)", filepath.Base(filePath))
				perf.ImageDecodeTime = time.Since(decodeStart)

				if !IsRawSupported() {
					return save(database.PreviewRawUnavailable)
				}
				return save(database.PreviewDecodeFailed)
			}
			return perf, fmt.Errorf("failed to decode image: %w", decodeErr)
		}
	}
	// The save closure still needs the file identity, but no longer needs
	// to retain the encoded bytes while generating derivatives.
	src.data = nil
	perf.ImageDecodeTime = time.Since(decodeStart)

	// Backfill dimensions from the decoded image when EXIF lacked them
	if metadata.Width == 0 || metadata.Height == 0 {
		metadata.Width = img.Bounds().Dx()
		metadata.Height = img.Bounds().Dy()
	}

	if err := ctx.Err(); err != nil {
		return perf, err
	}

	// Generate thumbnails with quality instrumentation
	thumbnailStart := time.Now()

	// Prepare image metadata for quality pipeline
	imgMeta := quality.ImageMetadata{
		FilePath:      filePath,
		Orientation:   metadata.Orientation,
		ColorSpace:    metadata.ColourSpace,
		HasICCProfile: false, // TODO: Detect ICC profiles
		Width:         img.Bounds().Dx(),
		Height:        img.Bounds().Dy(),
	}

	// Generate thumbnails with diagnostics
	thumbnails, diag, err := quality.GenerateThumbnailsWithDiag(ctx, img, imgMeta, e.qualityConfig)
	if err != nil {
		return perf, fmt.Errorf("failed to generate thumbnails: %w", err)
	}

	// If no thumbnails were generated (e.g., image too small, upscaling prevented),
	// store the original image as the tiny thumbnail
	if len(thumbnails) == 0 {
		log.Printf("No thumbnails generated for %s (image too small), storing original as TINY thumbnail", filepath.Base(filePath))
		// Encode original image as JPEG
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
			return perf, fmt.Errorf("failed to encode original as thumbnail: %w", err)
		}
		thumbnails = map[models.ThumbnailSize][]byte{
			models.ThumbnailTiny: buf.Bytes(),
		}
	}

	if err := ctx.Err(); err != nil {
		return perf, err
	}
	metadata.Thumbnails = thumbnails
	perf.ThumbnailTime = time.Since(thumbnailStart)

	// Extract color palette from the smallest available thumbnail for efficiency
	colorStart := time.Now()

	// Find the smallest available thumbnail (in case some were skipped due to upscaling)
	var thumbData []byte
	for _, size := range []models.ThumbnailSize{models.ThumbnailTiny, models.ThumbnailSmall, models.ThumbnailMedium, models.ThumbnailLarge} {
		if data, ok := thumbnails[size]; ok && len(data) > 0 {
			thumbData = data
			break
		}
	}

	var thumbImg image.Image
	if len(thumbData) == 0 {
		// No thumbnails available, use original image for color extraction and perceptual hash
		thumbImg = img
		colours, err := ExtractColourPalette(img, 5)
		if err != nil {
			return perf, fmt.Errorf("failed to extract colours from original image: %w", err)
		}
		metadata.DominantColours = colours
	} else {
		// Decode thumbnail for color extraction
		var err error
		thumbImg, _, err = image.Decode(bytes.NewReader(thumbData))
		if err != nil {
			return perf, fmt.Errorf("failed to decode thumbnail for color extraction: %w", err)
		}

		colours, err := ExtractColourPalette(thumbImg, 5)
		if err != nil {
			return perf, fmt.Errorf("failed to extract colours: %w", err)
		}
		metadata.DominantColours = colours
	}
	perf.ColorTime = time.Since(colorStart)

	// Compute perceptual hash
	phashStart := time.Now()
	phash, err := ComputePerceptualHash(thumbImg)
	if err != nil {
		return perf, fmt.Errorf("failed to compute perceptual hash: %w", err)
	}
	metadata.PerceptualHash = phash
	perf.PerceptualHashTime = time.Since(phashStart)

	// Infer metadata
	inferStart := time.Now()
	InferMetadata(metadata)
	perf.InferenceTime = time.Since(inferStart)

	// Emit QA for the committed snapshot only. A concurrent edit can force
	// this entire attempt to be discarded and retried.
	perf, err = save("")
	if err != nil {
		return perf, err
	}
	// Log diagnostics if logger is enabled
	if e.qualityLogger != nil {
		if err := e.qualityLogger.Log(diag); err != nil {
			log.Printf("Warning: Failed to log quality diagnostics: %v", err)
		}
	}

	if diag.Sample != nil && e.artifactManager != nil {
		if err := e.artifactManager.SaveArtifacts(diag.ImgID, diag.Sample, diag); err != nil {
			log.Printf("Warning: Failed to save quality artifacts: %v", err)
		}
	}

	// Log warnings to stderr if any
	if len(diag.Warnings) > 0 {
		quality.LogToStderr(diag)
	}

	return perf, nil
}

// findDNGFiles recursively finds all supported image files in a directory
// Supports: DNG, JPEG, JPG, BMP
func (e *Engine) findDNGFiles(rootPath string) ([]string, error) {
	return e.findDNGFilesContext(context.Background(), rootPath)
}

func (e *Engine) findDNGFilesContext(ctx context.Context, rootPath string) ([]string, error) {
	var files []string

	supportedExts := map[string]bool{
		".dng":  true,
		".jpg":  true,
		".jpeg": true,
		".bmp":  true,
	}

	err := filepath.Walk(rootPath, func(path string, info os.FileInfo, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if path == rootPath {
				return err
			}
			// Log and continue: one unreadable directory must not abort
			// indexing of an entire library.
			log.Printf("⚠️  Skipping %s: %v", path, err)
			if info != nil && info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		if info.IsDir() || !supportedExts[strings.ToLower(filepath.Ext(path))] {
			return nil
		}
		// Walk uses Lstat. Keep links to regular photos, but skip pipes,
		// devices and links to directories.
		if info.Mode()&os.ModeSymlink != 0 {
			info, err = os.Stat(path)
			if err != nil {
				log.Printf("⚠️  Skipping %s: %v", path, err)
				return nil
			}
		}
		if info.Mode().IsRegular() {
			files = append(files, path)
		}

		return nil
	})

	if err != nil {
		return nil, err
	}

	return files, nil
}

// calculateFileHash calculates SHA-256 hash of a file
func calculateFileHash(filePath string) (string, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer file.Close()

	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}

	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

// GetStats returns the current indexing statistics
func (e *Engine) GetStats() models.IndexStats {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stats
}

// GetPerfStats returns the collected performance statistics
func (e *Engine) GetPerfStats() []models.PerfStats {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.perfStats
}

// GetPerfSummary returns the aggregate performance summary
func (e *Engine) GetPerfSummary() models.PerfSummary {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.perfSummary
}

// Close closes the engine and any associated resources
func (e *Engine) Close() error {
	if e.qualityLogger != nil {
		return e.qualityLogger.Close()
	}
	return nil
}

// updatePerfSummary updates the running performance summary (must be called with lock held)
func (e *Engine) updatePerfSummary(perf models.PerfStats) {
	e.perfSummary.TotalPhotos++

	if perf.WasSkipped {
		e.perfSummary.SkippedPhotos++
		return // Don't include skipped files in processing stats
	}

	if perf.WasUpdated {
		e.perfSummary.UpdatedPhotos++
	}

	e.perfSummary.ProcessedPhotos++

	// Add to totals
	e.perfSummary.TotalTime += perf.TotalTime
	e.perfSummary.HashTime += perf.HashTime
	e.perfSummary.MetadataTime += perf.MetadataTime
	e.perfSummary.ImageDecodeTime += perf.ImageDecodeTime
	e.perfSummary.ThumbnailTime += perf.ThumbnailTime
	e.perfSummary.ColorTime += perf.ColorTime
	e.perfSummary.PerceptualHashTime += perf.PerceptualHashTime
	e.perfSummary.InferenceTime += perf.InferenceTime
	e.perfSummary.DatabaseTime += perf.DatabaseTime
	e.perfSummary.TotalBytes += perf.FileSize

	// Calculate running averages (only for processed photos)
	n := float64(e.perfSummary.ProcessedPhotos)
	e.perfSummary.AvgTotalMs = float64(e.perfSummary.TotalTime.Milliseconds()) / n
	e.perfSummary.AvgHashMs = float64(e.perfSummary.HashTime.Milliseconds()) / n
	e.perfSummary.AvgMetadataMs = float64(e.perfSummary.MetadataTime.Milliseconds()) / n
	e.perfSummary.AvgImageDecodeMs = float64(e.perfSummary.ImageDecodeTime.Milliseconds()) / n
	e.perfSummary.AvgThumbnailMs = float64(e.perfSummary.ThumbnailTime.Milliseconds()) / n
	e.perfSummary.AvgColorMs = float64(e.perfSummary.ColorTime.Milliseconds()) / n
	e.perfSummary.AvgPerceptualHashMs = float64(e.perfSummary.PerceptualHashTime.Milliseconds()) / n
	e.perfSummary.AvgInferenceMs = float64(e.perfSummary.InferenceTime.Milliseconds()) / n
	e.perfSummary.AvgDatabaseMs = float64(e.perfSummary.DatabaseTime.Milliseconds()) / n

	// Calculate throughput (MB/s)
	if e.perfSummary.TotalTime > 0 {
		totalMB := float64(e.perfSummary.TotalBytes) / (1024 * 1024)
		totalSec := e.perfSummary.TotalTime.Seconds()
		e.perfSummary.AvgThroughputMBps = totalMB / totalSec
	}
}

// checkDiskSpace checks if there's sufficient disk space for indexing
func checkDiskSpace(dbPath string, estimatedBytes uint64) error {
	available, err := availableDiskSpace(filepath.Dir(dbPath))
	if err != nil {
		return fmt.Errorf("failed to check disk space: %w", err)
	}
	if available == 0 {
		// Platform without a disk space probe; skip the pre-flight check.
		return nil
	}

	// Need 20% safety margin
	needed := uint64(float64(estimatedBytes) * 1.2)

	if available < needed {
		return fmt.Errorf("insufficient disk space: need %.1f GB, have %.1f GB available",
			float64(needed)/(1024*1024*1024),
			float64(available)/(1024*1024*1024))
	}

	log.Printf("Disk space check: %.1f GB needed, %.1f GB available ✓",
		float64(needed)/(1024*1024*1024),
		float64(available)/(1024*1024*1024))

	return nil
}
