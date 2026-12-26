package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/cloudwego/eino/callbacks"
	"github.com/cloudwego/eino/components"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/data/protocol/pureimage"
)

// ChatCompletions is the row of every format that speaks Chat Completions
// (old formatFactories: ollama and newapi built the openai client, and
// DeepSeek goes through it too so images are sent). It and
// OpenRouter are built on the official SDK's chat completions service,
// with the stream framed here (sseReader); OpenRouter's own SDK carries
// neither the request's extra fields nor the reply's annotations and
// images, so its dialect is this one's (decisions).
var ChatCompletions = codec.Format{
	NewClient: newChat(chatDialect{name: "OpenAI", row: "chat", base: codec.OpenAIDefaultBase}),
	Slot:      egress.AuthSlot{Header: "Authorization", Prefix: "Bearer "},
}

// OpenRouter is the OpenRouter row (old formatFactories "openrouter"): its
// Chat Completions dialect with one reasoning field for every model.
var OpenRouter = codec.Format{
	NewClient: newChat(chatDialect{name: "OpenRouter", row: "openrouter", base: codec.OpenRouterDefaultBase, openRouter: true}),
	Slot:      egress.AuthSlot{Header: "Authorization", Prefix: "Bearer "},
	Found:     openRouterFound,
}

// RedundantExtras returns Extra keys this row emits for searchModel that must
// be stripped before replies leave protocol.
func RedundantExtras() []string { return []string{chatSearchKey} }

// chatDialect is what differs between the Chat Completions rows. name is
// the client's type in callbacks, row its name in errors, base the API a
// channel without one sends to. openRouter is OpenRouter's dialect: one
// reasoning object for every model in place of the effort and the
// family's switch, the reply's reasoning_details sent back on the next
// request, and its generated images.
type chatDialect struct {
	name, row, base string
	openRouter      bool
}

// chatModel is one attempt's Chat Completions client.
type chatModel struct {
	svc     openai.ChatCompletionService
	cfg     app.ModelConfig
	dialect chatDialect
	effort  string
	// extras are the request's top-level fields beside the SDK's: the
	// family's switch, the output schema, the channel's params, OpenRouter's
	// reasoning and web plugin, later ones winning (chatExtras).
	extras map[string]any
	// tools are the ones WithTools bound; a call's own replace them.
	tools []*schema.ToolInfo
}

// newChat builds a Chat Completions client; a model whose output is only
// images gets the dialect's image API client instead (newPureImage), and an
// OpenRouter model whose output includes images is asked whole
// (chatImageModel).
func newChat(d chatDialect) func(context.Context, app.ModelConfig, *http.Client) (einomodel.ToolCallingChatModel, error) {
	return func(_ context.Context, cfg app.ModelConfig, hc *http.Client) (einomodel.ToolCallingChatModel, error) {
		if cfg.Upstream == "" {
			return nil, errors.New("protocol: a chat completions model needs its upstream name")
		}
		if cfg.Caps.IsPureImage() {
			return pureimage.New(cfg, hc, d.openRouter)
		}
		extras, effort, err := chatExtras(cfg, d)
		if err != nil {
			return nil, err
		}
		base := cfg.BaseURL
		if base == "" {
			base = d.base
		}
		image := d.openRouter && cfg.Caps.OutputsImage()
		if image {
			hc = codec.BoundedClient(hc, codec.MaxImageResponseBytes)
		}
		svc := openai.NewChatCompletionService(option.WithHTTPClient(hc), option.WithBaseURL(base),
			option.WithAPIKey(egress.PlaceholderKey), option.WithMaxRetries(0))
		m := &chatModel{svc: svc, cfg: cfg, dialect: d, effort: effort, extras: extras}
		if image {
			return &chatImageModel{inner: m, fetch: cfg.FetchImage, maxImages: codec.BatchImageLimit(cfg)}, nil
		}
		return m, nil
	}
}

// chatManaged are the top-level fields the Chat Completions row owns.
var chatManaged = map[string]bool{
	"model": true, "messages": true, "tools": true, "tool_choice": true, "stream": true, "stream_options": true,
}

// chatExtras are cfg's top-level fields beside the SDK's typed ones, and
// the reasoning effort that is one of them. The channel's params are the
// operator's, so they win over the family's thinking fields and the output
// schema; on OpenRouter the reasoning object, when the level asks for one,
// the web plugin of a search and the image output of a model that makes
// images win over them.
func chatExtras(cfg app.ModelConfig, d chatDialect) (map[string]any, string, error) {
	for k := range cfg.Params {
		if chatManaged[k] {
			return nil, "", fmt.Errorf("protocol: channel param %q sets a field the Chat Completions row manages", k)
		}
	}
	extras := map[string]any{}
	effort := ""
	if !d.openRouter {
		var fields map[string]any
		effort, fields = codec.ChatThinking(cfg)
		if cfg.Effort != "" {
			effort, fields = cfg.Effort, nil
		}
		for k, v := range fields {
			extras[k] = v
		}
	}
	if f, err := responseFormat(cfg); err != nil {
		return nil, "", err
	} else if f != nil {
		extras["response_format"] = f
	}
	for k, v := range cfg.Params {
		extras[k] = v
	}
	if d.openRouter {
		if r := openRouterReasoning(cfg); r != nil {
			extras["reasoning"] = r
		}
		if cfg.Search != nil {
			extras["plugins"] = []any{map[string]any{"id": "web"}}
		}
		if cfg.Caps.OutputsImage() {
			openRouterImageExtras(cfg, extras)
		}
	}
	return extras, effort, nil
}

// responseFormat is the Chat Completions response_format of cfg's output
// schema, nil without one; OpenRouter takes the same field.
func responseFormat(cfg app.ModelConfig) (map[string]any, error) {
	if cfg.Output == nil {
		return nil, nil
	}
	var schema map[string]any
	if err := json.Unmarshal(cfg.Output.Schema, &schema); err != nil {
		return nil, fmt.Errorf("protocol: output schema: %w", err)
	}
	if schema == nil {
		return nil, errors.New("protocol: output schema is not an object")
	}
	return map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": cfg.Output.Name, "strict": true, "schema": schema}}, nil
}

// WithTools binds tools, failing at once on one the API cannot take.
func (m *chatModel) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	if _, _, err := chatTools(tools); err != nil {
		return nil, err
	}
	c := *m
	c.tools = tools
	return &c, nil
}

// IsCallbacksEnabled: the client reports its own start and end, once per
// call, as the SDK clients of the other rows do.
func (m *chatModel) IsCallbacksEnabled() bool { return true }

func (m *chatModel) GetType() string { return m.dialect.name }

func (m *chatModel) Generate(ctx context.Context, in []*schema.Message, opts ...einomodel.Option) (out *schema.Message, err error) {
	ctx = callbacks.EnsureRunInfo(ctx, m.GetType(), components.ComponentOfChatModel)
	req, cbIn, err := m.chatRequest(in, opts, false)
	ctx = callbacks.OnStart(ctx, cbIn)
	defer func() {
		if err != nil {
			callbacks.OnError(ctx, err)
		}
	}()
	if err != nil {
		return nil, err
	}
	var raw *http.Response
	if _, err = m.svc.New(ctx, req, option.WithResponseBodyInto(&raw)); err != nil {
		return nil, openAIFailure(raw, err)
	}
	var reply openai.ChatCompletion
	body, replaced, err := codec.JSONReply(m.dialect.row, raw, &reply)
	if err != nil {
		return nil, err
	}
	if out, err = m.chatMessage(body, &reply, replaced); err != nil {
		return nil, err
	}
	callbacks.OnEnd(ctx, codec.CallbackOutput(out, cbIn.Config))
	return out, nil
}

// Stream sends the request with stream set and frames the reply itself, so
// every event reaches the state machine (chatStream), whatever the
// upstream's framing quirks.
func (m *chatModel) Stream(ctx context.Context, in []*schema.Message, opts ...einomodel.Option) (
	_ *schema.StreamReader[*schema.Message], err error) {
	ctx = callbacks.EnsureRunInfo(ctx, m.GetType(), components.ComponentOfChatModel)
	req, cbIn, err := m.chatRequest(in, opts, true)
	ctx = callbacks.OnStart(ctx, cbIn)
	defer func() {
		if err != nil {
			callbacks.OnError(ctx, err)
		}
	}()
	if err != nil {
		return nil, err
	}
	var raw *http.Response
	if _, err = m.svc.New(ctx, req, streamOptions(&raw)...); err != nil {
		return nil, openAIFailure(raw, err)
	}
	return codec.OpenStream(ctx, raw, cbIn.Config, m.dialect.row, func(emit func(*schema.Message)) codec.EventRow {
		s := &chatStream{emit: emit, dialect: m.dialect}
		return codec.EventRow{Handle: s.handle, EOF: s.eof, OnAbort: s.onAbort}
	})
}
