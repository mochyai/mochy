package media

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/model/app/control"
)

// ImageUndeliverableReason classifies why an image could not be delivered to
// the model.
type ImageUndeliverableReason string

const (
	ImageReasonTooLarge       ImageUndeliverableReason = "too_large"
	ImageReasonPixelsTooLarge ImageUndeliverableReason = "pixels_too_large"
	ImageReasonDecodeFailed   ImageUndeliverableReason = "decode_failed"
	ImageReasonIncompressible ImageUndeliverableReason = "incompressible"
	ImageReasonNotFound       ImageUndeliverableReason = "not_found"
	ImageReasonForbidden      ImageUndeliverableReason = "forbidden"
	ImageReasonReadFailed     ImageUndeliverableReason = "read_failed"
)

// ImageUndeliverable reports an image that could not be delivered to the model.
// It carries no blob key so internal storage keys never surface in user-facing
// errors.
type ImageUndeliverable struct {
	Index  int
	Reason ImageUndeliverableReason
	Size   int64
	Limit  int64
	MaxDim int
	// Width and Height are the image's when its pixels are over the limit.
	Width, Height int
}

func (e *ImageUndeliverable) Error() string {
	prefix := "图片"
	if e.Index > 0 {
		prefix = fmt.Sprintf("第 %d 张图片", e.Index)
	}
	switch e.Reason {
	case ImageReasonTooLarge:
		if e.Size > 0 && e.Limit > 0 {
			return fmt.Sprintf("%s无法发送给模型：大小 %s 超过上限 %s", prefix, formatImageSize(e.Size), formatImageSize(e.Limit))
		}
		if e.Limit > 0 {
			return fmt.Sprintf("%s无法发送给模型：大小超过上限 %s", prefix, formatImageSize(e.Limit))
		}
		return fmt.Sprintf("%s无法发送给模型：文件过大", prefix)
	case ImageReasonPixelsTooLarge:
		if e.MaxDim > 0 {
			return fmt.Sprintf("%s无法发送给模型：图片边长超过解码上限（%dpx）", prefix, e.MaxDim)
		}
		if e.Limit > 0 {
			return fmt.Sprintf("%s无法发送给模型：像素尺寸超过解码上限（%d 万像素）", prefix, e.Limit/10_000)
		}
		return fmt.Sprintf("%s无法发送给模型：像素尺寸超过解码上限", prefix)
	case ImageReasonDecodeFailed:
		return fmt.Sprintf("%s无法发送给模型：图片内容损坏或格式无法解码", prefix)
	case ImageReasonIncompressible:
		if e.Limit > 0 {
			return fmt.Sprintf("%s无法发送给模型：压缩后仍超过上限 %s", prefix, formatImageSize(e.Limit))
		}
		return fmt.Sprintf("%s无法发送给模型：无法压缩至限制大小内", prefix)
	case ImageReasonNotFound:
		return fmt.Sprintf("%s无法发送给模型：图片文件已缺失或被删除", prefix)
	case ImageReasonForbidden:
		return fmt.Sprintf("%s无法发送给模型：无权限读取该图片", prefix)
	default:
		return fmt.Sprintf("%s无法发送给模型：读取图片失败", prefix)
	}
}

func formatImageSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// WrapImageUndeliverable is the error that fails a call on image index,
// which could not be delivered for err: err itself when the call was
// cancelled, else what classifyImage makes of it.
func WrapImageUndeliverable(ctx context.Context, index int, maxBytes int64, err error) error {
	if ctx.Err() != nil {
		return err
	}
	out := classifyImage(index, maxBytes, err)
	slog.WarnContext(ctx, "model: image undeliverable", "index", index, "reason", out.Reason, "err", err)
	return out
}

// classifyImage says why image index could not be delivered for err, the
// files error reading or fitting it gave; maxBytes is the inline limit it
// was fitted to. It is the one classification of image failures, whether
// they fail the call or leave the image out (omitted).
func classifyImage(index int, maxBytes int64, err error) *ImageUndeliverable {
	if existing, ok := errors.AsType[*ImageUndeliverable](err); ok {
		return existing
	}
	var tooLarge *filesdomain.ImageTooLargeError
	var pixelsErr *filesdomain.ImagePixelsError
	switch {
	case errors.As(err, &tooLarge):
		return &ImageUndeliverable{Index: index, Reason: ImageReasonTooLarge, Size: tooLarge.Size, Limit: tooLarge.Limit}
	case errors.Is(err, filesdomain.ErrTooLarge):
		return &ImageUndeliverable{Index: index, Reason: ImageReasonTooLarge, Limit: filesdomain.MaxFitSourceBytes}
	case errors.As(err, &pixelsErr):
		return &ImageUndeliverable{Index: index, Reason: ImageReasonPixelsTooLarge, Limit: pixelsErr.Limit, MaxDim: pixelsErr.MaxDim,
			Width: pixelsErr.Width, Height: pixelsErr.Height}
	case errors.Is(err, filesdomain.ErrImagePixelsTooLarge):
		return &ImageUndeliverable{Index: index, Reason: ImageReasonPixelsTooLarge, Limit: filesdomain.MaxDecodePixels}
	case errors.Is(err, filesdomain.ErrImageDecode), errors.Is(err, filesdomain.ErrMediaUnsupported):
		return &ImageUndeliverable{Index: index, Reason: ImageReasonDecodeFailed}
	case errors.Is(err, filesdomain.ErrImageIncompressible):
		return &ImageUndeliverable{Index: index, Reason: ImageReasonIncompressible, Limit: maxBytes}
	case errors.Is(err, filesdomain.ErrNotFound), errors.Is(err, control.ErrNotFound):
		return &ImageUndeliverable{Index: index, Reason: ImageReasonNotFound}
	case errors.Is(err, filesdomain.ErrForbiddenKey):
		return &ImageUndeliverable{Index: index, Reason: ImageReasonForbidden}
	}
	return &ImageUndeliverable{Index: index, Reason: ImageReasonReadFailed}
}

// omitted says, in the note that takes the image's place when the call
// leaves it out, why it could not be delivered.
func (e *ImageUndeliverable) omitted() string {
	switch e.Reason {
	case ImageReasonTooLarge:
		if e.Limit > 0 {
			return fmt.Sprintf("exceeds %s inline image limit", formatImageSize(e.Limit))
		}
		return "exceeds inline image size limit"
	case ImageReasonPixelsTooLarge:
		switch {
		case e.Width == 0:
			return "exceeds inline pixel limit"
		case e.MaxDim > 0:
			return fmt.Sprintf("dimensions %dx%d exceed %dpx inline limit", e.Width, e.Height, e.MaxDim)
		}
		return fmt.Sprintf("dimensions %dx%d exceed inline pixel limit", e.Width, e.Height)
	case ImageReasonIncompressible:
		return "could not be compressed within inline byte limit"
	case ImageReasonNotFound, ImageReasonForbidden:
		return "image file is no longer available"
	case ImageReasonDecodeFailed:
		return "could not be decoded"
	}
	return "could not be loaded"
}
