package msg

import (
	"fmt"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// ToWire converts n to its stored form. Provider Extras are kept only for
// keys registered in r; other keys, and Extras on parts and tool calls, are
// dropped, each counted in r and reported to its OnWriteDrop hook.
// Transport-only fields (ResponseMeta, Name, stream indexes, image detail)
// are not history and are not stored. NUL in any stored text becomes
// U+FFFD.
func ToWire(r *wire.Registry, n Node) (wire.Node, error) {
	if n.Msg == nil {
		return wire.Node{}, fmt.Errorf("%w: node %s has no message", ErrUnsupported, n.ID)
	}
	role, err := kindOf(n)
	if err != nil {
		return wire.Node{}, err
	}
	origin, _ := n.Msg.Extra[OriginKey].(string)
	var parts wire.Parts
	switch role {
	case wire.RoleAssistant:
		parts, err = assistantParts(r, origin, n.Msg)
	case wire.RoleTool:
		parts, err = toolParts(r, origin, n)
	default:
		parts, err = inputParts(r, origin, n.Msg)
	}
	if err != nil {
		return wire.Node{}, fmt.Errorf("node %s: %w", n.ID, err)
	}
	var callIDs []string
	if role == wire.RoleAssistant && len(n.Msg.ToolCalls) > 0 {
		callIDs = make([]string, len(n.Msg.ToolCalls))
		for i, tc := range n.Msg.ToolCalls {
			callIDs[i] = tc.ID
		}
	}
	extras, err := encodeExtras(r, origin, n.Msg.Extra, callIDs)
	if err != nil {
		return wire.Node{}, fmt.Errorf("node %s: %w", n.ID, err)
	}
	return wire.Sanitized(wire.Node{ID: n.ID, Role: role, Parts: parts, Origin: n.Meta.Origin,
		Annotations: n.Meta.Annotations, Extras: extras, Notices: n.Meta.Notices,
		Incomplete: n.Meta.Incomplete, Superseded: n.Meta.Superseded, ClientID: n.Meta.ClientID, Usage: n.Meta.Usage,
		FinishReason: n.Meta.FinishReason, ReasoningMs: n.Meta.ReasoningMs, Timing: n.Meta.Timing, Display: n.Meta.Display}), nil
}

// kindOf checks that Meta.Kind agrees with the message role and returns the
// wire role.
func kindOf(n Node) (wire.Role, error) {
	want := map[llm.RoleType]wire.Role{llm.User: wire.RoleUser, RoleDeveloper: wire.RoleInjection,
		llm.Assistant: wire.RoleAssistant, llm.Tool: wire.RoleTool}[n.Msg.Role]
	kind := n.Meta.Kind
	if kind == "" {
		kind = want
	}
	ok := kind != "" && (kind == want || kind == wire.RoleInjection && want == wire.RoleUser)
	if !ok {
		return "", fmt.Errorf("%w: role %q as kind %q", ErrUnsupported, n.Msg.Role, n.Meta.Kind)
	}
	if kind != wire.RoleTool && (n.Meta.IsError || n.Meta.Status != "" || n.Meta.Spill != nil || n.Meta.File != nil) {
		return "", fmt.Errorf("%w: tool result fields on a %s node", ErrUnsupported, kind)
	}
	if kind != wire.RoleInjection && len(n.Meta.Notices) > 0 {
		return "", fmt.Errorf("%w: file notices on a %s node", ErrUnsupported, kind)
	}
	return kind, nil
}

func encodeExtras(r *wire.Registry, origin string, extra map[string]any, callIDs []string) (wire.Extras, error) {
	values := make(map[string]any, len(extra))
	for k, v := range extra {
		if k != OriginKey && k != inputNoticeKey {
			values[k] = v
		}
	}
	return r.EncodeWithCalls(origin, values, callIDs)
}

// dropExtra discards the Extras of a part or tool call: only a message's
// own Extras are stored. BlobKeyExtra is the server's internal blob key on
// media parts and is encoded into wire.Image/wire.File rather than dropped.
func dropExtra(r *wire.Registry, origin string, m map[string]any) {
	for k := range m {
		if k == BlobKeyExtra || k == FileIDExtra || k == FileSizeExtra || k == FileInternalExtra {
			continue
		}
		r.DropWritten(origin, k)
	}
}

func assistantParts(r *wire.Registry, origin string, m *llm.Message) (wire.Parts, error) {
	if len(m.UserInputMultiContent) > 0 {
		return nil, fmt.Errorf("%w: input content on an assistant message", ErrUnsupported)
	}
	var parts wire.Parts
	if len(m.AssistantGenMultiContent) > 0 {
		if m.Content != "" {
			return nil, fmt.Errorf("%w: both Content and AssistantGenMultiContent set", ErrUnsupported)
		}
		// A reply that thought, then generated parts (a Gemini image
		// round): the thinking came first.
		if m.ReasoningContent != "" {
			parts = append(parts, wire.Reasoning{Text: m.ReasoningContent})
		}
		for _, p := range m.AssistantGenMultiContent {
			wp, err := outputPart(p)
			if err != nil {
				return nil, err
			}
			dropExtra(r, origin, p.Extra)
			parts = append(parts, wp)
		}
	} else {
		if m.ReasoningContent != "" {
			parts = append(parts, wire.Reasoning{Text: m.ReasoningContent})
		}
		if m.Content != "" {
			parts = append(parts, wire.Text{Text: m.Content})
		}
	}
	for _, tc := range m.ToolCalls {
		dropExtra(r, origin, tc.Extra)
		parts = append(parts, wire.ToolCall{CallID: tc.ID, Name: tc.Function.Name, Args: tc.Function.Arguments, Index: tc.Index})
	}
	return parts, nil
}

func outputPart(p llm.MessageOutputPart) (wire.Part, error) {
	switch {
	case p.Type == llm.ChatMessagePartTypeText:
		return wire.Text{Text: p.Text}, nil
	case p.Type == llm.ChatMessagePartTypeReasoning && p.Reasoning != nil:
		return wire.Reasoning{Text: p.Reasoning.Text, Signature: p.Reasoning.Signature}, nil
	case p.Type == llm.ChatMessagePartTypeImageURL && p.Image != nil:
		key, err := blobOf(p.Image.MessagePartCommon, p.Extra)
		return wire.Image{Key: key, FileID: OutputFileID(p), Size: OutputFileSize(p), Mime: p.Image.MIMEType}, err
	}
	return nil, fmt.Errorf("%w: output part %q", ErrUnsupported, p.Type)
}

// inputParts converts user and injection content.
func inputParts(r *wire.Registry, origin string, m *llm.Message) (wire.Parts, error) {
	if len(m.AssistantGenMultiContent) > 0 ||
		m.ReasoningContent != "" || len(m.ToolCalls) > 0 {
		return nil, fmt.Errorf("%w: output content on a user message", ErrUnsupported)
	}
	if len(m.UserInputMultiContent) > 0 && m.Content != "" {
		return nil, fmt.Errorf("%w: both Content and UserInputMultiContent set", ErrUnsupported)
	}
	if m.Content != "" {
		return wire.Parts{wire.Text{Text: m.Content}}, nil
	}
	return inputMulti(r, origin, m.UserInputMultiContent)
}

// toolParts converts a tool result: Content is the result text, and
// UserInputMultiContent carries what the tool returned besides it.
func toolParts(r *wire.Registry, origin string, n Node) (wire.Parts, error) {
	m := n.Msg
	if m.ToolCallID == "" {
		return nil, fmt.Errorf("%w: tool message without a call id", ErrUnsupported)
	}
	if len(m.AssistantGenMultiContent) > 0 ||
		m.ReasoningContent != "" || len(m.ToolCalls) > 0 {
		return nil, fmt.Errorf("%w: output content on a tool message", ErrUnsupported)
	}
	status := wire.ToolOK
	switch s := n.Meta.Status; {
	case s == wire.ToolInterrupted || s == wire.ToolCancelled:
		if !n.Meta.IsError {
			return nil, fmt.Errorf("%w: status %q without IsError", ErrUnsupported, s)
		}
		status = s
	case s != "":
		return nil, fmt.Errorf("%w: tool status %q", ErrUnsupported, s)
	case n.Meta.IsError:
		status = wire.ToolError
	}
	rest, err := inputMulti(r, origin, m.UserInputMultiContent)
	if err != nil {
		return nil, err
	}
	res := wire.ToolResult{CallID: m.ToolCallID, Name: m.ToolName, Status: status,
		Content: m.Content, Spill: n.Meta.Spill, File: n.Meta.File}
	return append(wire.Parts{res}, rest...), nil
}

func inputMulti(r *wire.Registry, origin string, in []llm.MessageInputPart) (wire.Parts, error) {
	var parts wire.Parts
	for _, p := range in {
		wp, err := inputPart(p)
		if err != nil {
			return nil, err
		}
		dropExtra(r, origin, p.Extra)
		parts = append(parts, wp)
	}
	return parts, nil
}

func inputPart(p llm.MessageInputPart) (wire.Part, error) {
	switch {
	case p.Type == llm.ChatMessagePartTypeText:
		return wire.Text{Text: p.Text}, nil
	case p.Type == llm.ChatMessagePartTypeImageURL && p.Image != nil:
		_, keyed := blobKeyFrom(p.Extra)
		if c := p.Image.MessagePartCommon; c.Base64Data != nil && c.URL == nil && !keyed && *c.Base64Data != "" {
			return wire.Image{Mime: c.MIMEType, Data: *c.Base64Data}, nil
		}
		key, err := blobOf(p.Image.MessagePartCommon, p.Extra)
		return wire.Image{Key: key, FileID: InputFileID(p), Size: InputFileSize(p), Mime: p.Image.MIMEType}, err
	case p.Type == llm.ChatMessagePartTypeFileURL && p.File != nil:
		key, err := blobOf(p.File.MessagePartCommon, p.Extra)
		return wire.File{Key: key, FileID: InputFileID(p), Name: p.File.Name, Mime: p.File.MIMEType, Size: InputFileSize(p), Internal: InputFileInternal(p)}, err
	}
	return nil, fmt.Errorf("%w: input part %q", ErrUnsupported, p.Type)
}

// blobOf returns the blob key a part's extra records; history never stores
// URLs, and bytes only as an input image whose store failed (inputPart).
func blobOf(c llm.MessagePartCommon, extra map[string]any) (string, error) {
	if c.URL != nil {
		return "", fmt.Errorf("%w: media URL %q is not a blob reference", ErrUnsupported, *c.URL)
	}
	key, ok := blobKeyFrom(extra)
	if c.Base64Data != nil || !ok {
		return "", fmt.Errorf("%w: media is not a blob reference", ErrUnsupported)
	}
	return key, nil
}
