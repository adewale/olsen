package indexer

import (
	"errors"
	"fmt"
	"image"
	"image/draw"
	"math/bits"
	"strconv"

	"github.com/corona10/goimagehash/etcs"
	"github.com/corona10/goimagehash/transforms"
	"github.com/schankst/resize"
)

// ComputePerceptualHash preserves the goimagehash v1.1.0 catalog format.
// Use its transform packages directly because PerceptionHash hardcodes
// the archived resizer. Sampling, coefficient order and ties affect the bits.
func ComputePerceptualHash(img image.Image) (string, error) {
	sample, err := resize.ResizeE(64, 64, img, resize.Bilinear)
	if err != nil {
		return "", fmt.Errorf("resize for perceptual hash: %w", err)
	}
	if sample.Bounds().Empty() {
		return "", errors.New("cannot hash an empty image")
	}
	// A 64×64 subimage passes through ResizeE unchanged. Rgb2GrayFast
	// always reads from (0, 0), regardless of the image's actual origin.
	if sample.Bounds().Min != (image.Point{}) {
		aligned := image.NewRGBA64(image.Rect(0, 0, 64, 64))
		draw.Draw(aligned, aligned.Bounds(), sample, sample.Bounds().Min, draw.Src)
		sample = aligned
	}

	pixels := make([]float64, 64*64)
	transforms.Rgb2GrayFast(sample, &pixels)
	transforms.DCT2DFast64(&pixels)
	low := transforms.FlattenPixelsFast64(pixels, 8, 8)
	median := etcs.MedianOfPixelsFast64(low)
	var hash uint64
	for _, coefficient := range low {
		hash <<= 1
		if coefficient > median {
			hash |= 1
		}
	}
	return fmt.Sprintf("p:%016x", hash), nil
}

func parsePerceptualHash(s string) (uint64, error) {
	if len(s) != 18 || s[:2] != "p:" {
		return 0, errors.New("expected p: followed by 16 hexadecimal digits")
	}
	return strconv.ParseUint(s[2:], 16, 64)
}

// HammingDistance counts the differing bits between two catalog pHashes.
func HammingDistance(hash1, hash2 string) (int, error) {
	a, err := parsePerceptualHash(hash1)
	if err != nil {
		return 0, fmt.Errorf("failed to parse hash1: %w", err)
	}
	b, err := parsePerceptualHash(hash2)
	if err != nil {
		return 0, fmt.Errorf("failed to parse hash2: %w", err)
	}
	return bits.OnesCount64(a ^ b), nil
}

// AreSimilar checks if two images are similar based on their perceptual hashes
// threshold defines the maximum Hamming distance for similarity
// Common thresholds:
//
//	0-5: Identical/near-identical
//	6-10: Very similar
//	11-15: Similar (burst variations)
//	16-20: Somewhat similar
//	21+: Different
func AreSimilar(hash1, hash2 string, threshold int) (bool, error) {
	distance, err := HammingDistance(hash1, hash2)
	if err != nil {
		return false, err
	}
	return distance <= threshold, nil
}
