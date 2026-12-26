package codec

import (
	"context"
	"strings"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

const assistantImageHeader = "[Image from previous assistant message]"

// NewAssistantImageModel wraps inner so assistant-generated images not
// preserved natively by preserve are hoisted into the subsequent user turn.
func NewAssistantImageModel(inner einomodel.ToolCallingChatModel, origin string,
	preserve func(origin string, m *schema.Message) bool) einomodel.ToolCallingChatModel {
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
	inner    einomodel.ToolCallingChatModel
	origin   string
	preserve func(origin string, m *schema.Message) bool
}

func (m *assistantImageModel) Generate(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	return m.inner.Generate(ctx, hoistAssistantImages(m.origin, m.preserve, input), opts...)
}

func (m *assistantImageModel) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	return m.inner.Stream(ctx, hoistAssistantImages(m.origin, m.preserve, input), opts...)
}

func (m *assistantImageModel) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	bound, err := m.inner.WithTools(tools)
	if err != nil {
		return nil, err
	}
	return &assistantImageModel{inner: bound, origin: m.origin, preserve: m.preserve}, nil
}

func shouldPreserveAssistant(origin string, preserve func(origin string, m *schema.Message) bool, m *schema.Message) bool {
	return preserve != nil && preserve(origin, m)
}

func hasHoistableAssistantImages(origin string, preserve func(origin string, m *schema.Message) bool, input []*schema.Message) bool {
	for _, m := range input {
		if m == nil || m.Role != schema.Assistant || len(m.AssistantGenMultiContent) == 0 {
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

func hoistAssistantImages(origin string, preserve func(origin string, m *schema.Message) bool, input []*schema.Message) []*schema.Message {
	if !hasHoistableAssistantImages(origin, preserve, input) {
		return input
	}
	out := make([]*schema.Message, 0, len(input))
	var pending []schema.MessageInputPart

	for _, m := range input {
		if m == nil {
			out = append(out, nil)
			continue
		}
		switch m.Role {
		case schema.Tool:
			// Never insert between assistant tool_calls and their tool results.
			out = append(out, m)
			continue
		case schema.User:
			if len(pending) > 0 {
				out = append(out, prependImagesToUser(m, pending))
				pending = nil
				continue
			}
			out = append(out, m)
			continue
		case schema.Assistant:
			if len(pending) > 0 {
				// Consecutive assistant turns: insert user context between them
				// (never at the tail of the conversation).
				parts := make([]schema.MessageInputPart, 0, len(pending)+1)
				parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: assistantImageHeader})
				parts = append(parts, pending...)
				out = append(out, &schema.Message{Role: schema.User, UserInputMultiContent: parts})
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

func hasAssistantImagePart(m *schema.Message) bool {
	for _, p := range m.AssistantGenMultiContent {
		if p.Image != nil {
			return true
		}
	}
	return false
}

func splitAssistantImages(m *schema.Message) (*schema.Message, []schema.MessageInputPart) {
	var text strings.Builder
	var reasoning strings.Builder
	if m.Content != "" {
		text.WriteString(m.Content)
	}
	if m.ReasoningContent != "" {
		reasoning.WriteString(m.ReasoningContent)
	}
	var imgs []schema.MessageInputPart
	for _, p := range m.AssistantGenMultiContent {
		switch {
		case p.Type == schema.ChatMessagePartTypeText && m.Content == "":
			text.WriteString(p.Text)
		case p.Reasoning != nil && m.ReasoningContent == "":
			reasoning.WriteString(p.Reasoning.Text)
		case p.Image != nil:
			if p.Image.URL == nil && p.Image.Base64Data == nil {
				continue
			}
			imgs = append(imgs, schema.MessageInputPart{
				Type:  schema.ChatMessagePartTypeImageURL,
				Image: &schema.MessageInputImage{MessagePartCommon: p.Image.MessagePartCommon},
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

func prependImagesToUser(u *schema.Message, imgs []schema.MessageInputPart) *schema.Message {
	parts := make([]schema.MessageInputPart, 0, len(imgs)+len(u.UserInputMultiContent)+2)
	parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: assistantImageHeader})
	parts = append(parts, imgs...)
	if len(u.UserInputMultiContent) > 0 {
		parts = append(parts, u.UserInputMultiContent...)
	} else if u.Content != "" {
		parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: u.Content})
	}
	cp := *u
	cp.Content = ""
	cp.UserInputMultiContent = parts
	return &cp
}
