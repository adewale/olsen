package indexer

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"os"

	"github.com/schankst/resize"

	"github.com/adewale/olsen/internal/quality"
	"github.com/adewale/olsen/pkg/models"
)

// GenerateThumbnails generates multiple thumbnail sizes from an image file
// Each thumbnail preserves aspect ratio with longest edge constrained to the specified size
func GenerateThumbnails(filePath string) (map[models.ThumbnailSize][]byte, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open file: %w", err)
	}
	defer file.Close()

	// Decode image
	img, _, err := image.Decode(file)
	if err != nil {
		return nil, fmt.Errorf("failed to decode image: %w", err)
	}

	return encodeThumbnails(img, false)
}

// GenerateThumbnailsFromImage generates thumbnails from an already-decoded image
func GenerateThumbnailsFromImage(img image.Image) (map[models.ThumbnailSize][]byte, error) {
	return encodeThumbnails(img, true)
}

func encodeThumbnails(img image.Image, colorJPEG bool) (map[models.ThumbnailSize][]byte, error) {
	thumbnails := make(map[models.ThumbnailSize][]byte)

	sizes := []struct {
		name         models.ThumbnailSize
		maxDimension uint
	}{
		{models.ThumbnailTiny, 64},
		{models.ThumbnailSmall, 256},
		{models.ThumbnailMedium, 512},
		{models.ThumbnailLarge, 1024},
	}

	for _, size := range sizes {
		thumb, err := quality.ResizeLongEdge(img, size.maxDimension, resize.Lanczos3)
		if err != nil {
			return nil, fmt.Errorf("resize thumbnail %s: %w", size.name, err)
		}

		// Preserve the decoded-image API's three-component JPEG output.
		encodableThumb := thumb
		if grayImg, ok := thumb.(*image.Gray); ok && colorJPEG {
			rgba := image.NewRGBA(grayImg.Bounds())
			for y := grayImg.Bounds().Min.Y; y < grayImg.Bounds().Max.Y; y++ {
				for x := grayImg.Bounds().Min.X; x < grayImg.Bounds().Max.X; x++ {
					rgba.Set(x, y, grayImg.GrayAt(x, y))
				}
			}
			encodableThumb = rgba
		}

		// Encode as JPEG with quality 85
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, encodableThumb, &jpeg.Options{Quality: 85}); err != nil {
			return nil, fmt.Errorf("failed to encode thumbnail %s: %w", size.name, err)
		}

		thumbnails[size.name] = buf.Bytes()
	}

	return thumbnails, nil
}
