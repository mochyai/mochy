package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/cloudwego/eino/callbacks"
	"github.com/cloudwego/eino/components"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"google.golang.org/genai"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// Row is the Gemini API row: Gemini's own format, the one that carries
// thought signatures. Requests are written with genai's types and sent
// here, and replies, streamed or whole, are read here (geminiChunk), so
// every event and error the upstream sends reaches the row. A
// functionResponse carries images itself.
var Row = codec.Format{
	NewClient:               newGemini,
	Slot:                    egress.AuthSlot{Header: "x-goog-api-key"},
	ToolImages:              true,
	Found:                   geminiFound,
	PreserveAssistantImages: preserveSignedAssistant,
}

// RedundantExtras returns Extra keys this row emits for searchModel that must
// be stripped before replies leave protocol.
func RedundantExtras() []string { return []string{geminiSearchKey} }

// Extras returns the wire codecs owned by the Gemini row.
func Extras() []codec.ExtraCodec {
	callListCodec := wire.RuntimeOnly(wire.JSONCodec[[][]byte]())
	callListCodec.SyncCallIDs = syncGeminiCallSignatures
	return []codec.ExtraCodec{
		{Key: geminiSignature, Codec: wire.JSONCodec[[]byte]()},
		{Key: geminiPartSignatures, Codec: wire.PartBoundTo(wire.JSONCodec[[][]byte](), nil)},
		{Key: geminiCallSignatures, Codec: wire.JSONCodec[map[string][]byte]()},
		{Key: geminiCallSigList, Codec: callListCodec},
	}
}

func preserveSignedAssistant(origin string, m *schema.Message) bool {
	if origin == "" || m == nil || m.Extra == nil {
		return false
	}
	if m.Extra[codec.OriginKey] != origin {
		return false
	}
	sigs, ok := m.Extra[geminiPartSignatures].([][]byte)
	return ok && len(sigs) > 0
}

// The Extra keys of a Gemini reply's thought signatures, the names history
// has always stored them by. A streamed reply keeps one signature that came
// on no call under geminiSignature; a whole one keeps its output parts'
// under geminiPartSignatures, one entry per output part, nil where the part
// had none, or, with no output parts, its one under geminiSignature. Every
// call's goes under geminiCallSignatures, by call id. History keeps neither
// a part's nor a call's Extra, so all three sit on the message.
const (
	geminiSignature      = "gemini_thought_signature"
	geminiPartSignatures = "gemini_part_signatures"
	geminiCallSignatures = "gemini_call_signatures"
	geminiCallSigList    = "gemini_call_sig_list"

	// Exported keys for cross-protocol tests.
	CallSignaturesKey = geminiCallSignatures
	CallSigListKey    = geminiCallSigList
)

// geminiDefaultBase is the official API, for a channel that names none;
// geminiAPIVersion the version every request goes to.
const (
	geminiDefaultBase = "https://generativelanguage.googleapis.com/"
	geminiAPIVersion  = "v1beta"
)

// geminiModel is one attempt's Gemini API client.
type geminiModel struct {
	hc  *http.Client
	cfg app.ModelConfig
	// base is the channel's address; resource the model's name in the
	// API's paths.
	base     *url.URL
	resource string
	thinking *genai.ThinkingConfig
	// schema is the reply's structured output schema, read when the
	// client is built so a bad one fails over, its numbers as written.
	schema map[string]any
	tools  []*schema.ToolInfo
	// generateOnly: the model must be asked with generateContent, so a
	// stream is its whole reply cut into frames. noTools: the model has no
	// function calling.
	generateOnly, noTools bool
}

// newGemini builds the client. Nothing is read from the environment, the
// base is always given, and nothing retries (the call does). Thinking is
// cfg's level, or its effort; the channel's params are top-level fields of
// the body. No request declares response modalities: Google's default per
// model holds, and image models still answer with images. A model whose
// output includes images is asked with generateContent, and non-streaming
// image replies are bounded to maxImageResponseBytes while SSE streams keep
// their per-event maxSSEEvent cap without a whole-stream 24 MiB ceiling.
func newGemini(_ context.Context, cfg app.ModelConfig, hc *http.Client) (einomodel.ToolCallingChatModel, error) {
	resource, err := geminiResource(cfg.Upstream)
	if err != nil {
		return nil, err
	}
	if err := checkGeminiParams(cfg.Params); err != nil {
		return nil, err
	}
	raw := cfg.BaseURL
	if raw == "" {
		raw = geminiDefaultBase
	}
	base, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("protocol: gemini base URL: %w", err)
	}
	m := &geminiModel{hc: hc, cfg: cfg, base: base, resource: resource, thinking: geminiThinking(cfg),
		generateOnly: cfg.Caps.OutputsImage() || generateOnly(cfg.Upstream),
		noTools:      gemini2xImage(cfg.Upstream) || !cfg.Caps.ToolsSupported()}
	if cfg.Effort != "" {
		switch strings.ToLower(cfg.Effort) {
		case string(kernel.ThinkingOff), codec.EffortNone:
			var zero int32
			m.thinking = &genai.ThinkingConfig{ThinkingBudget: &zero}
		default:
			m.thinking = &genai.ThinkingConfig{ThinkingLevel: genai.ThinkingLevel(strings.ToUpper(cfg.Effort))}
		}
	}
	if cfg.Output != nil {
		if m.schema, err = geminiObject(string(cfg.Output.Schema)); err != nil {
			return nil, fmt.Errorf("protocol: output schema: %w", err)
		}
		if m.schema == nil {
			return nil, errors.New("protocol: output schema is not an object")
		}
	}
	return m, nil
}

// geminiResource is the model's name in the API's paths, as the SDK named
// it: models/ before a bare name. A name that would leave its path segment
// is refused.
func geminiResource(model string) (string, error) {
	switch {
	case model == "":
		return "", errors.New("protocol: the Gemini API needs a model")
	case strings.Contains(model, "?") || strings.Contains(model, "&") || strings.Contains(model, ".."):
		return "", fmt.Errorf("protocol: gemini model %q is not a valid name", model)
	case strings.HasPrefix(model, "models/") || strings.HasPrefix(model, "tunedModels/"):
		return model, nil
	}
	return "models/" + model, nil
}

// geminiThinking is the thinking config cfg sends: none unset, as Gemini
// then thinks dynamically, its default; a level is Gemini's thinking level
// (its enum is upper case), thoughts shown, or thinking only for a family
// without effort words. Gemini's ladder is low to high, so off and minimal
// go as low and nothing above high is sent. Off on a user's ladder is a
// zero budget, Gemini's own way to stop thinking.
func geminiThinking(cfg app.ModelConfig) *genai.ThinkingConfig {
	level := codec.FamilyLevel(cfg)
	switch {
	case level == "":
		return nil
	case level == kernel.ThinkingOff:
		var zero int32
		return &genai.ThinkingConfig{ThinkingBudget: &zero}
	}
	c := &genai.ThinkingConfig{IncludeThoughts: true}
	if cfg.CustomThinking || codec.FamilyEffort(cfg.Family.Name) {
		c.ThinkingLevel = genai.ThinkingLevel(strings.ToUpper(string(level)))
	}
	return c
}

func (m *geminiModel) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	if _, err := geminiDeclarations(tools); err != nil {
		return nil, err
	}
	c := *m
	c.tools = tools
	return &c, nil
}

// IsCallbacksEnabled: the client reports its own start and end, once per
// call, as the SDK clients of the other rows do.
func (m *geminiModel) IsCallbacksEnabled() bool { return true }

func (m *geminiModel) GetType() string { return "Gemini" }

// Generate asks generateContent and reads the reply's first JSON value as
// one response object. A reply that fails after billing reports its usage
// with the error, for the attempt to settle once.
func (m *geminiModel) Generate(ctx context.Context, in []*schema.Message, opts ...einomodel.Option) (out *schema.Message, err error) {
	ctx = callbacks.EnsureRunInfo(ctx, m.GetType(), components.ComponentOfChatModel)
	body, cbIn, err := m.request(in, opts)
	ctx = callbacks.OnStart(ctx, cbIn)
	defer func() {
		if err != nil {
			callbacks.OnError(ctx, err)
		}
	}()
	if err != nil {
		return nil, err
	}
	raw, err := m.send(ctx, body, false)
	if err != nil {
		return nil, err
	}
	if err := codec.ReadWholeReply(raw); err != nil {
		return nil, err
	}
	var top geminiTop
	data, _, err := codec.JSONReply("gemini", raw, &top)
	if err != nil {
		return nil, err
	}
	if m.cfg.Caps.OutputsImage() {
		if err := checkGeminiImageBlocked(data); err != nil {
			return nil, err
		}
	}
	if out, err = m.reply(data, &top); err != nil {
		return nil, err
	}
	callbacks.OnEnd(ctx, codec.CallbackOutput(out, cbIn.Config))
	return out, nil
}

// Stream asks streamGenerateContent and frames the reply itself, so every
// event reaches the row (geminiStream). A model that only generates is
// streamed by cutting its whole reply into frames, its one call reporting
// its own start and end.
func (m *geminiModel) Stream(ctx context.Context, in []*schema.Message, opts ...einomodel.Option) (
	_ *schema.StreamReader[*schema.Message], err error) {
	if m.generateOnly {
		out, err := m.Generate(ctx, in, opts...)
		if err != nil {
			return nil, err
		}
		return schema.StreamReaderFromArray(codec.SimulatedChunks(out)), nil
	}
	ctx = callbacks.EnsureRunInfo(ctx, m.GetType(), components.ComponentOfChatModel)
	body, cbIn, err := m.request(in, opts)
	ctx = callbacks.OnStart(ctx, cbIn)
	defer func() {
		if err != nil {
			callbacks.OnError(ctx, err)
		}
	}()
	if err != nil {
		return nil, err
	}
	raw, err := m.send(ctx, body, true)
	if err != nil {
		return nil, err
	}
	searching := m.cfg.Search != nil
	return codec.OpenStream(ctx, raw, cbIn.Config, "gemini", func(emit func(*schema.Message)) codec.EventRow {
		s := &geminiStream{emit: emit, searching: searching}
		return codec.EventRow{Handle: s.handle, EOF: s.eof, OnAbort: s.onAbort}
	})
}

// send posts body to the method's address. A reply outside 2xx is read
// whole into the call's error.
func (m *geminiModel) send(ctx context.Context, body []byte, stream bool) (*http.Response, error) {
	method, query := "generateContent", ""
	if stream {
		method, query = "streamGenerateContent", "alt=sse"
	}
	// The base's own path stays in front; its query is the method's, as
	// the SDK built the address.
	u := m.base.JoinPath(geminiAPIVersion + "/" + m.resource + ":" + method)
	u.RawQuery = query
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("protocol: gemini request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", egress.PlaceholderKey)
	resp, err := m.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("protocol: send gemini request: %w", err)
	}
	if !stream || resp.StatusCode < 200 || resp.StatusCode > 299 {
		limit := int64(codec.MaxJSONReplyBytes)
		if m.generateOnly || m.cfg.Caps.OutputsImage() {
			limit = codec.MaxImageResponseBytes
		}
		resp.Body = codec.NewBoundedReadCloser(resp.Body, limit)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		defer resp.Body.Close()
		return nil, geminiHTTPError(resp)
	}
	return resp, nil
}

// geminiHTTPError is a failed reply as the SDK's error value, by its
// rules: the body's error object as it is, else the status with the body
// as the message. Its text is what the failure shows; the failure classes
// read the body egress observed, as they did under the SDK.
func geminiHTTPError(resp *http.Response) error {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		var pe *app.ProtocolError
		if errors.As(err, &pe) {
			return pe
		}
		return fmt.Errorf("protocol: read gemini error reply: %w: %s", err, body)
	}
	if len(body) == 0 {
		return genai.APIError{Code: resp.StatusCode, Status: resp.Status}
	}
	var shape struct {
		Error *genai.APIError `json:"error"`
	}
	if json.Unmarshal(body, &shape) != nil || shape.Error == nil {
		return genai.APIError{Code: resp.StatusCode, Status: resp.Status, Message: string(body)}
	}
	return *shape.Error
}

// generateOnlyModels must be asked with generateContent (the old
// capability table's non-streaming models), the legacy ids kept for
// catalogs created before the upgrade; matched exactly or as a lowercase
// substring.
var generateOnlyModels = []string{"gemini-3-pro-image", "gemini-nano-banana-2.1", "gemini-3.1-flash-image",
	"gemini-3-pro-image-preview", "gemini-2.5-flash-image"}

func generateOnly(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	for _, id := range generateOnlyModels {
		if m != "" && strings.Contains(m, id) {
			return true
		}
	}
	return false
}

// gemini2xImage: a Gemini 2.x image variant (gemini-2.5-flash-image) has
// no function calling. The name is read in lower case, trimmed, its last
// path segment (models/ or a relay's provider/ before it); the request
// still goes to the name as given.
func gemini2xImage(model string) bool {
	name := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	return strings.HasPrefix(name, "gemini-2") && strings.Contains(name, "image")
}
