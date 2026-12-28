package codec

import (
	"context"
	"strings"

	"github.com/mochyai/mochy/internal/llm"
)

const assistantImageHeader = "[Image from previous assistant message]"

// NewAssistantImageModel wraps inner so assistant-generated images not
// preserved natively by preserve are hoisted into the subsequent user turn.
func NewAssistantImageModel(inner llm.ToolCallingChatModel, origin string,
	preserve func(origin string, m *llm.Message) bool) llm.ToolCallingChatModel {
	return &assistantImageModel{inner: inner, origin: origin, preserve: preserve}
}

// assistantImageModel runs inside originModel (after candidate Format and
// Origin are known and foreign Extras have been stripped): replies for
// which preserve reports true keep their native model image parts
// untouched; every other assistant message carrying images has its images
// hoisted into the subsequent user turn while preserving assistant
// tool_calls <-> tool adjacency and never fabricating a trailing user
// message.
type assistantImageModel struct {
	inner    llm.ToolCallingChatModel
	origin   string
	preserve func(origin string, m *llm.Message) bool
}

func (m *assistantImageModel) Generate(ctx context.Context, input []*llm.Message, opts ...llm.ModelOption) (*llm.Message, error) {
	return m.inner.Generate(ctx, hoistAssistantImages(m.origin, m.preserve, input), opts...)
}

func (m *assistantImageModel) Stream(ctx context.Context, input []*llm.Message, opts ...llm.ModelOption) (*llm.StreamReader[*llm.Message], error) {
	return m.inner.Stream(ctx, hoistAssistantImages(m.origin, m.preserve, input), opts...)
}

func (m *assistantImageModel) WithTools(tools []*llm.ToolInfo) (llm.ToolCallingChatModel, error) {
	bound, err := m.inner.WithTools(tools)
	if err != nil {
		return nil, err
	}
	return &assistantImageModel{inner: bound, origin: m.origin, preserve: m.preserve}, nil
}

func shouldPreserveAssistant(origin string, preserve func(origin string, m *llm.Message) bool, m *llm.Message) bool {
	return preserve != nil && preserve(origin, m)
}

func hasHoistableAssistantImages(origin string, preserve func(origin string, m *llm.Message) bool, input []*llm.Message) bool {
	for _, m := range input {
		if m == nil || m.Role != llm.Assistant || len(m.AssistantGenMultiContent) == 0 {
			continue
		}
		if shouldPreserveAssistant(origin, preserve, m) {
			continue
		}
		for _, p := range m.AssistantGenMultiContent {
			if p.Image != nil {
				return true
			}
		}
	}
	return false
}

func hoistAssistantImages(origin string, preserve func(origin string, m *llm.Message) bool, input []*llm.Message) []*llm.Message {
	if !hasHoistableAssistantImages(origin, preserve, input) {
		return input
	}
	out := make([]*llm.Message, 0, len(input))
	var pending []llm.MessageInputPart

	for _, m := range input {
		if m == nil {
			out = append(out, nil)
			continue
		}
		switch m.Role {
		case llm.Tool:
			// Never insert between assistant tool_calls and their tool results.
			out = append(out, m)
			continue
		case llm.User:
			if len(pending) > 0 {
				out = append(out, prependImagesToUser(m, pending))
				pending = nil
				continue
			}
			out = append(out, m)
			continue
		case llm.Assistant:
			if len(pending) > 0 {
				// Consecutive assistant turns: insert user context between them
				// (never at the tail of the conversation).
				parts := make([]llm.MessageInputPart, 0, len(pending)+1)
				parts = append(parts, llm.MessageInputPart{Type: llm.ChatMessagePartTypeText, Text: assistantImageHeader})
				parts = append(parts, pending...)
				out = append(out, &llm.Message{Role: llm.User, UserInputMultiContent: parts})
				pending = nil
			}
			if !hasAssistantImagePart(m) || shouldPreserveAssistant(origin, preserve, m) {
				out = append(out, m)
				continue
			}
			clean, imgs := splitAssistantImages(m)
			out = append(out, clean)
			pending = append(pending, imgs...)
		default:
			out = append(out, m)
		}
	}
	// Trailing pending images (e.g. continue tail ending on assistant or tool):
	// deliberately dropped rather than fabricating a trailing user message.
	return out
}

func hasAssistantImagePart(m *llm.Message) bool {
	for _, p := range m.AssistantGenMultiContent {
		if p.Image != nil {
			return true
		}
	}
	return false
}

func splitAssistantImages(m *llm.Message) (*llm.Message, []llm.MessageInputPart) {
	var text strings.Builder
	var reasoning strings.Builder
	if m.Content != "" {
		text.WriteString(m.Content)
	}
	if m.ReasoningContent != "" {
		reasoning.WriteString(m.ReasoningContent)
	}
	var imgs []llm.MessageInputPart
	for _, p := range m.AssistantGenMultiContent {
		switch {
		case p.Type == llm.ChatMessagePartTypeText && m.Content == "":
			text.WriteString(p.Text)
		case p.Reasoning != nil && m.ReasoningContent == "":
			reasoning.WriteString(p.Reasoning.Text)
		case p.Image != nil:
			if p.Image.URL == nil && p.Image.Base64Data == nil {
				continue
			}
			imgs = append(imgs, llm.MessageInputPart{
				Type:  llm.ChatMessagePartTypeImageURL,
				Image: &llm.MessageInputImage{MessagePartCommon: p.Image.MessagePartCommon},
			})
		}
	}
	clean := *m
	clean.Content = text.String()
	clean.ReasoningContent = reasoning.String()
	clean.AssistantGenMultiContent = nil
	if clean.Content == "" && clean.ReasoningContent == "" && len(clean.ToolCalls) == 0 {
		clean.Content = "[Generated image]"
	}
	return &clean, imgs
}

func prependImagesToUser(u *llm.Message, imgs []llm.MessageInputPart) *llm.Message {
	parts := make([]llm.MessageInputPart, 0, len(imgs)+len(u.UserInputMultiContent)+2)
	parts = append(parts, llm.MessageInputPart{Type: llm.ChatMessagePartTypeText, Text: assistantImageHeader})
	parts = append(parts, imgs...)
	if len(u.UserInputMultiContent) > 0 {
		parts = append(parts, u.UserInputMultiContent...)
	} else if u.Content != "" {
		parts = append(parts, llm.MessageInputPart{Type: llm.ChatMessagePartTypeText, Text: u.Content})
	}
	cp := *u
	cp.Content = ""
	cp.UserInputMultiContent = parts
	return &cp
}
