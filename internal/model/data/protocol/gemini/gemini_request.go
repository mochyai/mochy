package gemini

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"google.golang.org/genai"

	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/domain"
)

// geminiRequest is a generateContent body. Its contents and configuration
// are genai's types; only the top level is the row's, since the SDK's own
// request type carries its client options beside the body.
type geminiRequest struct {
	Contents          []*genai.Content `json:"contents"`
	SystemInstruction *genai.Content   `json:"systemInstruction,omitempty"`
	// GenerationConfig is sent even empty, as the SDK always sent it.
	GenerationConfig *geminiGenerationConfig `json:"generationConfig"`
	Tools            []*genai.Tool           `json:"tools,omitempty"`
	ToolConfig       *genai.ToolConfig       `json:"toolConfig,omitempty"`
}

// geminiGenerationConfig is genai's GenerationConfig with the image
// configuration the API reads inside it, which genai types only on its own
// request config.
type geminiGenerationConfig struct {
	*genai.GenerationConfig
	ImageConfig *genai.ImageConfig `json:"imageConfig,omitempty"`
}

// request is the body for in. The callback input comes back even when the
// body cannot be built, so the failure is reported as the call's.
func (m *geminiModel) request(in []*schema.Message, opts []einomodel.Option) ([]byte, *einomodel.CallbackInput, error) {
	o := einomodel.GetCommonOptions(&einomodel.Options{Tools: m.tools}, opts...)
	// The model is the candidate's: its origin stamps the reply, and the
	// signatures go back only to it.
	conf := &einomodel.Config{Model: m.cfg.Upstream}
	cb := &einomodel.CallbackInput{Messages: in, Tools: o.Tools, ToolChoice: o.ToolChoice, Config: conf}
	r, err := m.build(in, o, conf)
	if err != nil {
		return nil, cb, err
	}
	body, err := geminiBody(r, m.cfg.Params)
	return body, cb, err
}

// geminiManaged are the top-level request fields the Gemini row owns.
var geminiManaged = map[string]bool{
	"contents": true, "systemInstruction": true, "tools": true, "toolConfig": true, "generationConfig": true,
}

func checkGeminiParams(params domain.DialectParams) error {
	for _, k := range slices.Sorted(maps.Keys(params)) {
		if geminiManaged[k] {
			return fmt.Errorf("protocol: channel param %q sets a field the Gemini API row manages", k)
		}
	}
	return nil
}

func (m *geminiModel) build(in []*schema.Message, o *einomodel.Options, conf *einomodel.Config) (*geminiRequest, error) {
	gc := &genai.GenerationConfig{ThinkingConfig: m.thinking}
	switch {
	case m.cfg.MaxOutput > 0:
		conf.MaxTokens, gc.MaxOutputTokens = m.cfg.MaxOutput, int32(m.cfg.MaxOutput)
	case o.MaxTokens != nil:
		conf.MaxTokens, gc.MaxOutputTokens = *o.MaxTokens, int32(*o.MaxTokens)
	}
	if o.Temperature != nil {
		t := *o.Temperature
		conf.Temperature, gc.Temperature = t, &t
	}
	if o.TopP != nil {
		p := *o.TopP
		conf.TopP, gc.TopP = p, &p
	}
	if len(o.Stop) > 0 {
		conf.Stop, gc.StopSequences = o.Stop, o.Stop
	}
	if m.schema != nil {
		gc.ResponseMIMEType, gc.ResponseJsonSchema = "application/json", m.schema
	}
	r := &geminiRequest{GenerationConfig: &geminiGenerationConfig{GenerationConfig: gc}}
	if ip := m.cfg.ImageParams; m.cfg.Caps.OutputsImage() && (ip.AspectRatio != "" || ip.Resolution != "") {
		r.GenerationConfig.ImageConfig = &genai.ImageConfig{AspectRatio: ip.AspectRatio, ImageSize: ip.Resolution}
	}
	// A leading system message is the system instruction when more
	// follows; any other stays a system content where it is.
	if len(in) > 1 && in[0] != nil && in[0].Role == schema.System {
		sys, err := geminiContent(in[0])
		if err != nil {
			return nil, err
		}
		r.SystemInstruction, in = sys, in[1:]
	}
	var err error
	if r.Contents, err = geminiContents(in); err != nil {
		return nil, err
	}
	var decls []*genai.FunctionDeclaration
	if !m.noTools {
		if decls, err = geminiDeclarations(o.Tools); err != nil {
			return nil, err
		}
	}
	if len(decls) > 0 {
		r.Tools = append(r.Tools, &genai.Tool{FunctionDeclarations: decls})
	}
	if m.cfg.Search != nil {
		r.Tools = append(r.Tools, &genai.Tool{GoogleSearch: &genai.GoogleSearch{}})
	}
	if len(decls) > 0 && o.ToolChoice != nil {
		if r.ToolConfig, err = geminiToolConfig(*o.ToolChoice, o.AllowedToolNames, decls); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// geminiBody encodes r as the SDK did: through a map, so the keys come out
// sorted, with a trailing newline and HTML escaped. Every number stays as
// written, so arguments, tool results, the tools' schemas and the output
// schema keep their precision. Each of the channel's params is a top-level
// field set to its string, over the request's own.
func geminiBody(r *geminiRequest, params domain.DialectParams) ([]byte, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return nil, fmt.Errorf("protocol: encode gemini request: %w", err)
	}
	var body map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&body); err != nil {
		return nil, fmt.Errorf("protocol: encode gemini request: %w", err)
	}
	for _, k := range slices.Sorted(maps.Keys(params)) {
		if old, ok := body[k]; ok && old != nil {
			if _, text := old.(string); !text {
				slog.Warn("protocol: a channel param replaces a gemini request field of another type", "field", k)
			}
		}
		body[k] = params[k]
	}
	var out bytes.Buffer
	if err := json.NewEncoder(&out).Encode(body); err != nil {
		return nil, fmt.Errorf("protocol: encode gemini request: %w", err)
	}
	return out.Bytes(), nil
}

// geminiContents is the request's contents for in: a nil message is
// skipped, and the results of parallel calls, adjacent, go as one content,
// as Gemini takes them.
func geminiContents(in []*schema.Message) ([]*genai.Content, error) {
	var out []*genai.Content
	for i, msg := range in {
		if msg == nil {
			continue
		}
		c, err := geminiContent(msg)
		if err != nil {
			return nil, fmt.Errorf("protocol: gemini message %d: %w", i, err)
		}
		if c == nil {
			continue
		}
		if n := len(out); n > 0 && functionResponses(c) && functionResponses(out[n-1]) {
			out[n-1].Parts = append(out[n-1].Parts, c.Parts...)
			continue
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, errors.New("protocol: the gemini request has no contents")
	}
	return out, nil
}

func functionResponses(c *genai.Content) bool {
	if len(c.Parts) == 0 {
		return false
	}
	for _, p := range c.Parts {
		if p.FunctionResponse == nil {
			return false
		}
	}
	return true
}

// geminiContent is one message as a content; nil for a user message
// whose every part was skipped.
func geminiContent(msg *schema.Message) (*genai.Content, error) {
	if msg.Role == schema.Tool {
		return geminiToolResult(msg)
	}
	if len(msg.UserInputMultiContent) > 0 && len(msg.AssistantGenMultiContent) > 0 {
		return nil, errors.New("a message carries both input and output parts")
	}
	switch msg.Role {
	case schema.Assistant:
		if len(msg.UserInputMultiContent) > 0 {
			return nil, errors.New("input parts on an assistant message")
		}
		return geminiAssistant(msg)
	case schema.User, codec.RoleDeveloper, schema.System:
		if len(msg.AssistantGenMultiContent) > 0 {
			return nil, fmt.Errorf("output parts on a %s message", msg.Role)
		}
		role := "user"
		if msg.Role == schema.System {
			// Not documented, but Gemini takes it, with a system's weight.
			role = "system"
		}
		c := &genai.Content{Role: role}
		if len(msg.UserInputMultiContent) == 0 {
			if msg.Content != "" {
				c.Parts = []*genai.Part{{Text: msg.Content}}
			}
			return c, nil
		}
		if msg.Role != schema.User && msg.Role != codec.RoleDeveloper {
			return nil, fmt.Errorf("input parts on a %s message", msg.Role)
		}
		for _, p := range msg.UserInputMultiContent {
			part, err := geminiInputPart(p)
			if err != nil {
				return nil, err
			}
			if part != nil {
				c.Parts = append(c.Parts, part)
			}
		}
		if len(c.Parts) == 0 {
			return nil, nil
		}
		return c, nil
	}
	return nil, fmt.Errorf("role %q has no gemini role", msg.Role)
}

// geminiInputPart is a user part. An image part without data or an address
// fails the request so an incomplete image turn is never sent upstream; a part
// of an unknown type is skipped for forward compatibility.
func geminiInputPart(p schema.MessageInputPart) (*genai.Part, error) {
	if p.Type == schema.ChatMessagePartTypeText {
		return &genai.Part{Text: p.Text}, nil
	}
	common, known := inputCommon(p)
	if !known {
		slog.Warn("protocol: gemini skips a user part of an unknown type", "type", p.Type)
		return nil, nil
	}
	part, err := geminiMediaPart(common, p.Type)
	if err == nil && part == nil {
		if p.Type == schema.ChatMessagePartTypeImageURL {
			return nil, fmt.Errorf("user %s part has neither data nor an address", p.Type)
		}
		slog.Warn("protocol: gemini skips a user media part with neither data nor an address", "type", p.Type)
	}
	return part, err
}

// geminiMediaPart is media inline when it has non-empty data, else by its
// non-empty address; nil with neither.
func geminiMediaPart(c *schema.MessagePartCommon, kind schema.ChatMessagePartType) (*genai.Part, error) {
	switch {
	case c == nil:
		return nil, nil
	case c.Base64Data != nil && *c.Base64Data != "":
		data, err := geminiMediaData(*c.Base64Data)
		if err != nil {
			return nil, fmt.Errorf("%s data: %w", kind, err)
		}
		return &genai.Part{InlineData: &genai.Blob{Data: data, MIMEType: c.MIMEType}}, nil
	case c.URL != nil && *c.URL != "":
		return &genai.Part{FileData: &genai.FileData{FileURI: *c.URL, MIMEType: c.MIMEType}}, nil
	}
	return nil, nil
}

// geminiMediaData is the bytes of base64 data or of a data URL.
func geminiMediaData(s string) ([]byte, error) {
	if strings.HasPrefix(s, "http") {
		return nil, errors.New("a web address where base64 data belongs")
	}
	if _, data, ok := strings.Cut(s, ","); ok {
		s = data
	}
	return base64.StdEncoding.DecodeString(s)
}

// inputCommon is the media of an input part; nil when the part of a media
// type has none, and known false for a part of no media type.
func inputCommon(p schema.MessageInputPart) (common *schema.MessagePartCommon, known bool) {
	switch p.Type {
	case schema.ChatMessagePartTypeImageURL:
		if p.Image != nil {
			common = &p.Image.MessagePartCommon
		}
	case schema.ChatMessagePartTypeAudioURL:
		if p.Audio != nil {
			common = &p.Audio.MessagePartCommon
		}
	case schema.ChatMessagePartTypeVideoURL:
		if p.Video != nil {
			common = &p.Video.MessagePartCommon
		}
	case schema.ChatMessagePartTypeFileURL:
		if p.File != nil {
			common = &p.File.MessagePartCommon
		}
	default:
		return nil, false
	}
	return common, true
}

// geminiAssistant is a reply as the model content it came from: its
// reasoning first, as a thought; then its output parts, interleaved cross-origin
// parts, or text+calls. Multi-part plaintext reasoning from another channel
// is preserved as a leading thought only when the reply produces non-reasoning
// parts or calls. Each signature goes back to the part it came on, as the
// reply kept it (geminiSignature); a first call without one goes with
// geminiSkipSignature, and the calls after it keep what they have.
func geminiAssistant(msg *schema.Message) (*genai.Content, error) {
	body, err := geminiAssistantBody(msg)
	if err != nil {
		return nil, err
	}
	thought := msg.ReasoningContent
	if thought == "" && len(body) > 0 {
		if kept, _ := msg.Extra[geminiPartSignatures].([][]byte); len(kept) == 0 {
			thought = codec.AssistantReasoning(msg)
		}
	}
	var parts []*genai.Part
	if thought != "" {
		parts = append(parts, &genai.Part{Text: thought, Thought: true})
	}
	parts = append(parts, body...)
	if len(parts) == 0 {
		return nil, nil
	}
	return &genai.Content{Role: "model", Parts: parts}, nil
}

func geminiAssistantBody(msg *schema.Message) ([]*genai.Part, error) {
	sigList, hasList := msg.Extra[geminiCallSigList].([][]byte)
	callSigs, _ := msg.Extra[geminiCallSignatures].(map[string][]byte)
	hasCallSigs := (hasList && len(sigList) > 0) || len(callSigs) > 0
	var out []*genai.Part
	if len(msg.AssistantGenMultiContent) == 0 && geminiFlatSig(msg) == nil && !hasCallSigs {
		if parts, ok := codec.InterleavedParts(msg); ok {
			callOrd := 0
			for _, p := range parts {
				if p.Call < 0 {
					out = append(out, &genai.Part{Text: p.Text})
					continue
				}
				part, err := geminiCallPart(msg.ToolCalls[p.Call], callOrd, sigList, hasList, callSigs)
				if err != nil {
					return nil, err
				}
				out = append(out, part)
				callOrd++
			}
			return out, nil
		}
	}
	if len(msg.AssistantGenMultiContent) > 0 {
		sigs := geminiPartSigs(msg)
		for i, p := range msg.AssistantGenMultiContent {
			part, err := geminiOutputPart(p)
			if err != nil {
				return nil, err
			}
			if part != nil {
				part.ThoughtSignature = sigs[i]
				out = append(out, part)
			}
		}
	} else if msg.Content != "" {
		text := &genai.Part{Text: msg.Content}
		// A reply with calls signs its first call; the signature of its
		// text is the message's only without them.
		if len(msg.ToolCalls) == 0 {
			text.ThoughtSignature = geminiFlatSig(msg)
		}
		out = append(out, text)
	}
	for i, tc := range msg.ToolCalls {
		part, err := geminiCallPart(tc, i, sigList, hasList, callSigs)
		if err != nil {
			return nil, err
		}
		out = append(out, part)
	}
	return out, nil
}

func geminiCallPart(tc schema.ToolCall, idx int, sigList [][]byte, hasList bool, callSigs map[string][]byte) (*genai.Part, error) {
	args, err := geminiArgs(tc.Function.Arguments)
	if err != nil {
		return nil, fmt.Errorf("call %s arguments: %w", tc.Function.Name, err)
	}
	var sig []byte
	if hasList {
		if idx < len(sigList) {
			sig = nonEmpty(sigList[idx])
		}
	} else {
		sig = nonEmpty(callSigs[tc.ID])
	}
	if idx == 0 && sig == nil {
		sig = []byte(geminiSkipSignature)
	}
	return &genai.Part{FunctionCall: &genai.FunctionCall{Name: tc.Function.Name, Args: args},
		ThoughtSignature: sig}, nil
}

// geminiSkipSignature is the placeholder signature a reply's first call goes
// with when it has none of its own to send: a call another origin made, one
// whose upstream dropped its signature, or one stored before origins were
// kept. Only the first call is filled and no turn is judged, so a reply sent
// back to the same origin and endpoint carries the same bytes in every later
// request. Its bytes go as standard base64, as every signature does, so
// relays that decode the field as standard base64 accept it.
const geminiSkipSignature = "skip_thought_signature_validator"

// geminiOutputPart is a reply's part; nil for reasoning, which went first
// as the reply's thought, and for a part of an unknown type.
func geminiOutputPart(p schema.MessageOutputPart) (*genai.Part, error) {
	var common *schema.MessagePartCommon
	switch p.Type {
	case schema.ChatMessagePartTypeText:
		return &genai.Part{Text: p.Text}, nil
	case schema.ChatMessagePartTypeReasoning:
		return nil, nil
	case schema.ChatMessagePartTypeImageURL:
		if p.Image != nil {
			common = &p.Image.MessagePartCommon
		}
	case schema.ChatMessagePartTypeAudioURL:
		if p.Audio != nil {
			common = &p.Audio.MessagePartCommon
		}
	case schema.ChatMessagePartTypeVideoURL:
		if p.Video != nil {
			common = &p.Video.MessagePartCommon
		}
	default:
		slog.Warn("protocol: gemini skips a reply part of an unknown type", "type", p.Type)
		return nil, nil
	}
	part, err := geminiMediaPart(common, p.Type)
	if err == nil && part == nil {
		err = fmt.Errorf("reply %s part has neither data nor an address", p.Type)
	}
	return part, err
}

// geminiPartSigs are the signatures of msg's output parts, by index: those
// the reply kept (geminiPartSignatures), matched from the last part back,
// reasoning skipped, since history may add a text part before the parts,
// never after.
func geminiPartSigs(msg *schema.Message) [][]byte {
	parts := msg.AssistantGenMultiContent
	out := make([][]byte, len(parts))
	kept, _ := msg.Extra[geminiPartSignatures].([][]byte)
	k := len(kept) - 1
	for i := len(parts) - 1; i >= 0 && k >= 0; i-- {
		if parts[i].Type == schema.ChatMessagePartTypeReasoning {
			continue
		}
		out[i] = nonEmpty(kept[k])
		k--
	}
	return out
}

// geminiFlatSig is the signature of a reply that history gives back as
// plain text: the last of its parts' signatures, else the one it kept.
func geminiFlatSig(msg *schema.Message) []byte {
	kept, _ := msg.Extra[geminiPartSignatures].([][]byte)
	for i := len(kept) - 1; i >= 0; i-- {
		if len(kept[i]) > 0 {
			return kept[i]
		}
	}
	sig, _ := msg.Extra[geminiSignature].([]byte)
	return nonEmpty(sig)
}

func nonEmpty(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	return b
}

// geminiArgs is a call's arguments as its args: one JSON object, numbers
// as written. Empty arguments and an empty or null object send none.
func geminiArgs(arguments string) (map[string]any, error) {
	if arguments == "" {
		return nil, nil
	}
	return geminiObject(arguments)
}

// geminiObject decodes text as one JSON object (null is none), each
// number kept as written; anything after the value fails.
func geminiObject(text string) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var v map[string]any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("data after the JSON value")
	}
	return v, nil
}

// geminiToolResult is a tool message as a functionResponse, named by its
// tool (the call id when it has none: Gemini pairs results with calls by
// name and order). Its text is the response: a JSON object as it is, null
// or an empty object as none, anything else as {"output": text}. Media go
// in the response's own parts.
func geminiToolResult(msg *schema.Message) (*genai.Content, error) {
	name := msg.ToolName
	if name == "" {
		name = msg.ToolCallID
	}
	fr := &genai.FunctionResponse{Name: name}
	if len(msg.UserInputMultiContent) == 0 {
		fr.Response = geminiResponse(msg.Content)
	} else {
		var text *string
		for _, p := range msg.UserInputMultiContent {
			if p.Type == schema.ChatMessagePartTypeText {
				t := p.Text
				if text != nil {
					t = *text + t
				}
				text = &t
				continue
			}
			part, err := geminiResultPart(p)
			if err != nil {
				return nil, err
			}
			fr.Parts = append(fr.Parts, part)
		}
		if text != nil {
			fr.Response = geminiResponse(*text)
		}
	}
	return &genai.Content{Role: "user", Parts: []*genai.Part{{FunctionResponse: fr}}}, nil
}

func geminiResponse(text string) map[string]any {
	if v, err := geminiObject(text); err == nil {
		return v
	}
	return map[string]any{"output": text}
}

// geminiResultPart is a tool result's media part, its display name the
// one the part names (gemini_display_name).
func geminiResultPart(p schema.MessageInputPart) (*genai.FunctionResponsePart, error) {
	common, known := inputCommon(p)
	if !known {
		return nil, fmt.Errorf("tool result part of type %q", p.Type)
	}
	if common == nil {
		return nil, fmt.Errorf("tool result %s part has no content", p.Type)
	}
	name, _ := p.Extra["gemini_display_name"].(string)
	switch {
	case common.Base64Data != nil:
		data, err := geminiMediaData(*common.Base64Data)
		if err != nil {
			return nil, fmt.Errorf("tool result %s data: %w", p.Type, err)
		}
		return &genai.FunctionResponsePart{InlineData: &genai.FunctionResponseBlob{Data: data,
			MIMEType: common.MIMEType, DisplayName: name}}, nil
	case common.URL != nil:
		return &genai.FunctionResponsePart{FileData: &genai.FunctionResponseFileData{FileURI: *common.URL,
			MIMEType: common.MIMEType, DisplayName: name}}, nil
	}
	return nil, fmt.Errorf("tool result %s part has neither data nor an address", p.Type)
}

// geminiDeclarations are the function declarations of tools, each with its
// whole JSON schema (a tool without parameters sends null).
func geminiDeclarations(tools []*schema.ToolInfo) ([]*genai.FunctionDeclaration, error) {
	out := make([]*genai.FunctionDeclaration, 0, len(tools))
	for _, t := range tools {
		if t == nil {
			return nil, errors.New("protocol: nil tool")
		}
		s, err := t.ToJSONSchema()
		if err != nil {
			return nil, fmt.Errorf("protocol: tool %s schema: %w", t.Name, err)
		}
		out = append(out, &genai.FunctionDeclaration{Name: t.Name, Description: t.Desc, ParametersJsonSchema: s})
	}
	return out, nil
}

// geminiToolConfig maps a call's tool choice: forbidden is none, whatever
// names it gives; allowed is auto, or validated to the names given; forced
// is any, of the names given. Those names must be the request's tools'.
func geminiToolConfig(c schema.ToolChoice, allowed []string, decls []*genai.FunctionDeclaration) (*genai.ToolConfig, error) {
	if c == schema.ToolChoiceForbidden {
		return &genai.ToolConfig{FunctionCallingConfig: &genai.FunctionCallingConfig{Mode: genai.FunctionCallingConfigModeNone}}, nil
	}
	for _, n := range allowed {
		if !slices.ContainsFunc(decls, func(d *genai.FunctionDeclaration) bool { return d.Name == n }) {
			return nil, fmt.Errorf("protocol: allowed tool %s is not among the request's tools", n)
		}
	}
	fc := &genai.FunctionCallingConfig{}
	switch c {
	case schema.ToolChoiceAllowed:
		fc.Mode = genai.FunctionCallingConfigModeAuto
		if len(allowed) > 0 {
			fc.Mode, fc.AllowedFunctionNames = genai.FunctionCallingConfigModeValidated, allowed
		}
	case schema.ToolChoiceForced:
		fc.Mode, fc.AllowedFunctionNames = genai.FunctionCallingConfigModeAny, allowed
	default:
		return nil, fmt.Errorf("protocol: unknown tool choice %q", c)
	}
	return &genai.ToolConfig{FunctionCallingConfig: fc}, nil
}
