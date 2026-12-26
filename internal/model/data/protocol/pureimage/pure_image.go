package pureimage

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/domain"
)

type pureImageMode int

const (
	pureModeOpenAI pureImageMode = iota
	pureModeOpenRouter
)

// pureImageModel implements ToolCallingChatModel for stateless pure-image
// protocols (OpenAI/NewAPI /images/generations + multipart /images/edits, and
// OpenRouter /images).
type pureImageModel struct {
	mode       pureImageMode
	cfg        app.ModelConfig
	hc         *http.Client
	defaultURL string
}

// New builds the image API client of a pure image-generation model:
// OpenRouter's /images when openRouter is true, else the OpenAI image API.
func New(cfg app.ModelConfig, hc *http.Client, openRouter bool) (einomodel.ToolCallingChatModel, error) {
	if cfg.Endpoint != "" {
		return nil, errors.New("protocol: pure-image generation does not support a full endpoint path; use a base URL")
	}
	if openRouter {
		return &pureImageModel{mode: pureModeOpenRouter, cfg: cfg, hc: hc, defaultURL: codec.OpenRouterDefaultBase}, nil
	}
	return &pureImageModel{mode: pureModeOpenAI, cfg: cfg, hc: hc, defaultURL: codec.OpenAIDefaultBase}, nil
}

func (m *pureImageModel) WithTools([]*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return m, nil
}

func (m *pureImageModel) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	out, err := m.Generate(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray(codec.SimulatedChunks(out)), nil
}

type refImage struct {
	data []byte
	url  string
	mime string
}

func (m *pureImageModel) Generate(ctx context.Context, input []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	prompt, refs, err := extractPureImageInput(m.cfg, m.mode, input)
	if err != nil {
		return nil, err
	}
	endpoint, contentType, body, err := m.buildRequest(prompt, refs)
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > codec.MaxImageRequestBytes {
		return nil, &app.ProtocolError{
			Class:   domain.FailBadRequest,
			Message: fmt.Sprintf("protocol: image request exceeds %d MiB frame budget", codec.MaxImageRequestBytes>>20),
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+egress.PlaceholderKey)

	resp, err := m.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, egress.MaxErrBody)) // best-effort error body snippet
		return nil, fmt.Errorf("protocol: image API returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	raw, err := codec.ReadBounded(resp.Body, codec.MaxImageResponseBytes)
	if err != nil {
		return nil, err
	}
	return parsePureImageResponse(ctx, raw, m.cfg.FetchImage, codec.BatchImageLimit(m.cfg))
}

type pureImageResponseEnvelope struct {
	Data []struct {
		B64JSON       string `json:"b64_json"`
		URL           string `json:"url"`
		RevisedPrompt string `json:"revised_prompt"`
	} `json:"data"`
	OutputFormat string `json:"output_format"`
	BaseResp     *struct {
		StatusCode int    `json:"status_code"`
		StatusMsg  string `json:"status_msg"`
	} `json:"base_resp"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
	Usage *struct {
		InputTokens        int `json:"input_tokens"`
		PromptTokens       int `json:"prompt_tokens"`
		OutputTokens       int `json:"output_tokens"`
		CompletionTokens   int `json:"completion_tokens"`
		TotalTokens        int `json:"total_tokens"`
		InputTokensDetails *struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"input_tokens_details"`
		PromptTokensDetails *struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
}

func (env pureImageResponseEnvelope) tokenUsage() *schema.TokenUsage {
	u := env.Usage
	if u == nil {
		return nil
	}
	inTok := max(u.InputTokens, u.PromptTokens)
	outTok := max(u.OutputTokens, u.CompletionTokens)
	totTok := max(u.TotalTokens, inTok+outTok)
	cached := 0
	if u.InputTokensDetails != nil {
		cached = max(cached, u.InputTokensDetails.CachedTokens)
	}
	if u.PromptTokensDetails != nil {
		cached = max(cached, u.PromptTokensDetails.CachedTokens)
	}
	if inTok == 0 && outTok == 0 && totTok == 0 && cached == 0 {
		return nil
	}
	return &schema.TokenUsage{
		PromptTokens:     inTok,
		CompletionTokens: outTok,
		TotalTokens:      totTok,
		PromptTokenDetails: schema.PromptTokenDetails{
			CachedTokens: cached,
		},
	}
}

func parsePureImageResponse(ctx context.Context, raw []byte, fetch func(context.Context, string) ([]byte, string, error), maxImages int) (*schema.Message, error) {
	var env pureImageResponseEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, &app.ProtocolError{Class: domain.FailUnavailable, Message: fmt.Sprintf("protocol: invalid image response JSON: %v", err)}
	}
	usage := env.tokenUsage()
	if env.BaseResp != nil && env.BaseResp.StatusCode != 0 {
		return nil, codec.WithUsageError(usage, &app.ProtocolError{
			Class:   classifyBaseResp(env.BaseResp.StatusMsg),
			Message: fmt.Sprintf("upstream image error %d: %s", env.BaseResp.StatusCode, env.BaseResp.StatusMsg),
		})
	}
	if env.Error != nil && env.Error.Message != "" {
		return nil, codec.WithUsageError(usage, &app.ProtocolError{
			Class:   domain.ClassifyHTTP(http.StatusBadRequest, "", raw, false),
			Message: env.Error.Message,
		})
	}
	if len(env.Data) == 0 {
		return nil, codec.WithUsageError(usage, &app.ProtocolError{Class: domain.FailContentFiltered, Message: "upstream returned no generated images"})
	}
	if maxImages > 0 && len(env.Data) > maxImages {
		return nil, codec.WithUsageError(usage, &app.ProtocolError{
			Class:   domain.FailUnavailable,
			Message: fmt.Sprintf("upstream returned %d images, exceeding limit %d", len(env.Data), maxImages),
		})
	}

	var (
		parts         []schema.MessageOutputPart
		revisedPrompt string
		totalBytes    int64
	)
	for _, item := range env.Data {
		if revisedPrompt == "" && item.RevisedPrompt != "" {
			revisedPrompt = item.RevisedPrompt
		}
		switch {
		case item.B64JSON != "":
			decoded, mime, clean, err := codec.DecodeAndVerifyUpstreamImage(item.B64JSON)
			if err != nil {
				return nil, codec.WithUsageError(usage, err)
			}
			totalBytes += int64(len(decoded))
			if totalBytes > codec.MaxBatchImageBytes {
				return nil, codec.WithUsageError(usage, &app.ProtocolError{Class: domain.FailUnavailable, Message: "upstream images exceed 32 MiB batch limit"})
			}
			parts = append(parts, schema.MessageOutputPart{
				Type: schema.ChatMessagePartTypeImageURL,
				Image: &schema.MessageOutputImage{
					MessagePartCommon: schema.MessagePartCommon{Base64Data: &clean, MIMEType: mime},
				},
			})
		case item.URL != "":
			data, mime, err := codec.FetchImageWithRetry(ctx, fetch, item.URL)
			if err != nil {
				return nil, codec.WithUsageError(usage, err)
			}
			totalBytes += int64(len(data))
			if totalBytes > codec.MaxBatchImageBytes {
				return nil, codec.WithUsageError(usage, &app.ProtocolError{Class: domain.FailUnavailable, Message: "upstream images exceed 32 MiB batch limit"})
			}
			b64 := base64.StdEncoding.EncodeToString(data)
			parts = append(parts, schema.MessageOutputPart{
				Type: schema.ChatMessagePartTypeImageURL,
				Image: &schema.MessageOutputImage{
					MessagePartCommon: schema.MessagePartCommon{Base64Data: &b64, MIMEType: mime},
				},
			})
		}
	}
	if len(parts) == 0 {
		return nil, codec.WithUsageError(usage, &app.ProtocolError{Class: domain.FailContentFiltered, Message: "upstream returned no usable images"})
	}
	return &schema.Message{
		Role:                     schema.Assistant,
		AssistantGenMultiContent: parts,
		ResponseMeta:             &schema.ResponseMeta{FinishReason: "stop", Usage: usage},
		Extra: map[string]any{
			app.ImageReplyExtra: app.ImageReplyMeta{
				// Always report actual delivered image count, never trusting
				// upstream usage counters over delivered items.
				GeneratedImages: len(parts),
				RevisedPrompt:   revisedPrompt,
			},
		},
	}, nil
}

// classifyBaseResp classifies HTTP 200 envelope business errors using generic,
// vendor-agnostic rules.
func classifyBaseResp(msg string) domain.FailureClass {
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "sensitive"), strings.Contains(low, "safety"),
		strings.Contains(low, "moderation"):
		return domain.FailContentFiltered
	}
	if c := domain.ClassifyHTTP(http.StatusBadGateway, "", []byte(msg), false); c != domain.FailUnavailable {
		return c
	}
	return domain.FailUnavailable
}

func extForMIME(mime string) string {
	switch strings.ToLower(mime) {
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	default:
		return ".png"
	}
}
