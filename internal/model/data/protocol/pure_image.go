package protocol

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
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

type pureImageMode int

const (
	pureModeOpenAI pureImageMode = iota
	pureModeOpenRouter

	maxImageDownloadAttempts = 3
	// maxBatchImageBytes caps cumulative decoded image bytes across all items
	// returned by a single pure-image or multimodal response (32 MiB).
	maxBatchImageBytes = 32 << 20
)

func isHTTPURL(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

// batchImageLimit returns the maximum number of images accepted from one
// response: max(1, requested N), capped by the model's declared MaxN.
func batchImageLimit(cfg app.ModelConfig) int {
	n := max(1, cfg.ImageParams.N)
	if cfg.Caps.Image != nil && cfg.Caps.Image.MaxN > 0 && n > cfg.Caps.Image.MaxN {
		n = cfg.Caps.Image.MaxN
	}
	return n
}

// pureImageModel implements ToolCallingChatModel for stateless pure-image
// protocols (OpenAI/NewAPI /images/generations + multipart /images/edits, and
// OpenRouter /images).
type pureImageModel struct {
	mode       pureImageMode
	cfg        app.ModelConfig
	hc         *http.Client
	defaultURL string
}

// newPureImage builds the image API client of a pure image-generation
// model: OpenRouter's /images on its dialect, else the OpenAI image API.
func newPureImage(cfg app.ModelConfig, hc *http.Client, d chatDialect) (einomodel.ToolCallingChatModel, error) {
	if cfg.Endpoint != "" {
		return nil, errors.New("protocol: pure-image generation does not support a full endpoint path; use a base URL")
	}
	if d.openRouter {
		return &pureImageModel{mode: pureModeOpenRouter, cfg: cfg, hc: hc, defaultURL: openRouterDefaultBase}, nil
	}
	return &pureImageModel{mode: pureModeOpenAI, cfg: cfg, hc: hc, defaultURL: openAIDefaultBase}, nil
}

func (m *pureImageModel) WithTools([]*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return m, nil
}

func (m *pureImageModel) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	out, err := m.Generate(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray(simulatedChunks(out)), nil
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
	if int64(len(body)) > maxImageRequestBytes {
		return nil, &app.ProtocolError{
			Class:   domain.FailBadRequest,
			Message: fmt.Sprintf("protocol: image request exceeds %d MiB frame budget", maxImageRequestBytes>>20),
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
	raw, err := readBounded(resp.Body, maxImageResponseBytes)
	if err != nil {
		return nil, err
	}
	return parsePureImageResponse(ctx, raw, m.cfg.FetchImage, batchImageLimit(m.cfg))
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

func withUsageError(usage *schema.TokenUsage, err error) error {
	if err == nil || usage == nil {
		return err
	}
	var existing *app.UsageError
	if errors.As(err, &existing) {
		return err
	}
	return &app.UsageError{Usage: *usage, Err: err}
}

func parsePureImageResponse(ctx context.Context, raw []byte, fetch func(context.Context, string) ([]byte, string, error), maxImages int) (*schema.Message, error) {
	var env pureImageResponseEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, &app.ProtocolError{Class: domain.FailUnavailable, Message: fmt.Sprintf("protocol: invalid image response JSON: %v", err)}
	}
	usage := env.tokenUsage()
	if env.BaseResp != nil && env.BaseResp.StatusCode != 0 {
		return nil, withUsageError(usage, &app.ProtocolError{
			Class:   classifyBaseResp(env.BaseResp.StatusMsg),
			Message: fmt.Sprintf("upstream image error %d: %s", env.BaseResp.StatusCode, env.BaseResp.StatusMsg),
		})
	}
	if env.Error != nil && env.Error.Message != "" {
		return nil, withUsageError(usage, &app.ProtocolError{
			Class:   domain.ClassifyHTTP(http.StatusBadRequest, "", raw, false),
			Message: env.Error.Message,
		})
	}
	if len(env.Data) == 0 {
		return nil, withUsageError(usage, &app.ProtocolError{Class: domain.FailContentFiltered, Message: "upstream returned no generated images"})
	}
	if maxImages > 0 && len(env.Data) > maxImages {
		return nil, withUsageError(usage, &app.ProtocolError{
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
			decoded, mime, clean, err := decodeAndVerifyUpstreamImage(item.B64JSON)
			if err != nil {
				return nil, withUsageError(usage, err)
			}
			totalBytes += int64(len(decoded))
			if totalBytes > maxBatchImageBytes {
				return nil, withUsageError(usage, &app.ProtocolError{Class: domain.FailUnavailable, Message: "upstream images exceed 32 MiB batch limit"})
			}
			parts = append(parts, schema.MessageOutputPart{
				Type: schema.ChatMessagePartTypeImageURL,
				Image: &schema.MessageOutputImage{
					MessagePartCommon: schema.MessagePartCommon{Base64Data: &clean, MIMEType: mime},
				},
			})
		case item.URL != "":
			data, mime, err := fetchImageWithRetry(ctx, fetch, item.URL)
			if err != nil {
				return nil, withUsageError(usage, err)
			}
			totalBytes += int64(len(data))
			if totalBytes > maxBatchImageBytes {
				return nil, withUsageError(usage, &app.ProtocolError{Class: domain.FailUnavailable, Message: "upstream images exceed 32 MiB batch limit"})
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
		return nil, withUsageError(usage, &app.ProtocolError{Class: domain.FailContentFiltered, Message: "upstream returned no usable images"})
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

// decodeAndVerifyUpstreamImage decodes raw base64 or a base64 data URI, bounds
// decoded size to 16 MiB, and names its format by kernel.SniffImage, the one
// check an inline image gets: later layers store it under this MIME.
func decodeAndVerifyUpstreamImage(raw string) (decoded []byte, mime, cleanB64 string, err error) {
	_, b64, ok := splitDataURI(raw)
	if !ok {
		b64 = raw
	}
	b64 = strings.TrimSpace(b64)
	if kernel.Base64DecodedLen(b64) > egress.MaxPublicImageBytes {
		return nil, "", "", &app.ProtocolError{Class: domain.FailUnavailable, Message: "upstream image exceeds 16 MiB limit"}
	}
	decoded, err = base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, "", "", &app.ProtocolError{Class: domain.FailUnavailable, Message: "upstream returned invalid base64 image"}
	}
	if len(decoded) > egress.MaxPublicImageBytes {
		return nil, "", "", &app.ProtocolError{Class: domain.FailUnavailable, Message: "upstream image exceeds 16 MiB limit"}
	}
	mime = kernel.SniffImage(decoded)
	if mime == "" {
		return nil, "", "", &app.ProtocolError{Class: domain.FailUnavailable, Message: "upstream returned non-image payload"}
	}
	return decoded, mime, b64, nil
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

// fetchImageWithRetry downloads a temporary image URL. The download checks
// the bytes with kernel.SniffImage as inline data is checked, so its MIME
// is taken as is.
func fetchImageWithRetry(ctx context.Context, fetch func(context.Context, string) ([]byte, string, error), rawURL string) ([]byte, string, error) {
	if fetch == nil {
		return nil, "", &app.ProtocolError{
			Class:   domain.FailUnavailable,
			Message: "protocol: public image downloader is unavailable for this location; inline image data required",
		}
	}
	var lastErr error
	for try := 0; try < maxImageDownloadAttempts; try++ {
		data, mime, err := fetch(ctx, rawURL)
		if err == nil {
			return data, mime, nil
		}
		lastErr = err
		if !isRetryableDownloadErr(ctx, err) {
			break
		}
	}
	return nil, "", lastErr
}

func isRetryableDownloadErr(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	if errors.Is(err, egress.ErrPublicImageTooLarge) ||
		errors.Is(err, egress.ErrPublicImageTooManyRedirects) ||
		errors.Is(err, egress.ErrPublicImageInvalidType) {
		return false
	}
	var ee *egress.Error
	if errors.As(err, &ee) && (ee.Kind == egress.KindBlocked || ee.Kind == egress.KindNotReady) {
		return false
	}
	var se *egress.PublicDownloadStatusError
	if errors.As(err, &se) && se.Status >= 400 && se.Status < 500 {
		return false
	}
	return true
}

func splitDataURI(s string) (mime, b64 string, ok bool) {
	if !strings.HasPrefix(s, "data:") {
		return "", "", false
	}
	const sep = ";base64,"
	i := strings.Index(s, sep)
	if i < 0 {
		return "", "", false
	}
	return s[len("data:"):i], s[i+len(sep):], true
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
