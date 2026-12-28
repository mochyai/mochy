package gemini

import (
	"encoding/json"
	"fmt"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/domain"
)

// checkGeminiImageBlocked detects HTTP 200 content-filter blocks specific to
// Gemini image generation (IMAGE_SAFETY, IMAGE_RECITATION,
// IMAGE_PROHIBITED_CONTENT, or promptFeedback.blockReason with no candidates)
// and maps them to FailContentFiltered.
func checkGeminiImageBlocked(body []byte) error {
	var env struct {
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
		UsageMetadata json.RawMessage `json:"usageMetadata"`
		Candidates    []struct {
			FinishReason string `json:"finishReason"`
			Content      struct {
				Parts []json.RawMessage `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if json.Unmarshal(body, &env) != nil {
		return nil
	}
	usage, _ := geminiUsage(env.UsageMetadata) // best-effort usage extraction on blocked reply
	if env.PromptFeedback.BlockReason != "" && len(env.Candidates) == 0 {
		return codec.WithUsageError(usage, &app.ProtocolError{
			Class:   domain.FailContentFiltered,
			Message: fmt.Sprintf("image generation blocked by content filter (%s)", env.PromptFeedback.BlockReason),
		})
	}
	if len(env.Candidates) == 0 {
		return nil
	}
	for _, c := range env.Candidates {
		switch c.FinishReason {
		case "IMAGE_SAFETY", "IMAGE_RECITATION", "IMAGE_PROHIBITED_CONTENT":
			return codec.WithUsageError(usage, &app.ProtocolError{
				Class:   domain.FailContentFiltered,
				Message: fmt.Sprintf("image generation blocked by content filter (%s)", c.FinishReason),
			})
		case "SAFETY", "PROHIBITED_CONTENT", "RECITATION":
			if len(c.Content.Parts) == 0 {
				return codec.WithUsageError(usage, &app.ProtocolError{
					Class:   domain.FailContentFiltered,
					Message: fmt.Sprintf("image generation blocked by content filter (%s)", c.FinishReason),
				})
			}
		}
	}
	return nil
}
