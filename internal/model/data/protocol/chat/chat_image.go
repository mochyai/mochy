package chat

import (
	"context"
	"encoding/base64"
	"fmt"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/domain"
)

// openRouterImageExtras asks an OpenRouter model whose output includes
// images for them, at the aspect ratio and size the request chose.
func openRouterImageExtras(cfg app.ModelConfig, extras map[string]any) {
	extras["modalities"] = []string{"image", "text"}
	imgCfg := map[string]any{}
	if cfg.ImageParams.AspectRatio != "" {
		imgCfg["aspect_ratio"] = cfg.ImageParams.AspectRatio
	}
	if cfg.ImageParams.Resolution != "" {
		imgCfg["image_size"] = cfg.ImageParams.Resolution
	}
	if len(imgCfg) > 0 {
		extras["image_config"] = imgCfg
	}
}

// chatImageModel is an OpenRouter model whose output includes images. Its
// reply is asked whole, one paid request, and streamed by cutting it into
// frames; each image is checked by its bytes, a temporary image URL is
// downloaded over server-only public egress so no expiring upstream URL
// leaves the model layer, and the reply's image count and bytes are bounded.
type chatImageModel struct {
	inner     einomodel.ToolCallingChatModel
	fetch     func(context.Context, string) ([]byte, string, error)
	maxImages int
}

func (m *chatImageModel) Generate(ctx context.Context, in []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	out, err := m.inner.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return verifyReplyImages(ctx, out, m.fetch, m.maxImages)
}

func (m *chatImageModel) Stream(ctx context.Context, in []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	out, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray(codec.SimulatedChunks(out)), nil
}

func (m *chatImageModel) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	bound, err := m.inner.WithTools(tools)
	if err != nil {
		return nil, err
	}
	c := *m
	c.inner = bound
	return &c, nil
}

// verifyReplyImages turns each image of m into checked base64 data of the
// type its bytes name, downloading an http(s) URL, and fails a reply with
// more than maxImages images or more than maxBatchImageBytes in all.
func verifyReplyImages(ctx context.Context, m *schema.Message, fetch func(context.Context, string) ([]byte, string, error), maxImages int) (*schema.Message, error) {
	if m == nil || len(m.AssistantGenMultiContent) == 0 {
		return m, nil
	}
	var usage *schema.TokenUsage
	if m.ResponseMeta != nil {
		usage = m.ResponseMeta.Usage
	}
	count := 0
	for _, p := range m.AssistantGenMultiContent {
		if p.Image != nil {
			count++
		}
	}
	if maxImages > 0 && count > maxImages {
		return nil, codec.WithUsageError(usage, &app.ProtocolError{
			Class:   domain.FailUnavailable,
			Message: fmt.Sprintf("upstream returned %d images, exceeding limit %d", count, maxImages),
		})
	}
	var total int64
	out := make([]schema.MessageOutputPart, 0, len(m.AssistantGenMultiContent))
	for _, p := range m.AssistantGenMultiContent {
		if p.Image != nil {
			img := *p.Image
			raw, mime, b64, err := replyImageBytes(ctx, img.MessagePartCommon, fetch)
			if err != nil {
				return nil, codec.WithUsageError(usage, err)
			}
			if raw != nil {
				if total += int64(len(raw)); total > codec.MaxBatchImageBytes {
					return nil, codec.WithUsageError(usage, &app.ProtocolError{Class: domain.FailUnavailable, Message: "upstream images exceed 32 MiB batch limit"})
				}
				img.URL, img.Base64Data, img.MIMEType = nil, &b64, mime
			}
			p.Image = &img
		}
		out = append(out, p)
	}
	c := *m
	c.AssistantGenMultiContent = out
	return &c, nil
}

// replyImageBytes is one reply image's bytes, type and base64: its inline
// data checked, or its http(s) URL downloaded; nil for an image with
// neither.
func replyImageBytes(ctx context.Context, p schema.MessagePartCommon, fetch func(context.Context, string) ([]byte, string, error)) ([]byte, string, string, error) {
	switch {
	case p.Base64Data != nil && *p.Base64Data != "":
		return codec.DecodeAndVerifyUpstreamImage(*p.Base64Data)
	case p.URL != nil && codec.IsHTTPURL(*p.URL):
		raw, mime, err := codec.FetchImageWithRetry(ctx, fetch, *p.URL)
		if err != nil {
			return nil, "", "", err
		}
		return raw, mime, base64.StdEncoding.EncodeToString(raw), nil
	case p.URL != nil && *p.URL != "":
		return codec.DecodeAndVerifyUpstreamImage(*p.URL)
	}
	return nil, "", "", nil
}
