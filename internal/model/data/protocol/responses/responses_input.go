package responses

import (
	"fmt"
	"strings"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/responses"
)

// responsesInput converts history into the Responses API input list. System
// messages and vendor-neutral roleDeveloper injections become developer
// messages in place rather than top-level instructions so the entire prompt
// prefix stays cache-eligible across turns.
func responsesInput(in []*llm.Message) (responses.ResponseInputParam, error) {
	var items responses.ResponseInputParam
	for _, m := range in {
		if m == nil {
			continue
		}
		if m.Role == llm.System && textOnly(m) && plainText(m) == "" {
			continue
		}
		got, err := inputItems(m)
		if err != nil {
			return nil, err
		}
		items = append(items, got...)
	}
	return items, nil
}

func inputItems(m *llm.Message) ([]responses.ResponseInputItemUnionParam, error) {
	switch m.Role {
	case llm.System, codec.RoleDeveloper, llm.User:
		content, err := inputContent(m)
		if err != nil {
			return nil, err
		}
		role := responses.EasyInputMessageRoleUser
		if m.Role == llm.System || m.Role == codec.RoleDeveloper {
			role = responses.EasyInputMessageRoleDeveloper
		}
		return []responses.ResponseInputItemUnionParam{{OfMessage: &responses.EasyInputMessageParam{
			Role: role, Content: content}}}, nil
	case llm.Assistant:
		return assistantItems(m), nil
	case llm.Tool:
		return toolOutputItem(m)
	}
	return nil, fmt.Errorf("protocol: message role %q has no Responses input", m.Role)
}

// textOnly reports whether a message's input parts are all text.
func textOnly(m *llm.Message) bool {
	for _, p := range m.UserInputMultiContent {
		if p.Type != llm.ChatMessagePartTypeText {
			return false
		}
	}
	return true
}

// plainText is a message's text: Content, else its text parts joined.
func plainText(m *llm.Message) string {
	if m.Content != "" {
		return m.Content
	}
	var parts []string
	for _, p := range m.UserInputMultiContent {
		if p.Type == llm.ChatMessagePartTypeText && p.Text != "" {
			parts = append(parts, p.Text)
		}
	}
	for _, p := range m.AssistantGenMultiContent {
		if p.Type == llm.ChatMessagePartTypeText && p.Text != "" {
			parts = append(parts, p.Text)
		}
	}
	return strings.Join(parts, "\n\n")
}

func easyMessage(role responses.EasyInputMessageRole, text string, phase responses.EasyInputMessagePhase) responses.ResponseInputItemUnionParam {
	return responses.ResponseInputItemUnionParam{OfMessage: &responses.EasyInputMessageParam{
		Role: role, Content: responses.EasyInputMessageContentUnionParam{OfString: param.NewOpt(text)}, Phase: phase}}
}

// inputContent is a user message's content: its text alone, or every part
// in order (text, image, file) as one message.
func inputContent(m *llm.Message) (responses.EasyInputMessageContentUnionParam, error) {
	if len(m.UserInputMultiContent) == 0 {
		return responses.EasyInputMessageContentUnionParam{OfString: param.NewOpt(m.Content)}, nil
	}
	list, err := contentList(m.Content, m.UserInputMultiContent)
	if err != nil {
		return responses.EasyInputMessageContentUnionParam{}, err
	}
	return responses.EasyInputMessageContentUnionParam{OfInputItemContentList: list}, nil
}

func contentList(text string, parts []llm.MessageInputPart) (responses.ResponseInputMessageContentListParam, error) {
	var out responses.ResponseInputMessageContentListParam
	if text != "" {
		out = append(out, responses.ResponseInputContentUnionParam{OfInputText: &responses.ResponseInputTextParam{Text: text}})
	}
	for _, p := range parts {
		c, err := inputPart(p)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func inputPart(p llm.MessageInputPart) (responses.ResponseInputContentUnionParam, error) {
	switch {
	case p.Type == llm.ChatMessagePartTypeText:
		return responses.ResponseInputContentUnionParam{OfInputText: &responses.ResponseInputTextParam{Text: p.Text}}, nil
	case p.Type == llm.ChatMessagePartTypeImageURL && p.Image != nil:
		src, ok := mediaSource(p.Image.MessagePartCommon)
		if !ok {
			return responses.ResponseInputContentUnionParam{}, fmt.Errorf("protocol: image part without data or URL")
		}
		img := &responses.ResponseInputImageParam{ImageURL: param.NewOpt(src), Detail: responses.ResponseInputImageDetailAuto}
		return responses.ResponseInputContentUnionParam{OfInputImage: img}, nil
	case p.Type == llm.ChatMessagePartTypeFileURL && p.File != nil:
		f := &responses.ResponseInputFileParam{}
		if p.File.Name != "" {
			f.Filename = param.NewOpt(p.File.Name)
		}
		c := p.File.MessagePartCommon
		switch {
		case c.Base64Data != nil:
			f.FileData = param.NewOpt(dataURL(c))
		case c.URL != nil:
			f.FileURL = param.NewOpt(*c.URL)
		default:
			return responses.ResponseInputContentUnionParam{}, fmt.Errorf("protocol: file part without data or URL")
		}
		return responses.ResponseInputContentUnionParam{OfInputFile: f}, nil
	}
	return responses.ResponseInputContentUnionParam{}, fmt.Errorf("protocol: input part %q has no Responses form", p.Type)
}

// mediaSource is a part's URL, or its inline bytes as a data URL.
func mediaSource(c llm.MessagePartCommon) (string, bool) {
	switch {
	case c.Base64Data != nil:
		return dataURL(c), true
	case c.URL != nil:
		return *c.URL, true
	}
	return "", false
}

func dataURL(c llm.MessagePartCommon) string {
	return "data:" + c.MIMEType + ";base64," + *c.Base64Data
}

// toolOutputItem is a tool result: its text alone as a string, or text and
// images as one list, the form a Responses function output takes.
func toolOutputItem(m *llm.Message) ([]responses.ResponseInputItemUnionParam, error) {
	out := responses.ResponseInputItemFunctionCallOutputOutputUnionParam{}
	if textOnly(m) {
		out.OfString = param.NewOpt(plainText(m))
	} else {
		var list responses.ResponseFunctionCallOutputItemListParam
		if m.Content != "" {
			list = append(list, responses.ResponseFunctionCallOutputItemUnionParam{OfInputText: &responses.ResponseInputTextContentParam{Text: m.Content}})
		}
		for _, p := range m.UserInputMultiContent {
			item, err := toolOutputPart(p)
			if err != nil {
				return nil, err
			}
			list = append(list, item)
		}
		out.OfResponseFunctionCallOutputItemArray = list
	}
	return []responses.ResponseInputItemUnionParam{{OfFunctionCallOutput: &responses.ResponseInputItemFunctionCallOutputParam{
		CallID: param.NewOpt(m.ToolCallID), Output: out}}}, nil
}

func toolOutputPart(p llm.MessageInputPart) (responses.ResponseFunctionCallOutputItemUnionParam, error) {
	switch {
	case p.Type == llm.ChatMessagePartTypeText:
		return responses.ResponseFunctionCallOutputItemUnionParam{OfInputText: &responses.ResponseInputTextContentParam{Text: p.Text}}, nil
	case p.Type == llm.ChatMessagePartTypeImageURL && p.Image != nil:
		if src, ok := mediaSource(p.Image.MessagePartCommon); ok {
			return responses.ResponseFunctionCallOutputItemUnionParam{OfInputImage: &responses.ResponseInputImageContentParam{
				ImageURL: param.NewOpt(src), Detail: responses.ResponseInputImageContentDetailAuto}}, nil
		}
	}
	return responses.ResponseFunctionCallOutputItemUnionParam{}, fmt.Errorf("protocol: tool result part %q has no Responses form", p.Type)
}
