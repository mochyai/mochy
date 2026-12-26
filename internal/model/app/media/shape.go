package media

import (
	"slices"
	"strings"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/msg"
)

// ShapeForModel gives every message the one shape it is sent in: a user
// message with a non-text part sends its parts and no Content; one with text
// parts only sends them joined as Content; any other role but a tool result
// sends input parts as text; an assistant reply carrying images preserves its
// AssistantGenMultiContent so media resolution handles blob URLs and the
// protocol adapter handles same-origin preservation vs hoisting. A message
// never carries both Content and parts. Changed messages are copies; input is
// not modified.
func ShapeForModel(input []*schema.Message) []*schema.Message {
	out := input
	copied := false
	for i, m := range input {
		s, changed := shapeMessage(m)
		if !changed {
			continue
		}
		if !copied {
			out, copied = slices.Clone(input), true
		}
		out[i] = s
	}
	return out
}

func shapeMessage(m *schema.Message) (*schema.Message, bool) {
	if m == nil {
		return m, false
	}
	switch {
	case m.Role == schema.Tool:
		return m, false
	case isInputRole(m.Role) && len(m.UserInputMultiContent) > 0:
		c := *m
		if hasNonText(m.UserInputMultiContent) {
			c.Content = ""
			return &c, m.Content != ""
		}
		c.Content, c.UserInputMultiContent = joinInput(m), nil
		return &c, true
	case !isInputRole(m.Role) && len(m.UserInputMultiContent) > 0:
		c := *m
		c.Content, c.UserInputMultiContent = joinInput(m), nil
		return &c, true
	case m.Role == schema.Assistant && slices.ContainsFunc(m.AssistantGenMultiContent, func(p schema.MessageOutputPart) bool { return p.Image != nil }):
		if m.Content == "" {
			return m, false
		}
		c := *m
		hasText := slices.ContainsFunc(m.AssistantGenMultiContent, func(p schema.MessageOutputPart) bool {
			return p.Type == schema.ChatMessagePartTypeText && p.Text != ""
		})
		if !hasText {
			c.AssistantGenMultiContent = append([]schema.MessageOutputPart{
				{Type: schema.ChatMessagePartTypeText, Text: m.Content},
			}, m.AssistantGenMultiContent...)
		}
		c.Content = ""
		return &c, true
	}
	return m, false
}

func hasNonText(ps []schema.MessageInputPart) bool {
	return slices.ContainsFunc(ps, func(p schema.MessageInputPart) bool { return p.Type != schema.ChatMessagePartTypeText })
}

func isInputRole(r schema.RoleType) bool {
	return r == schema.User || r == msg.RoleDeveloper
}

// joinInput is Content when set, else the text parts joined.
func joinInput(m *schema.Message) string {
	if m.Content != "" {
		return m.Content
	}
	var b strings.Builder
	for _, p := range m.UserInputMultiContent {
		if p.Type == schema.ChatMessagePartTypeText {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}
