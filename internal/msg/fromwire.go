package msg

import (
	"fmt"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// FromWire restores the message of a stored node. Extras whose key is no
// longer registered in r are dropped and counted. Meta.Kind is always set.
func FromWire(r *wire.Registry, n wire.Node) (Node, error) {
	extra, err := r.Decode(n.Extras)
	if err != nil {
		return Node{}, fmt.Errorf("node %s: %w", n.ID, err)
	}
	if n.Extras.Origin != "" {
		if extra == nil {
			extra = map[string]any{}
		}
		extra[OriginKey] = n.Extras.Origin
	}
	out := Node{ID: n.ID, Meta: NodeMeta{Kind: n.Role, Origin: n.Origin, Annotations: n.Annotations, Notices: n.Notices,
		Incomplete: n.Incomplete, Superseded: n.Superseded, ClientID: n.ClientID, Usage: n.Usage,
		FinishReason: n.FinishReason, ReasoningMs: n.ReasoningMs, Timing: n.Timing, Display: n.Display}}
	var m *llm.Message
	switch n.Role {
	case wire.RoleUser:
		m, err = inputMessage(llm.User, n.Parts)
	case wire.RoleInjection:
		m, err = inputMessage(RoleDeveloper, n.Parts)
	case wire.RoleAssistant:
		m, err = assistantMessage(n.Parts)
	case wire.RoleTool:
		m, err = toolMessage(&out.Meta, n.Parts)
	default:
		err = fmt.Errorf("%w: role %q", ErrUnsupported, n.Role)
	}
	if err != nil {
		return Node{}, fmt.Errorf("node %s: %w", n.ID, err)
	}
	m.Extra = extra
	out.Msg = m
	return out, nil
}

// UserInput is the user message of input content: text, images and
// files, as FromWire restores a user node holding it, except that an image
// quoting an attachment carries that reference (InputQuotedRef) for
// admission to resolve. Input carries no provider Extras, so it needs no
// registry.
func UserInput(parts wire.Parts) (*llm.Message, error) {
	m, err := inputMessage(llm.User, parts)
	if err != nil || len(m.UserInputMultiContent) != len(parts) {
		return m, err
	}
	for i, p := range parts {
		if img, ok := p.(wire.Image); ok && !img.QuotedRef.IsZero() {
			SetInputQuotedRef(&m.UserInputMultiContent[i], img.QuotedRef)
		}
	}
	return m, nil
}

func inputMessage(role llm.RoleType, parts wire.Parts) (*llm.Message, error) {
	m := &llm.Message{Role: role}
	if len(parts) == 1 {
		if t, ok := parts[0].(wire.Text); ok {
			m.Content = t.Text
			return m, nil
		}
	}
	in, err := inputMultiOf(parts)
	m.UserInputMultiContent = in
	return m, err
}

func toolMessage(meta *NodeMeta, parts wire.Parts) (*llm.Message, error) {
	if len(parts) == 0 {
		return nil, fmt.Errorf("%w: tool node without a result", ErrUnsupported)
	}
	res, ok := parts[0].(wire.ToolResult)
	if !ok {
		return nil, fmt.Errorf("%w: tool node starts with %T", ErrUnsupported, parts[0])
	}
	meta.IsError = res.Status != wire.ToolOK
	if res.Status != wire.ToolOK && res.Status != wire.ToolError {
		meta.Status = res.Status
	}
	meta.Spill = res.Spill
	meta.File = res.File
	in, err := inputMultiOf(parts[1:])
	return &llm.Message{Role: llm.Tool, Content: res.Content, ToolCallID: res.CallID,
		ToolName: res.Name, UserInputMultiContent: in}, err
}

func inputMultiOf(parts wire.Parts) ([]llm.MessageInputPart, error) {
	var out []llm.MessageInputPart
	for _, p := range parts {
		switch p := p.(type) {
		case wire.Text:
			out = append(out, llm.MessageInputPart{Type: llm.ChatMessagePartTypeText, Text: p.Text})
		case wire.Image:
			ip := llm.MessageInputPart{Type: llm.ChatMessagePartTypeImageURL,
				Image: &llm.MessageInputImage{MessagePartCommon: llm.MessagePartCommon{MIMEType: p.Mime}}}
			if p.Data != "" {
				data := p.Data
				ip.Image.Base64Data = &data
			} else if p.Key != "" {
				SetInputBlobKey(&ip, p.Key)
			}
			SetInputFileID(&ip, p.FileID)
			SetInputFileSize(&ip, p.Size)
			out = append(out, ip)
		case wire.File:
			ip := llm.MessageInputPart{Type: llm.ChatMessagePartTypeFileURL,
				File: &llm.MessageInputFile{MessagePartCommon: llm.MessagePartCommon{MIMEType: p.Mime}, Name: p.Name}}
			if p.Key != "" {
				SetInputBlobKey(&ip, p.Key)
			}
			SetInputFileID(&ip, p.FileID)
			SetInputFileSize(&ip, p.Size)
			SetInputFileInternal(&ip, p.Internal)
			out = append(out, ip)
		default:
			return nil, fmt.Errorf("%w: %T in input content", ErrUnsupported, p)
		}
	}
	return out, nil
}

// assistantMessage uses Content and ReasoningContent when they say
// everything (at most one unsigned reasoning, then at most one text) and
// AssistantGenMultiContent otherwise. Tool calls follow the content.
func assistantMessage(parts wire.Parts) (*llm.Message, error) {
	m := &llm.Message{Role: llm.Assistant}
	var body wire.Parts
	for _, p := range parts {
		switch p := p.(type) {
		case wire.ToolCall:
			m.ToolCalls = append(m.ToolCalls, llm.ToolCall{ID: p.CallID, Type: "function", Index: p.Index,
				Function: llm.FunctionCall{Name: p.Name, Arguments: p.Args}})
		case wire.Text, wire.Reasoning, wire.Image:
			body = append(body, p)
		default:
			return nil, fmt.Errorf("%w: %T in assistant content", ErrUnsupported, p)
		}
	}
	if reasoning, text, ok := wire.SimpleAssistantBody(body); ok {
		m.ReasoningContent, m.Content = reasoning, text
		return m, nil
	}
	for _, p := range body {
		var op llm.MessageOutputPart
		switch p := p.(type) {
		case wire.Text:
			op = llm.MessageOutputPart{Type: llm.ChatMessagePartTypeText, Text: p.Text}
		case wire.Reasoning:
			op = llm.MessageOutputPart{Type: llm.ChatMessagePartTypeReasoning,
				Reasoning: &llm.MessageOutputReasoning{Text: p.Text, Signature: p.Signature}}
		case wire.Image:
			op = llm.MessageOutputPart{Type: llm.ChatMessagePartTypeImageURL,
				Image: &llm.MessageOutputImage{MessagePartCommon: llm.MessagePartCommon{MIMEType: p.Mime}}}
			if p.Key != "" {
				SetOutputBlobKey(&op, p.Key)
			}
			SetOutputFileID(&op, p.FileID)
			SetOutputFileSize(&op, p.Size)
		}
		m.AssistantGenMultiContent = append(m.AssistantGenMultiContent, op)
	}
	return m, nil
}
