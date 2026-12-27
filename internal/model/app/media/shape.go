package media

import (
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/llm"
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
func ShapeForModel(input []*llm.Message) []*llm.Message {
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

func shapeMessage(m *llm.Message) (*llm.Message, bool) {
	if m == nil {
		return m, false
	}
	switch {
	case m.Role == llm.Tool:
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
	case m.Role == llm.Assistant && slices.ContainsFunc(m.AssistantGenMultiContent, func(p llm.MessageOutputPart) bool { return p.Image != nil }):
		if m.Content == "" {
			return m, false
		}
		c := *m
		hasText := slices.ContainsFunc(m.AssistantGenMultiContent, func(p llm.MessageOutputPart) bool {
			return p.Type == llm.ChatMessagePartTypeText && p.Text != ""
		})
		if !hasText {
			c.AssistantGenMultiContent = append([]llm.MessageOutputPart{
				{Type: llm.ChatMessagePartTypeText, Text: m.Content},
			}, m.AssistantGenMultiContent...)
		}
		c.Content = ""
		return &c, true
	}
	return m, false
}

func hasNonText(ps []llm.MessageInputPart) bool {
	return slices.ContainsFunc(ps, func(p llm.MessageInputPart) bool { return p.Type != llm.ChatMessagePartTypeText })
}

func isInputRole(r llm.RoleType) bool {
	return r == llm.User || r == msg.RoleDeveloper
}

// joinInput is Content when set, else the text parts joined.
func joinInput(m *llm.Message) string {
	if m.Content != "" {
		return m.Content
	}
	var b strings.Builder
	for _, p := range m.UserInputMultiContent {
		if p.Type == llm.ChatMessagePartTypeText {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}
