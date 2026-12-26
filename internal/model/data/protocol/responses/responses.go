package responses

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/cloudwego/eino/callbacks"
	"github.com/cloudwego/eino/components"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/responses"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/data/protocol/openaihttp"
)

// Row is the OpenAI Responses API row, built on the official
// SDK's responses service with the stream framed here (sseReader). Every
// request is stateless: nothing is stored upstream, the whole history goes
// each turn, and reasoning comes back encrypted for the next turn to send
// (responsesItemsKey). Tool results carry their images themselves.
var Row = codec.Format{
	NewClient:  newResponses,
	Slot:       egress.AuthSlot{Header: "Authorization", Prefix: "Bearer "},
	ToolImages: true,
	Found:      responsesFound,
}

// RedundantExtras returns Extra keys this row emits for searchModel that must
// be stripped before replies leave protocol.
func RedundantExtras() []string { return []string{responsesSearchKey} }

// responsesModel is one attempt's Responses client.
type responsesModel struct {
	svc    responses.ResponseService
	cfg    app.ModelConfig
	params []option.RequestOption
	tools  []*schema.ToolInfo
}

// newResponses builds the client. The service is built directly, not
// through the SDK's client, which reads the environment; the SDK does not
// retry, and the base is always given.
func newResponses(_ context.Context, cfg app.ModelConfig, hc *http.Client) (einomodel.ToolCallingChatModel, error) {
	params, err := responsesParams(cfg)
	if err != nil {
		return nil, err
	}
	base := cfg.BaseURL
	if base == "" {
		base = codec.OpenAIDefaultBase
	}
	svc := responses.NewResponseService(option.WithHTTPClient(hc), option.WithBaseURL(base),
		option.WithAPIKey(egress.PlaceholderKey), option.WithMaxRetries(0))
	return &responsesModel{svc: svc, cfg: cfg, params: params}, nil
}

func (m *responsesModel) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	c := *m
	c.tools = tools
	return &c, nil
}

// IsCallbacksEnabled: the client reports its own start and end, once per
// call, as the SDK clients of the other rows do.
func (m *responsesModel) IsCallbacksEnabled() bool { return true }

func (m *responsesModel) GetType() string { return "OpenAIResponses" }

func (m *responsesModel) Generate(ctx context.Context, in []*schema.Message, opts ...einomodel.Option) (out *schema.Message, err error) {
	ctx = callbacks.EnsureRunInfo(ctx, m.GetType(), components.ComponentOfChatModel)
	req, cbIn, err := m.responsesRequest(in, opts)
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
	call := append(append([]option.RequestOption(nil), m.params...), option.WithResponseBodyInto(&raw))
	if _, err = m.svc.New(ctx, req, call...); err != nil {
		return nil, openaihttp.Failure(raw, err)
	}
	body, replaced, err := codec.JSONReply("responses", raw, nil)
	if err != nil {
		return nil, err
	}
	var resp responses.Response
	if err := json.Unmarshal(body, &resp); err != nil {
		if codec.ErrorShape(body) {
			code, message := responsesErrorShape(body)
			return nil, upstreamError("response failed", code, message)
		}
		return nil, fmt.Errorf("protocol: responses reply (%q) does not decode: %w: %s",
			raw.Header.Get("Content-Type"), err, codec.ReplyExcerpt(body))
	}
	if resp.Status == "" && codec.ErrorShape(body) {
		code, message := responsesErrorShape(body)
		uerr := upstreamError("response failed", code, message)
		if resp.JSON.Usage.Valid() {
			if u, perr := responsesUsage(resp.Usage); perr == nil && u != nil {
				return nil, &app.UsageError{Usage: *u, Err: uerr}
			}
		}
		return nil, uerr
	}
	if out, err = responseMessage(&resp, m.cfg.Search != nil, replaced); err != nil {
		return nil, err
	}
	callbacks.OnEnd(ctx, codec.CallbackOutput(out, cbIn.Config))
	return out, nil
}

// Stream sends the request with stream set and frames the reply itself, so
// every event reaches the state machine (responsesStream), whatever the
// upstream's framing quirks.
func (m *responsesModel) Stream(ctx context.Context, in []*schema.Message, opts ...einomodel.Option) (
	_ *schema.StreamReader[*schema.Message], err error) {
	ctx = callbacks.EnsureRunInfo(ctx, m.GetType(), components.ComponentOfChatModel)
	req, cbIn, err := m.responsesRequest(in, opts)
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
	call := append(append([]option.RequestOption(nil), m.params...), openaihttp.StreamOptions(&raw)...)
	if _, err = m.svc.New(ctx, req, call...); err != nil {
		return nil, openaihttp.Failure(raw, err)
	}
	searching := m.cfg.Search != nil
	return codec.OpenStream(ctx, raw, cbIn.Config, "responses", func(emit func(*schema.Message)) codec.EventRow {
		rs := newResponsesStream(emit, searching)
		return codec.EventRow{Handle: rs.handle, OnAbort: rs.onAbort}
	})
}
