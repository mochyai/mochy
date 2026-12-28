package fstool

import (
	"bytes"
	"context"
	"fmt"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
)

// fitAndStoreImage fits raw to the limits and stores it through files
// before it is returned, so the model, the display and the store hold the
// same compressed copy. The result is the summary text and the image as a
// blob reference.
func fitAndStoreImage(ctx context.Context, images toolbase.ImageStore, owner kernel.OwnerID, display string, raw []byte) (fileOutput, error) {
	if err := toolbase.CheckImage(display, raw); err != nil {
		return fileOutput{}, err
	}
	img, err := toolbase.FitImage(ctx, raw)
	if err != nil {
		return fileOutput{}, err
	}
	if images == nil {
		return fileOutput{}, toolbase.ErrNoImageStore
	}
	key, err := images.PutImage(ctx, owner, img.MIME, bytes.NewReader(img.Data))
	if err != nil {
		return fileOutput{}, fmt.Errorf("store image: %w", err)
	}
	part := msg.ToolImagePart(key, img.MIME)
	return fileOutput{text: toolbase.ImageSummary(display, img, int64(len(raw))), image: &part}, nil
}
