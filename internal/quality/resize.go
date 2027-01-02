package quality

import (
	"fmt"
	"image"

	"github.com/schankst/resize"
)

// ResizeLongEdge fits an image to the requested long edge, including when
// the shorter edge would round below one pixel. Callers decide on upscaling.
func ResizeLongEdge(src image.Image, edge uint, filter resize.InterpolationFunction) (image.Image, error) {
	if src == nil || src.Bounds().Empty() || edge == 0 {
		return nil, fmt.Errorf("resize requires a nonempty image and a positive target size")
	}
	if src.Bounds().Dx() > src.Bounds().Dy() {
		return resize.ResizeE(edge, 0, src, filter)
	}
	return resize.ResizeE(0, edge, src, filter)
}

func filterName(f resize.InterpolationFunction) string {
	switch f {
	case resize.Bilinear:
		return "Bilinear"
	case resize.Bicubic:
		return "Bicubic"
	case resize.MitchellNetravali:
		return "Mitchell-Netravali"
	case resize.Lanczos2:
		return "Lanczos2"
	case resize.Lanczos3:
		return "Lanczos3"
	default:
		return "NearestNeighbor"
	}
}
