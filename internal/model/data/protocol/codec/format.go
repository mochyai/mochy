// Package codec holds the shared wire-protocol primitives, framing,
// wrappers, and thinking-family encodings used across all protocol adapters.
// It imports no vendor SDKs.
package codec

import (
	"context"
	"net/http"
	"strings"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// Format is one registered wire protocol row.
type Format struct {
	NewClient func(ctx context.Context, cfg app.ModelConfig, hc *http.Client) (einomodel.ToolCallingChatModel, error)
	Slot      egress.AuthSlot
	// ToolImages: tool messages carry images; without it they move to a
	// user message (hoistModel).
	ToolImages bool
	// Found reads what a reply's search found, for a format with a
	// built-in search (domain.FormatTraits.Search); nil for one without.
	Found func(*schema.Message) app.SearchFound
	// PreserveAssistantImages reports whether an assistant message from origin
	// should keep its native generated image parts rather than hoisting them
	// into the subsequent user turn.
	PreserveAssistantImages func(origin string, m *schema.Message) bool
}

// ExtraCodec pairs a provider Extra key with its wire codec for registration.
type ExtraCodec struct {
	Key   string
	Codec wire.Codec
}

// ExtraScrubber copies protocol-safe public skeletons from a foreign
// message's Extra map into dst when crossing origins or endpoints.
type ExtraScrubber func(src, dst map[string]any)

// ExtraRequestID is the response id a Chat Completions or Responses reply
// keeps in Extra, under the key the old history kept it.
const ExtraRequestID = "openai-request-id"

// OpenRouterDetails is where an OpenRouter reply keeps its
// reasoning_details, the JSON array the upstream sent, which goes back on
// the next request so the model continues its own reasoning.
const OpenRouterDetails = "openrouter_reasoning_details"

// OpenAIDefaultBase is the official API, for an openai-family channel that
// names none.
const OpenAIDefaultBase = "https://api.openai.com/v1"

// OpenRouterDefaultBase is the official OpenRouter API when a channel names
// no base URL.
const OpenRouterDefaultBase = "https://openrouter.ai/api/v1"

// AssistantReasoning returns m's plaintext reasoning: ReasoningContent when
// set, else non-empty reasoning parts from AssistantGenMultiContent joined.
func AssistantReasoning(m *schema.Message) string {
	if m.ReasoningContent != "" {
		return m.ReasoningContent
	}
	var parts []string
	for _, p := range m.AssistantGenMultiContent {
		if p.Type == schema.ChatMessagePartTypeReasoning && p.Reasoning != nil && p.Reasoning.Text != "" {
			parts = append(parts, p.Reasoning.Text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// InterleavedOrderKey is a transient Extra key written by originModel.strip
// holding []AssistantPart extracted from a foreign skeleton so protocol
// encoders preserve text/tool order without cross-protocol imports.
const InterleavedOrderKey = "mochy.interleaved_order"

// AssistantPart is one ordered non-thinking piece of a prior assistant reply:
// either non-empty text (Call < 0) or a tool call index into m.ToolCalls.
type AssistantPart struct {
	Text string
	Call int
}

// InterleavedParts extracts non-thinking text and tool-call order from a
// scrubbed foreign order so cross-origin and cross-protocol replays preserve
// alternating text and tool-call order uniformly.
func InterleavedParts(m *schema.Message) ([]AssistantPart, bool) {
	if len(m.AssistantGenMultiContent) > 0 {
		return nil, false
	}
	parts, ok := m.Extra[InterleavedOrderKey].([]AssistantPart)
	if !ok || len(parts) == 0 {
		return nil, false
	}
	used := make([]bool, len(m.ToolCalls))
	calls := 0
	for _, p := range parts {
		if p.Call < 0 {
			continue
		}
		if p.Call >= len(used) || used[p.Call] {
			return nil, false
		}
		used[p.Call] = true
		calls++
	}
	if calls != len(m.ToolCalls) {
		return nil, false
	}
	return parts, true
}
