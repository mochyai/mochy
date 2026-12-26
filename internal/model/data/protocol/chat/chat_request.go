package chat

import (
	"encoding/json"
	"errors"
	"fmt"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/shared"
)

// chatRequest builds a request from the history and the call's options.
// Tools a call passes replace the bound ones; a tool choice goes only with
// tools, and only as the call asks.
func (m *chatModel) chatRequest(in []*schema.Message, opts []einomodel.Option, stream bool) (
	openai.ChatCompletionNewParams, *einomodel.CallbackInput, error) {
	o := einomodel.GetCommonOptions(&einomodel.Options{Tools: m.tools}, opts...)
	cbIn := &einomodel.CallbackInput{Messages: in, Tools: o.Tools, Config: &einomodel.Config{Model: m.cfg.Upstream}}
	p := openai.ChatCompletionNewParams{Model: m.cfg.Upstream}
	tools, names, err := chatTools(o.Tools)
	if err != nil {
		return p, cbIn, err
	}
	for _, msg := range in {
		if msg == nil {
			continue
		}
		mp, err := m.chatMessageParam(msg)
		if err != nil {
			return p, cbIn, err
		}
		p.Messages = append(p.Messages, mp)
	}
	if len(tools) > 0 {
		p.Tools = tools
		if o.ToolChoice != nil {
			tc, err := chatToolChoice(*o.ToolChoice, o.AllowedToolNames, names)
			if err != nil {
				return p, cbIn, err
			}
			p.ToolChoice = tc
			cbIn.ToolChoice = o.ToolChoice
		}
	}
	if o.Temperature != nil {
		p.Temperature = param.NewOpt(float64(*o.Temperature))
		cbIn.Config.Temperature = *o.Temperature
	}
	if o.TopP != nil {
		p.TopP = param.NewOpt(float64(*o.TopP))
		cbIn.Config.TopP = *o.TopP
	}
	if o.MaxTokens != nil {
		p.MaxTokens = param.NewOpt(int64(*o.MaxTokens))
		cbIn.Config.MaxTokens = *o.MaxTokens
	}
	if len(o.Stop) > 0 {
		p.Stop = openai.ChatCompletionNewParamsStopUnion{OfStringArray: o.Stop}
		cbIn.Config.Stop = o.Stop
	}
	if stream {
		p.StreamOptions = openai.ChatCompletionStreamOptionsParam{IncludeUsage: param.NewOpt(true)}
	}
	if m.effort != "" {
		p.ReasoningEffort = shared.ReasoningEffort(m.effort)
	}
	if len(m.extras) > 0 {
		p.SetExtraFields(m.extras)
	}
	return p, cbIn, nil
}

// chatMessageParam is one history message as the API takes it (old acl
// toOpenAIMessage): input parts only on user and tool messages, output
// parts only on the assistant's, never both; reasoning parts are skipped.
func (m *chatModel) chatMessageParam(msg *schema.Message) (openai.ChatCompletionMessageParamUnion, error) {
	var none openai.ChatCompletionMessageParamUnion
	if len(msg.UserInputMultiContent) > 0 && len(msg.AssistantGenMultiContent) > 0 {
		return none, errors.New("protocol: a message carries both input and output parts")
	}
	if len(msg.UserInputMultiContent) > 0 && msg.Role != schema.User && msg.Role != codec.RoleDeveloper && msg.Role != schema.Tool {
		return none, fmt.Errorf("protocol: input parts on a %s message", msg.Role)
	}
	if len(msg.AssistantGenMultiContent) > 0 && msg.Role != schema.Assistant {
		return none, fmt.Errorf("protocol: output parts on a %s message", msg.Role)
	}
	if len(msg.UserInputMultiContent) > 0 && msg.Content != "" {
		return none, errors.New("protocol: a message carries both content and input parts")
	}
	switch msg.Role {
	case schema.System:
		p := &openai.ChatCompletionSystemMessageParam{}
		if msg.Content != "" {
			p.Content.OfString = param.NewOpt(msg.Content)
		}
		return openai.ChatCompletionMessageParamUnion{OfSystem: p}, nil
	case schema.User, codec.RoleDeveloper:
		p := &openai.ChatCompletionUserMessageParam{}
		if len(msg.UserInputMultiContent) > 0 {
			parts, err := chatInputParts(msg.UserInputMultiContent)
			if err != nil {
				return none, err
			}
			p.Content.OfArrayOfContentParts = parts
		} else if msg.Content != "" {
			p.Content.OfString = param.NewOpt(msg.Content)
		}
		return openai.ChatCompletionMessageParamUnion{OfUser: p}, nil
	case schema.Tool:
		// A tool message always carries its content, empty or not: the
		// call it answers needs a result.
		p := &openai.ChatCompletionToolMessageParam{ToolCallID: msg.ToolCallID}
		if len(msg.UserInputMultiContent) > 0 {
			for _, part := range msg.UserInputMultiContent {
				if part.Type != schema.ChatMessagePartTypeText {
					return none, fmt.Errorf("protocol: tool result part of type %q", part.Type)
				}
				p.Content.OfArrayOfContentParts = append(p.Content.OfArrayOfContentParts,
					openai.ChatCompletionContentPartTextParam{Text: part.Text})
			}
		} else {
			p.Content.OfString = param.NewOpt(msg.Content)
		}
		return openai.ChatCompletionMessageParamUnion{OfTool: p}, nil
	case schema.Assistant:
		return m.assistantParam(msg)
	}
	return none, fmt.Errorf("protocol: message of role %q", msg.Role)
}

// assistantParam is an assistant message: its text parts or else its
// content, its calls, and its reasoning text, which every reply sends back
// whatever row produced it; OpenRouter's own reply also sends back its
// reasoning details.
func (m *chatModel) assistantParam(msg *schema.Message) (openai.ChatCompletionMessageParamUnion, error) {
	p := &openai.ChatCompletionAssistantMessageParam{}
	if len(msg.AssistantGenMultiContent) > 0 {
		for _, part := range msg.AssistantGenMultiContent {
			switch part.Type {
			case schema.ChatMessagePartTypeReasoning:
			case schema.ChatMessagePartTypeText:
				p.Content.OfArrayOfContentParts = append(p.Content.OfArrayOfContentParts,
					openai.ChatCompletionAssistantMessageParamContentArrayOfContentPartUnion{
						OfText: &openai.ChatCompletionContentPartTextParam{Text: part.Text}})
			default:
				return openai.ChatCompletionMessageParamUnion{}, fmt.Errorf("protocol: assistant part of type %q", part.Type)
			}
		}
	} else if msg.Content != "" {
		p.Content.OfString = param.NewOpt(msg.Content)
	}
	for _, tc := range msg.ToolCalls {
		call := &openai.ChatCompletionMessageFunctionToolCallParam{ID: tc.ID,
			Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{Name: tc.Function.Name, Arguments: tc.Function.Arguments}}
		// An empty field is left out, as the history's calls were sent.
		if tc.ID == "" {
			call.SetExtraFields(map[string]any{"id": param.Omit})
		}
		fn := map[string]any{}
		if tc.Function.Name == "" {
			fn["name"] = param.Omit
		}
		if tc.Function.Arguments == "" {
			fn["arguments"] = param.Omit
		}
		if len(fn) > 0 {
			call.Function.SetExtraFields(fn)
		}
		p.ToolCalls = append(p.ToolCalls, openai.ChatCompletionMessageToolCallUnionParam{OfFunction: call})
	}
	extra := map[string]any{}
	if r := codec.AssistantReasoning(msg); r != "" {
		extra["reasoning_content"] = r
	}
	if m.dialect.openRouter {
		if d, ok := msg.Extra[codec.OpenRouterDetails].(json.RawMessage); ok && detailsToSend(d) {
			extra["reasoning_details"] = d
		}
	}
	if len(extra) > 0 {
		p.SetExtraFields(extra)
	}
	return openai.ChatCompletionMessageParamUnion{OfAssistant: p}, nil
}

// detailsToSend reports stored reasoning details worth sending: a JSON
// array with at least one item.
func detailsToSend(d json.RawMessage) bool {
	var items []json.RawMessage
	return json.Unmarshal(d, &items) == nil && len(items) > 0
}

// chatInputParts are a user message's parts: text, and images by URL or as
// a data URL. History holds no other kind of input part.
func chatInputParts(parts []schema.MessageInputPart) ([]openai.ChatCompletionContentPartUnionParam, error) {
	out := make([]openai.ChatCompletionContentPartUnionParam, 0, len(parts))
	for _, part := range parts {
		switch part.Type {
		case schema.ChatMessagePartTypeText:
			out = append(out, openai.ChatCompletionContentPartUnionParam{OfText: &openai.ChatCompletionContentPartTextParam{Text: part.Text}})
		case schema.ChatMessagePartTypeImageURL:
			if part.Image == nil {
				return nil, errors.New("protocol: image part without its image")
			}
			url, err := imageURL(part.Image.MessagePartCommon)
			if err != nil {
				return nil, err
			}
			out = append(out, openai.ChatCompletionContentPartUnionParam{OfImageURL: &openai.ChatCompletionContentPartImageParam{
				ImageURL: openai.ChatCompletionContentPartImageImageURLParam{URL: url, Detail: string(part.Image.Detail)}}})
		default:
			return nil, fmt.Errorf("protocol: user part of type %q", part.Type)
		}
	}
	return out, nil
}

// imageURL is an image's URL, or its base64 data as a data URL of its type.
func imageURL(c schema.MessagePartCommon) (string, error) {
	switch {
	case c.URL != nil:
		return *c.URL, nil
	case c.Base64Data == nil:
		return "", errors.New("protocol: image part without a URL or data")
	case c.MIMEType == "":
		return "", errors.New("protocol: image data without its type")
	}
	return "data:" + c.MIMEType + ";base64," + *c.Base64Data, nil
}

// chatTools are the tools as the API takes them, and their names: the
// description when there is one, the parameters as the tool's JSON schema
// encodes them, no strict mode.
func chatTools(tools []*schema.ToolInfo) ([]openai.ChatCompletionToolUnionParam, []string, error) {
	out := make([]openai.ChatCompletionToolUnionParam, 0, len(tools))
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		if t == nil {
			return nil, nil, errors.New("protocol: nil tool")
		}
		fn := shared.FunctionDefinitionParam{Name: t.Name}
		if t.Desc != "" {
			fn.Description = param.NewOpt(t.Desc)
		}
		if t.ParamsOneOf != nil {
			s, err := t.ParamsOneOf.ToJSONSchema()
			if err != nil {
				return nil, nil, fmt.Errorf("protocol: tool %s parameters: %w", t.Name, err)
			}
			if s != nil {
				raw, err := json.Marshal(s)
				if err != nil {
					return nil, nil, fmt.Errorf("protocol: tool %s parameters: %w", t.Name, err)
				}
				fn.SetExtraFields(map[string]any{"parameters": json.RawMessage(raw)})
			}
		}
		out = append(out, openai.ChatCompletionToolUnionParam{OfFunction: &openai.ChatCompletionFunctionToolParam{Function: fn}})
		names = append(names, t.Name)
	}
	return out, names, nil
}

// chatToolChoice is a call's tool choice (old acl populateToolChoice):
// forbidden is none; allowed is auto, or the named tools with auto; forced
// is the one tool it names or the request has, the named tools with
// required, or required. The names allowed and forced go by must be the
// request's tools'.
func chatToolChoice(tc schema.ToolChoice, allowed, names []string) (openai.ChatCompletionToolChoiceOptionUnionParam, error) {
	var none openai.ChatCompletionToolChoiceOptionUnionParam
	if tc == schema.ToolChoiceForbidden {
		return openai.ChatCompletionToolChoiceOptionUnionParam{OfAuto: param.NewOpt("none")}, nil
	}
	have := make(map[string]bool, len(names))
	for _, n := range names {
		have[n] = true
	}
	for _, n := range allowed {
		if !have[n] {
			return none, fmt.Errorf("protocol: allowed tool %s is not among the request's tools", n)
		}
	}
	listed := func(mode openai.ChatCompletionAllowedToolsMode) openai.ChatCompletionToolChoiceOptionUnionParam {
		tools := make([]map[string]any, len(allowed))
		for i, n := range allowed {
			tools[i] = map[string]any{"type": "function", "function": map[string]any{"name": n}}
		}
		return openai.ChatCompletionToolChoiceOptionUnionParam{OfAllowedTools: &openai.ChatCompletionAllowedToolChoiceParam{
			AllowedTools: openai.ChatCompletionAllowedToolsParam{Mode: mode, Tools: tools}}}
	}
	switch tc {
	case schema.ToolChoiceAllowed:
		if len(allowed) > 0 {
			return listed(openai.ChatCompletionAllowedToolsModeAuto), nil
		}
		return openai.ChatCompletionToolChoiceOptionUnionParam{OfAuto: param.NewOpt("auto")}, nil
	case schema.ToolChoiceForced:
		one := ""
		if len(allowed) == 1 {
			one = allowed[0]
		} else if len(allowed) == 0 && len(names) == 1 {
			one = names[0]
		}
		switch {
		case one != "":
			return openai.ChatCompletionToolChoiceOptionUnionParam{OfFunctionToolChoice: &openai.ChatCompletionNamedToolChoiceParam{
				Function: openai.ChatCompletionNamedToolChoiceFunctionParam{Name: one}}}, nil
		case len(allowed) > 1:
			return listed(openai.ChatCompletionAllowedToolsModeRequired), nil
		}
		return openai.ChatCompletionToolChoiceOptionUnionParam{OfAuto: param.NewOpt("required")}, nil
	}
	return none, fmt.Errorf("protocol: tool choice %q", tc)
}
