package toolbase

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// The Read image limits follow Claude Code's Read: what every vision API
// accepts and a model sees in full without downscaling again.
const (
	maxImageSide      = 2000
	maxImageBytes     = 512_000
	maxImageDecodeDim = 8000 // refuses decompression bombs before decoding
)

var readImageFitLimits = filesapp.ImageFitLimits{
	MaxBytes:        maxImageBytes,
	MaxSide:         maxImageSide,
	MaxDecodeDim:    maxImageDecodeDim,
	MaxDecodePixels: filesdomain.MaxDecodePixels,
	PassthroughMIMEs: map[string]bool{
		"image/png":  true,
		"image/jpeg": true,
	},
}

var imageExtensions = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true}

// fileExt is the lowercase extension of p, which may be a Windows path.
func fileExt(p string) string { return strings.ToLower(path.Ext(strings.ReplaceAll(p, `\`, "/"))) }

// IsImagePath reports whether a Read of p is an image read: p has an image
// extension, or no extension and image magic bytes.
func IsImagePath(p string, head []byte) bool {
	ext := fileExt(p)
	return imageExtensions[ext] || (ext == "" && kernel.SniffImage(head) != "")
}

// describeContent names what a file that should be an image holds.
func describeContent(data []byte) string {
	head := strings.ToLower(strings.TrimSpace(string(data[:min(len(data), 512)])))
	switch {
	case strings.HasPrefix(head, "<!doctype html"), strings.HasPrefix(head, "<html"):
		return "HTML"
	case strings.HasPrefix(head, "<?xml"), strings.HasPrefix(head, "<svg"):
		return "XML/SVG"
	case strings.HasPrefix(head, "{"), strings.HasPrefix(head, "["):
		return "JSON"
	case bytes.HasPrefix(data, []byte("%PDF")):
		return "PDF"
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		return "ZIP"
	}
	return "bytes " + hex.EncodeToString(data[:min(len(data), 8)])
}

// CheckImage refuses what is not an image Read can take, with the old wording.
func CheckImage(display string, data []byte) error {
	switch {
	case len(data) == 0:
		return fmt.Errorf("image file is empty: %s", display)
	case kernel.SniffImage(data) == "":
		return fmt.Errorf("file has an image extension but its content is not a valid PNG/JPEG/GIF/WebP. Detected: %s",
			describeContent(data))
	}
	return nil
}

// ReadFitError keeps a clean model-facing error string while preserving the
// underlying files/domain cause for callers checking errors.Is / errors.As.
type ReadFitError struct {
	msg   string
	cause error
}

// NewReadFitError constructs a ReadFitError preserving cause.
func NewReadFitError(msg string, cause error) error {
	return &ReadFitError{msg: msg, cause: cause}
}

// MaxImageBytes is the inline Read image byte limit (exported for tests).
const MaxImageBytes = maxImageBytes

func (e *ReadFitError) Error() string { return e.msg }
func (e *ReadFitError) Unwrap() error { return e.cause }

// FitImage delegates image fitting to files/app.FitImage with Read's own
// 2000px / 512KB / 8000px limits and maps its errors to Read's wording.
func FitImage(ctx context.Context, data []byte) (filesapp.FittedImage, error) {
	img, err := filesapp.FitImage(ctx, data, readImageFitLimits)
	if err != nil {
		var pe *filesdomain.ImagePixelsError
		switch {
		case errors.As(err, &pe):
			return filesapp.FittedImage{}, &ReadFitError{
				msg:   fmt.Sprintf("image is %dx%d; the largest Read accepts is %dx%d", pe.Width, pe.Height, maxImageDecodeDim, maxImageDecodeDim),
				cause: err,
			}
		case errors.Is(err, filesdomain.ErrImageDecode):
			return filesapp.FittedImage{}, fmt.Errorf("cannot decode image: %w", err)
		case errors.Is(err, filesdomain.ErrImageIncompressible):
			return filesapp.FittedImage{}, &ReadFitError{
				msg:   errImageIncompressible.Error(),
				cause: errors.Join(errImageIncompressible, err),
			}
		default:
			return filesapp.FittedImage{}, err
		}
	}
	return img, nil
}

var errImageIncompressible = fmt.Errorf("image cannot be compressed under %d bytes", maxImageBytes)

// ImageSummary is the text the model reads beside the image, using EXIF-oriented
// dimensions. A scaled image says how to map coordinates back to the original.
func ImageSummary(p string, img filesapp.FittedImage, size int64) string {
	s := fmt.Sprintf("Read image: %s (%dx%d, %s)", p, img.OrigWidth, img.OrigHeight, FormatBytes(size))
	if img.Width != img.OrigWidth || img.Height != img.OrigHeight {
		s += fmt.Sprintf("\n[Image: original %dx%d, displayed at %dx%d. Multiply coordinates by %.2f to map to original image.]",
			img.OrigWidth, img.OrigHeight, img.Width, img.Height, float64(img.OrigWidth)/float64(img.Width))
	}
	return s
}

// FormatBytes formats a byte count compactly (B, KB, MB).
func FormatBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fKB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%dB", n)
}
