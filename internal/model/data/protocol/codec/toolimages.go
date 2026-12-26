package codec

import (
	"context"
	"fmt"
	"strings"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// NewHoistModel wraps inner so tool-result images move into a user message
// following their run of tool results.
func NewHoistModel(inner einomodel.ToolCallingChatModel) einomodel.ToolCallingChatModel {
	return &hoistModel{inner: inner}
}

// hoistModel serves a protocol whose tool messages carry only text (Chat
// Completions): each tool result keeps its text and its images move into
// one user message after the run of tool results they belong to, so the
// results still directly follow their call (old
// internal/data/provider/tool_images.go).
type hoistModel struct {
	inner einomodel.ToolCallingChatModel
}

func (m *hoistModel) Generate(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	return m.inner.Generate(ctx, hoistToolImages(input), opts...)
}

func (m *hoistModel) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (
	*schema.StreamReader[*schema.Message], error) {
	return m.inner.Stream(ctx, hoistToolImages(input), opts...)
}

func (m *hoistModel) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	inner, err := m.inner.WithTools(tools)
	if err != nil {
		return nil, err
	}
	return &hoistModel{inner: inner}, nil
}

// hoistToolImages returns input unchanged when no tool result has an image;
// otherwise a new slice whose changed messages are copies.
func hoistToolImages(input []*schema.Message) []*schema.Message {
	if !hasToolImages(input) {
		return input
	}
	out := make([]*schema.Message, 0, len(input)+1)
	var pending []schema.MessageInputPart
	flush := func() {
		if len(pending) > 0 {
			out = append(out, &schema.Message{Role: schema.User, UserInputMultiContent: pending})
			pending = nil
		}
	}
	for _, m := range input {
		if m == nil || m.Role != schema.Tool {
			flush()
			out = append(out, m)
			continue
		}
		text, images := splitToolImages(m)
		if len(images) == 0 {
			out = append(out, m)
			continue
		}
		moved := *m
		moved.Content, moved.UserInputMultiContent = text, nil
		out = append(out, &moved)
		pending = append(pending, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText,
			Text: fmt.Sprintf("[Image from tool result %s]", m.ToolCallID)})
		pending = append(pending, images...)
	}
	flush()
	return out
}

func hasToolImages(input []*schema.Message) bool {
	for _, m := range input {
		if m == nil || m.Role != schema.Tool {
			continue
		}
		for _, p := range m.UserInputMultiContent {
			if p.Type == schema.ChatMessagePartTypeImageURL {
				return true
			}
		}
	}
	return false
}

// splitToolImages returns a tool result's text, Content then its text
// parts, and its image parts.
func splitToolImages(m *schema.Message) (string, []schema.MessageInputPart) {
	var text strings.Builder
	text.WriteString(m.Content)
	var images []schema.MessageInputPart
	for _, p := range m.UserInputMultiContent {
		switch p.Type {
		case schema.ChatMessagePartTypeText:
			text.WriteString(p.Text)
		case schema.ChatMessagePartTypeImageURL:
			images = append(images, p)
		}
	}
	return text.String(), images
}
