package anthropic

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/packages/param"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/domain"
)

// claudeRequest is the request for in and the canonical prefix digest to stamp
// on any thinking reply it produces.
func (m *claudeModel) claudeRequest(in []*llm.Message, opts []llm.ModelOption) (anthropic.MessageNewParams, string, error) {
	o := llm.GetCommonOptions(&llm.Options{Tools: m.tools}, opts...)
	// The model is the candidate's: its origin stamps the reply, and the
	// thinking goes back only to it.
	p := anthropic.MessageNewParams{Model: anthropic.Model(m.cfg.Upstream)}
	// The router's budget wins: a window rejection retries with a smaller
	// MaxOutput (claudeFit), which a call's own option must not undo.
	switch {
	case m.cfg.MaxOutput > 0:
		p.MaxTokens = int64(m.cfg.MaxOutput)
	case o.MaxTokens != nil:
		p.MaxTokens = int64(*o.MaxTokens)
	default:
		p.MaxTokens = int64(claudeDefaultMaxOutput(m.cfg.Caps.Limits.MaxOutput))
	}
	if o.Temperature != nil {
		p.Temperature = param.NewOpt(float64(*o.Temperature))
	}
	if o.TopP != nil {
		p.TopP = param.NewOpt(float64(*o.TopP))
	}
	if len(o.Stop) > 0 {
		p.StopSequences = o.Stop
	}
	var err error
	if p.Tools, err = claudeTools(o.Tools); err != nil {
		return p, "", err
	}
	if m.cfg.Search != nil {
		p.Tools = append(p.Tools, anthropic.ToolUnionParam{OfWebSearchTool20250305: claudeWebSearch(m.cfg.Search)})
	}
	var prefix string
	if p.System, p.Messages, prefix, err = claudeMessages(in, p.Tools, m.cfg.Params); err != nil {
		return p, "", err
	}
	if len(p.Tools) > 0 && o.ToolChoice != nil {
		if p.ToolChoice, err = claudeToolChoice(*o.ToolChoice, o.AllowedToolNames, p.Tools); err != nil {
			return p, "", err
		}
	}
	if m.cfg.UserID != "" {
		p.Metadata.UserID = param.NewOpt(claudeUserID(m.cfg.UserID))
	}
	claudeThinking(m.cfg, &p)
	if m.schema != nil {
		p.OutputConfig.Format = anthropic.JSONOutputFormatParam{Schema: m.schema}
	}
	claudeBreakpoints(&p)
	return p, prefix, nil
}

// claudeUserID formats an opaque end-user hash into Anthropic's metadata.user_id
// value, carrying a deterministic RFC 4122 v4-shaped session UUID derived from
// the same user hash so upstream gateways keying cache stickiness on either the
// full user_id or a session UUID keep the user's requests on one cache domain.
func claudeUserID(id string) string {
	sum := sha256.Sum256([]byte("mochy/anthropic-user-id/v1:" + id))
	sum[6] = (sum[6] & 0x0f) | 0x40
	sum[8] = (sum[8] & 0x3f) | 0x80
	return fmt.Sprintf("user_%s_session_%08x-%04x-%04x-%04x-%012x",
		id, sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// claudeBreakpoints marks the request's cache breakpoints, the API's four,
// so each request reuses the previous one's prefix: the system prompt's
// last block, the last client tool, the last block of the first message
// and the last block of the last message. The first message is the
// context snapshot when the request has one: marking it caches the head
// every request of the epoch shares, a summary request and a fork's
// included, however far the last message has moved past the blocks the
// API looks back over.
func claudeBreakpoints(p *anthropic.MessageNewParams) {
	if n := len(p.System); n > 0 {
		p.System[n-1].CacheControl = anthropic.NewCacheControlEphemeralParam()
	}
	for i := len(p.Tools) - 1; i >= 0; i-- {
		if p.Tools[i].OfTool != nil {
			p.Tools[i].OfTool.CacheControl = anthropic.NewCacheControlEphemeralParam()
			break
		}
	}
	n := len(p.Messages)
	if n > 1 {
		claudeMarkLast(p.Messages[0].Content)
	}
	if n > 0 {
		claudeMarkLast(p.Messages[n-1].Content)
	}
}

// claudeMarkLast marks the last of blocks as a cache breakpoint when it is
// a block that takes one; an empty text block does not, the API refuses to
// cache it.
func claudeMarkLast(blocks []anthropic.ContentBlockParamUnion) {
	if len(blocks) == 0 {
		return
	}
	b := blocks[len(blocks)-1]
	ctrl := anthropic.NewCacheControlEphemeralParam()
	switch {
	case b.OfText != nil:
		if b.OfText.Text != "" {
			b.OfText.CacheControl = ctrl
		}
	case b.OfImage != nil:
		b.OfImage.CacheControl = ctrl
	case b.OfToolResult != nil:
		b.OfToolResult.CacheControl = ctrl
	case b.OfToolUse != nil:
		b.OfToolUse.CacheControl = ctrl
	}
}

// claudeTools is the request's client tools, built fresh for each request:
// input_schema carries the top level's properties (as *llm.OrderedSchemas to
// preserve property order) and required, as the old system did, and is an
// empty object for a tool without parameters.
func claudeTools(tools []*llm.ToolInfo) ([]anthropic.ToolUnionParam, error) {
	var out []anthropic.ToolUnionParam
	for _, t := range tools {
		if t == nil {
			return nil, errors.New("protocol: nil tool")
		}
		s, err := t.ToJSONSchema()
		if err != nil {
			return nil, fmt.Errorf("protocol: tool %s schema: %w", t.Name, err)
		}
		in := anthropic.ToolInputSchemaParam{Type: "object"}
		if s != nil {
			in.Properties, in.Required = s.Properties, s.Required
		}
		out = append(out, anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{
			Name: t.Name, Description: param.NewOpt(t.Desc), InputSchema: in}})
	}
	return out, nil
}

// claudeToolChoice maps a call's tool choice: forbidden is none, allowed
// is auto (the API has no allowed list), forced is the one tool named or
// the only tool, else any.
func claudeToolChoice(c llm.ToolChoice, allowed []string, tools []anthropic.ToolUnionParam) (anthropic.ToolChoiceUnionParam, error) {
	switch c {
	case llm.ToolChoiceForbidden:
		none := anthropic.NewToolChoiceNoneParam()
		return anthropic.ToolChoiceUnionParam{OfNone: &none}, nil
	case llm.ToolChoiceAllowed:
		if len(allowed) > 0 {
			return anthropic.ToolChoiceUnionParam{}, errors.New("protocol: the Messages API takes no allowed tool names")
		}
		return anthropic.ToolChoiceUnionParam{OfAuto: &anthropic.ToolChoiceAutoParam{}}, nil
	case llm.ToolChoiceForced:
		name := ""
		switch {
		case len(allowed) > 1:
			return anthropic.ToolChoiceUnionParam{}, errors.New("protocol: the Messages API forces one tool at most")
		case len(allowed) == 1:
			name = allowed[0]
			if !claudeHasTool(tools, name) {
				return anthropic.ToolChoiceUnionParam{}, fmt.Errorf("protocol: forced tool %q is not in the request", name)
			}
		case len(tools) == 1 && tools[0].GetName() != nil:
			name = *tools[0].GetName()
		}
		if name != "" {
			return anthropic.ToolChoiceParamOfTool(name), nil
		}
		return anthropic.ToolChoiceUnionParam{OfAny: &anthropic.ToolChoiceAnyParam{}}, nil
	}
	return anthropic.ToolChoiceUnionParam{}, fmt.Errorf("protocol: tool choice %q is not supported", c)
}

func claudeHasTool(tools []anthropic.ToolUnionParam, name string) bool {
	for _, t := range tools {
		if n := t.GetName(); n != nil && *n == name {
			return true
		}
	}
	return false
}

// claudeMessages splits in into the system prompt (leading non-empty system
// text), the messages, and the canonical prefix digest for this request.
// Adjacent tool results of one round merge into one user message and adjacent
// system messages into one; empty messages (zero content blocks after stripping
// foreign/invalidated thinking or zero-length text) are skipped without merging
// ordinary adjacent user messages.
func claudeMessages(in []*llm.Message, tools []anthropic.ToolUnionParam, params domain.DialectParams) (
	[]anthropic.TextBlockParam, []anthropic.MessageParam, string, error) {
	if len(in) == 0 {
		return nil, nil, "", errors.New("input is empty")
	}
	sawSystem := false
	first := 0
	for first < len(in) && (in[first] == nil || in[first].Role == llm.System) {
		if in[first] != nil {
			sawSystem = true
		}
		first++
	}
	if first == len(in) {
		if sawSystem {
			return nil, nil, "", errors.New("only system message in input, require at least 1 user message")
		}
		return nil, nil, "", errors.New("input is empty")
	}
	if in[first].Role != llm.User && in[first].Role != codec.RoleDeveloper {
		return nil, nil, "", errors.New("first non-system message should be user message")
	}
	var system []anthropic.TextBlockParam
	for _, m := range in[:first] {
		if m != nil && m.Content != "" {
			system = append(system, anthropic.TextBlockParam{Text: m.Content})
		}
	}

	// Prepare each non-nil message once so Pass 1 (prefix verification) and
	// Pass 2 (wire assembly) share the exact same converted blocks.
	type preparedMsg struct {
		msg         *llm.Message
		plain       []anthropic.ContentBlockParamUnion
		skeleton    []anthropic.ContentBlockParamUnion
		hasSkeleton bool
	}
	prep := make([]preparedMsg, 0, len(in)-first)
	for i := first; i < len(in); i++ {
		m := in[i]
		if m == nil {
			continue
		}
		content, err := claudeContent(m)
		if err != nil {
			return nil, nil, "", fmt.Errorf("convert schema message fail: %w", err)
		}
		pm := preparedMsg{
			msg:   m,
			plain: append(content, claudeCalls(m.ToolCalls)...),
		}
		if m.Role == llm.Assistant {
			if ordered, ok := claudeOrderedParts(m); ok {
				pm.plain = ordered
			}
			pm.skeleton, pm.hasSkeleton = assistantBlocks(m)
		}
		prep = append(prep, pm)
	}

	// Pass 1: roll the canonical non-thinking prefix hash to verify stored
	// claude_prefix digests and advance thinkingFrom past any lost or
	// prefix-mismatched assistant reply.
	hasher := newClaudePrefixHasher(system, tools, params)
	from := 0
	usedSkeletonBefore := false
	var pending *anthropic.MessageParam
	flushPending := func() {
		if pending != nil {
			hasher.writeMessage(*pending)
			pending = nil
		}
	}
	appendToHasher := func(role llm.RoleType, blocks []anthropic.ContentBlockParamUnion) {
		if len(blocks) == 0 {
			return
		}
		mp := claudeMessageParam(role, blocks)
		if pending != nil && canMergeClaude(mp, *pending) {
			pending.Content = append(pending.Content, mp.Content...)
			return
		}
		flushPending()
		cp := mp
		pending = &cp
	}
	for i, pm := range prep {
		m := pm.msg
		if m.Role == llm.Assistant {
			stored, _ := m.Extra[claudePrefixKey].(string)
			lost := claudeLost(m)
			if stored != "" || lost {
				flushPending()
				if lost || (stored != "" && stored != hasher.sum()) {
					from = i + 1
					if usedSkeletonBefore {
						// Earlier interleaved replies now fall before from and
						// will be emitted in plain order; re-hash prep[:i] in
						// plain order so subsequent prefixes match the wire.
						hasher = newClaudePrefixHasher(system, tools, params)
						pending = nil
						for _, prev := range prep[:i] {
							appendToHasher(prev.msg.Role, prev.plain)
						}
						flushPending()
						usedSkeletonBefore = false
					}
				}
			}
		}
		blocks := pm.plain
		if m.Role == llm.Assistant && i >= from && pm.hasSkeleton {
			blocks = pm.skeleton
			usedSkeletonBefore = true
		}
		appendToHasher(m.Role, blocks)
	}
	flushPending()
	finalPrefix := hasher.sum()

	// Pass 2: assemble wire messages from the prepared blocks, omitting
	// zero-block messages and replaying thinking only for i >= from.
	var out []anthropic.MessageParam
	for i, pm := range prep {
		m := pm.msg
		blocks := pm.plain
		if m.Role == llm.Assistant && i >= from {
			if pm.hasSkeleton {
				blocks = pm.skeleton
			} else if sig, _ := m.Extra[claudeSignature].(string); sig != "" && m.ReasoningContent != "" {
				blocks = append([]anthropic.ContentBlockParamUnion{anthropic.NewThinkingBlock(sig, m.ReasoningContent)}, pm.plain...)
			}
		}
		if len(blocks) == 0 {
			continue
		}
		mp := claudeMessageParam(m.Role, blocks)
		if n := len(out); n > 0 && canMergeClaude(mp, out[n-1]) {
			out[n-1].Content = append(out[n-1].Content, mp.Content...)
			continue
		}
		out = append(out, mp)
	}
	if len(out) == 0 {
		if first > 0 {
			return nil, nil, "", errors.New("only system message in input, require at least 1 user message")
		}
		return nil, nil, "", errors.New("input is empty")
	}
	if out[0].Role != anthropic.MessageParamRoleUser {
		return nil, nil, "", errors.New("first non-system message should be user message")
	}
	return system, out, finalPrefix, nil
}

func canMergeClaude(mp, prev anthropic.MessageParam) bool {
	return (claudeResults(mp) && claudeResults(prev)) ||
		(mp.Role == anthropic.MessageParamRoleSystem && prev.Role == anthropic.MessageParamRoleSystem)
}

func claudeMessageParam(role llm.RoleType, blocks []anthropic.ContentBlockParamUnion) anthropic.MessageParam {
	switch role {
	case llm.Assistant:
		return anthropic.NewAssistantMessage(blocks...)
	case llm.System:
		return anthropic.MessageParam{Role: anthropic.MessageParamRoleSystem, Content: blocks}
	}
	return anthropic.NewUserMessage(blocks...)
}

// claudeResults reports a user message of tool results only.
func claudeResults(mp anthropic.MessageParam) bool {
	if mp.Role != anthropic.MessageParamRoleUser || len(mp.Content) == 0 {
		return false
	}
	for _, b := range mp.Content {
		if b.OfToolResult == nil {
			return false
		}
	}
	return true
}

// claudeContent is a message's content blocks: its input parts, its
// output parts (reasoning parts skipped: their signatures are bound to no
// origin or endpoint, and the API takes only its own), or its text.
func claudeContent(m *llm.Message) ([]anthropic.ContentBlockParamUnion, error) {
	switch {
	case len(m.UserInputMultiContent) > 0 && len(m.AssistantGenMultiContent) > 0:
		return nil, errors.New("a message cannot contain both UserInputMultiContent and AssistantGenMultiContent")
	case len(m.UserInputMultiContent) > 0:
		switch m.Role {
		case llm.Tool:
			return claudeToolResult(m.ToolCallID, m.UserInputMultiContent)
		case llm.User, codec.RoleDeveloper:
			return claudeInputParts(m.UserInputMultiContent)
		}
		return nil, fmt.Errorf("user input multi content only support user role, got %s", m.Role)
	case len(m.AssistantGenMultiContent) > 0:
		if m.Role != llm.Assistant {
			return nil, fmt.Errorf("assistant gen multi content only support assistant role, got %s", m.Role)
		}
		return claudeOutputParts(m.AssistantGenMultiContent)
	case m.Role == llm.Tool && m.Content == "":
		// A result with no output still answers its call; the API takes a
		// result without content, never an empty text block.
		return []anthropic.ContentBlockParamUnion{{OfToolResult: &anthropic.ToolResultBlockParam{
			ToolUseID: m.ToolCallID, IsError: param.NewOpt(false)}}}, nil
	case m.Role == llm.Tool:
		return []anthropic.ContentBlockParamUnion{anthropic.NewToolResultBlock(m.ToolCallID, m.Content, false)}, nil
	case m.Content != "":
		return []anthropic.ContentBlockParamUnion{anthropic.NewTextBlock(m.Content)}, nil
	}
	return nil, nil
}

func claudeInputParts(parts []llm.MessageInputPart) ([]anthropic.ContentBlockParamUnion, error) {
	var out []anthropic.ContentBlockParamUnion
	for _, p := range parts {
		switch p.Type {
		case llm.ChatMessagePartTypeText:
			if p.Text == "" {
				continue
			}
			out = append(out, anthropic.NewTextBlock(p.Text))
		case llm.ChatMessagePartTypeImageURL:
			if p.Image == nil {
				return nil, errors.New("image field must not be nil when Type is ChatMessagePartTypeImageURL in user message")
			}
			b, err := claudeImage(p.Image.MessagePartCommon)
			if err != nil {
				return nil, err
			}
			out = append(out, b)
		default:
			return nil, fmt.Errorf("anthropic message type not supported: %s", p.Type)
		}
	}
	return out, nil
}

func claudeOutputParts(parts []llm.MessageOutputPart) ([]anthropic.ContentBlockParamUnion, error) {
	var out []anthropic.ContentBlockParamUnion
	for _, p := range parts {
		switch p.Type {
		case llm.ChatMessagePartTypeText:
			if p.Text == "" {
				continue
			}
			out = append(out, anthropic.NewTextBlock(p.Text))
		case llm.ChatMessagePartTypeImageURL:
			if p.Image == nil {
				return nil, errors.New("image field must not be nil when Type is ChatMessagePartTypeImageURL in assistant message")
			}
			b, err := claudeImage(p.Image.MessagePartCommon)
			if err != nil {
				return nil, err
			}
			out = append(out, b)
		case llm.ChatMessagePartTypeReasoning:
		default:
			return nil, fmt.Errorf("anthropic message type not supported: %s", p.Type)
		}
	}
	return out, nil
}

// claudeToolResult is one result with its text and images.
func claudeToolResult(callID string, parts []llm.MessageInputPart) ([]anthropic.ContentBlockParamUnion, error) {
	r := &anthropic.ToolResultBlockParam{ToolUseID: callID}
	for _, p := range parts {
		switch p.Type {
		case llm.ChatMessagePartTypeText:
			if p.Text == "" {
				continue
			}
			r.Content = append(r.Content, anthropic.ToolResultBlockParamContentUnion{OfText: &anthropic.TextBlockParam{Text: p.Text}})
		case llm.ChatMessagePartTypeImageURL:
			if p.Image == nil {
				return nil, errors.New("image field must not be nil when Type is ChatMessagePartTypeImageURL in tool message")
			}
			b, err := claudeImage(p.Image.MessagePartCommon)
			if err != nil {
				return nil, err
			}
			r.Content = append(r.Content, anthropic.ToolResultBlockParamContentUnion{OfImage: b.OfImage})
		default:
			return nil, fmt.Errorf("anthropic message type not supported: %s", p.Type)
		}
	}
	return []anthropic.ContentBlockParamUnion{{OfToolResult: r}}, nil
}

// claudeImage is an image by URL, or as raw base64 with its MIME type.
func claudeImage(c llm.MessagePartCommon) (anthropic.ContentBlockParamUnion, error) {
	switch {
	case c.URL != nil && *c.URL != "":
		return anthropic.NewImageBlock(anthropic.URLImageSourceParam{URL: *c.URL}), nil
	case c.Base64Data != nil && *c.Base64Data != "":
		if c.MIMEType == "" {
			return anthropic.ContentBlockParamUnion{}, errors.New("image part must have MIMEType when use Base64Data")
		}
		if strings.HasPrefix(*c.Base64Data, "data:") {
			return anthropic.ContentBlockParamUnion{}, errors.New("Base64Data should be a raw base64 string, but it has a 'data:' prefix")
		}
		return anthropic.NewImageBlockBase64(c.MIMEType, *c.Base64Data), nil
	}
	return anthropic.ContentBlockParamUnion{}, errors.New("image part must have either a URL or Base64Data")
}

// claudeCalls is a reply's tool calls, their arguments sent as they are
// ({} for none).
func claudeCalls(calls []llm.ToolCall) []anthropic.ContentBlockParamUnion {
	var out []anthropic.ContentBlockParamUnion
	for _, c := range calls {
		out = append(out, claudeCall(c))
	}
	return out
}

func claudeCall(c llm.ToolCall) anthropic.ContentBlockParamUnion {
	args := c.Function.Arguments
	if args == "" {
		args = "{}"
	}
	return anthropic.NewToolUseBlock(c.ID, json.RawMessage(args), c.Function.Name)
}
