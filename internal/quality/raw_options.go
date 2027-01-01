//go:build cgo && (use_seppedelanghe_libraw || benchmark_libraw)

package quality

import golibraw "github.com/seppedelanghe/go-libraw"

// RawOptions starts with LibRaw's processing defaults. A partial struct
// literal zeros brightness and gamma and can produce an all-black image.
func RawOptions() golibraw.ProcessorOptions {
	opts := golibraw.NewProcessorOptions()
	opts.UserQual = 3 // AHD demosaicing
	opts.OutputBps = 8
	opts.OutputColor = golibraw.SRGB
	opts.UseCameraWb = true
	opts.UserFlip = 0 // Thumbnail generation applies EXIF orientation.
	return opts
}
