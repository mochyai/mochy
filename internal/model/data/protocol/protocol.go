// Package protocol implements model/app.ChatModels: one row per wire
// format in a static table, how to build a client and where the key goes.
// The Chat Completions formats (openai, and deepseek, ollama and newapi,
// which speak it too), openrouter, openairesponses and anthropic are built
// on the official SDKs' services; google is written with genai's types and
// sent and read here. Other formats return domain.ErrUnsupportedFormat.
package protocol

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

// format is one registered wire format.
type format struct {
	newClient func(ctx context.Context, cfg app.ModelConfig, hc *http.Client) (einomodel.ToolCallingChatModel, error)
	slot      egress.AuthSlot
	// toolImages: tool messages carry images; without it they move to a
	// user message (hoistModel).
	toolImages bool
	// found reads what a reply's search found, for a format with a
	// built-in search (domain.FormatTraits.Search); nil for one without.
	found func(*schema.Message) app.SearchFound
}

var wireFormats = map[domain.WireProtocol]format{
	domain.WireChatCompletions: chatCompletions,
	domain.WireChatOpenRouter:  openRouter,
	domain.WireAnthropic:       anthropicMessages,
	domain.WireGemini:          google,
	domain.WireResponses:       openAIResponses,
}

// Models is stateless and safe for concurrent use.
type Models struct{}

var _ app.ChatModels = Models{}

// New builds a fresh client for one attempt: the key is
// egress.PlaceholderKey, rt is the only transport (behind the rewrite to
// cfg.Endpoint when set), redirects fail without being followed, and the
// SDK does not retry. The client
// is wrapped to keep foreign Extras out of the request and record
// cfg.Origin on its output, and, for a format whose tool messages carry
// only text, to move tool result images into a user message. With
// cfg.Search the format's search goes on every request and each reply
// reports what it found (searchModel); a format without one refuses.
func (Models) New(ctx context.Context, f domain.Format, cfg app.ModelConfig, rt http.RoundTripper) (einomodel.ToolCallingChatModel, error) {
	row, err := lookup(f)
	if err != nil {
		return nil, err
	}
	if cfg.Search != nil && row.found == nil {
		return nil, fmt.Errorf("protocol: format %q has no built-in search", f)
	}
	hc := &http.Client{
		Transport:     withEndpoint(rt, cfg.Endpoint, cfg.Upstream),
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("protocol: upstream redirect refused") },
	}
	inner, err := row.newClient(ctx, cfg, hc)
	if err != nil {
		return nil, err
	}
	if cfg.Search != nil {
		inner = &searchModel{inner: inner, found: row.found}
	}
	if !cfg.Caps.IsPureImage() {
		if !row.toolImages {
			inner = &hoistModel{inner: inner}
		}
		inner = &assistantImageModel{inner: inner, format: f, origin: cfg.Origin}
	}
	return &originModel{inner: inner, origin: cfg.Origin, endpoint: endpointPrint(string(f), cfg.BaseURL, cfg.Endpoint)}, nil
}

// Slot is where the key goes. All registered formats take it in a header
// and need no location-specific headers. An unregistered format gets the
// zero slot; New already refuses it, so nothing is sent.
func (Models) Slot(f domain.Format, _ egress.Location) (egress.AuthSlot, http.Header) {
	if !domain.Servable(f) {
		return egress.AuthSlot{}, nil
	}
	return wireFormats[domain.TraitsOf(f).Wire].slot, nil
}

func lookup(f domain.Format) (format, error) {
	if !domain.Servable(f) {
		return format{}, fmt.Errorf("%w: %q is not registered in protocol", domain.ErrUnsupportedFormat, f)
	}
	row, ok := wireFormats[domain.TraitsOf(f).Wire]
	if !ok {
		return format{}, fmt.Errorf("%w: %q is not registered in protocol", domain.ErrUnsupportedFormat, f)
	}
	return row, nil
}

// assistantReasoning returns m's plaintext reasoning: ReasoningContent when set,
// else non-empty reasoning parts from AssistantGenMultiContent joined.
func assistantReasoning(m *schema.Message) string {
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

// interleavedOrderKey is a transient Extra key written by originModel.strip
// holding []assistantPart extracted from a foreign non-Responses skeleton so
// protocol encoders preserve text/tool order without overloading claudeBlocksKey.
const interleavedOrderKey = "mochy.interleaved_order"

// assistantPart is one ordered non-thinking piece of a prior assistant reply:
// either non-empty text (call < 0) or a tool call index into m.ToolCalls.
type assistantPart struct {
	text string
	call int
}

// interleavedParts extracts non-thinking text and tool-call order from a stored
// Responses skeleton or scrubbed foreign order so cross-origin and cross-protocol
// replays preserve alternating text and tool-call order uniformly.
func interleavedParts(m *schema.Message) ([]assistantPart, bool) {
	if len(m.AssistantGenMultiContent) > 0 {
		return nil, false
	}
	var out []assistantPart
	if items, ok := storedItems(m); ok {
		for _, it := range items {
			switch it.Type {
			case itemMessage:
				var text string
				for _, c := range it.Content {
					text += c.Text
				}
				if text != "" {
					out = append(out, assistantPart{text: text, call: -1})
				}
			case itemFunctionCall:
				if it.Call == nil {
					return nil, false
				}
				out = append(out, assistantPart{call: *it.Call})
			}
		}
	} else if parts, ok := m.Extra[interleavedOrderKey].([]assistantPart); ok && len(parts) > 0 {
		out = parts
	} else {
		return nil, false
	}
	used := make([]bool, len(m.ToolCalls))
	calls := 0
	for _, p := range out {
		if p.call < 0 {
			continue
		}
		if p.call >= len(used) || used[p.call] {
			return nil, false
		}
		used[p.call] = true
		calls++
	}
	if calls != len(m.ToolCalls) || len(out) == 0 {
		return nil, false
	}
	return out, true
}
