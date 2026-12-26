package anthropic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/cloudwego/eino/callbacks"
	"github.com/cloudwego/eino/components"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
)

// Row is the Messages API row, built on the official SDK's
// message service with the stream framed here (sseReader). A reply's
// thinking goes back with its signature, alone or in the reply's block
// order (claudeBlocksKey). Tool results carry their images themselves.
var Row = codec.Format{
	NewClient:  newClaude,
	Slot:       egress.AuthSlot{Header: "X-Api-Key"},
	ToolImages: true,
	Found:      claudeFound,
}

// RedundantExtras returns Extra keys this row emits for searchModel that must
// be stripped before replies leave protocol.
func RedundantExtras() []string { return []string{claudeSearchKey} }

// claudeSignature is the Extra a reply's thinking signature is kept
// under; history has always stored it by this name.
const claudeSignature = "_eino_claude_thinking_signature"

// claudeDefaultBase is the official API, for a channel that names none.
const claudeDefaultBase = "https://api.anthropic.com/"

// claudeManaged are the top-level request fields the Messages API row owns.
var claudeManaged = map[string]bool{
	"model": true, "messages": true, "system": true, "stream": true,
	"tools": true, "tool_choice": true, "max_tokens": true,
}

func claudeParams(cfg app.ModelConfig) ([]option.RequestOption, error) {
	var opts []option.RequestOption
	for _, k := range slices.Sorted(maps.Keys(cfg.Params)) {
		if !codec.PlainPath(k) {
			return nil, fmt.Errorf("protocol: channel param %q is not a plain dotted path", k)
		}
		top, _, _ := strings.Cut(k, ".")
		if claudeManaged[top] {
			return nil, fmt.Errorf("protocol: channel param %q sets a field the Messages API row manages", k)
		}
		opts = append(opts, option.WithJSONSet(k, cfg.Params[k]))
	}
	return opts, nil
}

// claudeModel is one attempt's Messages API client.
type claudeModel struct {
	svc    anthropic.MessageService
	cfg    app.ModelConfig
	params []option.RequestOption
	// schema is the reply's structured output schema, read when the
	// client is built so a bad one fails over.
	schema map[string]any
	tools  []*schema.ToolInfo
}

// newClaude builds the client. The service is built directly, not through
// the SDK's client, which reads the environment; the SDK does not retry
// (the call does), and the base is always given. Thinking, effort and the
// channel's params are fields of every request, Generate's and Stream's.
func newClaude(_ context.Context, cfg app.ModelConfig, hc *http.Client) (einomodel.ToolCallingChatModel, error) {
	if cfg.Upstream == "" {
		return nil, errors.New("protocol: the Messages API needs a model")
	}
	m := &claudeModel{cfg: cfg}
	if cfg.Output != nil {
		if err := json.Unmarshal(cfg.Output.Schema, &m.schema); err != nil {
			return nil, fmt.Errorf("protocol: output schema: %w", err)
		}
		if m.schema == nil {
			return nil, errors.New("protocol: output schema is not an object")
		}
	}
	// In key order: each param is set on the body as given, the operator's
	// value over the request's own, and the same channel must send the same
	// bytes. Protocol-managed fields are refused at client construction.
	var err error
	if m.params, err = claudeParams(cfg); err != nil {
		return nil, err
	}
	base := cfg.BaseURL
	if base == "" {
		base = claudeDefaultBase
	}
	m.svc = anthropic.NewMessageService(option.WithHTTPClient(hc), option.WithBaseURL(base),
		option.WithAPIKey(egress.PlaceholderKey), option.WithMaxRetries(0))
	return m, nil
}

func (m *claudeModel) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	c := *m
	c.tools = tools
	return &c, nil
}

// IsCallbacksEnabled: the client reports its own start and end, once per
// call, as the SDK clients of the other rows do.
func (m *claudeModel) IsCallbacksEnabled() bool { return true }

func (m *claudeModel) GetType() string { return "Claude" }

// Generate is a collected Stream: the SDK refuses a non-streamed request
// whose output budget may take over ten minutes, which every current
// model's is, and the stream reports the same reply and usage.
func (m *claudeModel) Generate(ctx context.Context, in []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	sr, err := m.Stream(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return collectStream(sr)
}

// collectStream joins a reply's chunks. A reply that fails after billing
// reports its usage with the error, for the attempt to settle once.
func collectStream(sr *schema.StreamReader[*schema.Message]) (*schema.Message, error) {
	defer sr.Close()
	var (
		chunks   []*schema.Message
		usage    schema.TokenUsage
		reported bool
	)
	for {
		c, err := sr.Recv()
		// Only the stream's own end: a read error may wrap io.EOF.
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, &app.UsageError{Usage: usage, Err: err}
		}
		if c != nil && c.ResponseMeta != nil && c.ResponseMeta.Usage != nil {
			app.MergeUsage(&usage, c.ResponseMeta.Usage)
			reported = true
		}
		chunks = append(chunks, c)
	}
	out, err := schema.ConcatMessages(chunks)
	if err != nil {
		return nil, &app.UsageError{Usage: usage, Err: err}
	}
	if reported && out != nil {
		if out.ResponseMeta == nil {
			out.ResponseMeta = &schema.ResponseMeta{}
		}
		u := usage
		out.ResponseMeta.Usage = &u
	}
	return out, nil
}

// Stream sends the request through the SDK and frames the reply itself
// (claudeStream). An error before the stream opens is the call's, as the
// SDK reports it.
func (m *claudeModel) Stream(ctx context.Context, in []*schema.Message, opts ...einomodel.Option) (
	_ *schema.StreamReader[*schema.Message], err error) {
	ctx = callbacks.EnsureRunInfo(ctx, m.GetType(), components.ComponentOfChatModel)
	req, cbIn, prefix, err := m.claudeRequest(in, opts)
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
	call := append(append([]option.RequestOption(nil), m.params...), option.WithResponseInto(&raw))
	if err = m.svc.NewStreaming(ctx, req, call...).Err(); err != nil {
		return nil, claudeFit(fmt.Errorf("create new streaming message fail: %w", err))
	}
	searching, reqID := m.cfg.Search != nil, raw.Header.Get("request-id")
	return codec.OpenStream(ctx, raw, cbIn.Config, "claude", func(emit func(*schema.Message)) codec.EventRow {
		s := newClaudeStream(emit, searching, reqID)
		s.prefix = prefix
		return codec.EventRow{Handle: s.handle, EOF: s.whole, OnAbort: s.onAbort}
	})
}

// claudeThinking sets what a request carries for cfg's thinking (old
// claudeAdapter.injectOpts and effort; code:model#50): off is thinking
// disabled; anything else is adaptive thinking, shown summarized (Claude 5
// sends only the signature otherwise), its effort in output_config where
// the level is a word the family takes. Nothing asks for a thinking
// budget, which Haiku 5.5 rejects. Unset, auto and a level with nothing
// near on the family's ladder go adaptive with no effort: the model
// decides, and sending no thinking at all lets some gateways stream it as
// plain text. A call's own effort overrides the level.
func claudeThinking(cfg app.ModelConfig, p *anthropic.MessageNewParams) {
	adaptive := anthropic.ThinkingConfigParamUnion{OfAdaptive: &anthropic.ThinkingConfigAdaptiveParam{
		Display: anthropic.ThinkingConfigAdaptiveDisplaySummarized}}
	if cfg.Effort != "" {
		p.Thinking, p.OutputConfig.Effort = adaptive, anthropic.OutputConfigEffort(cfg.Effort)
		return
	}
	level := codec.FamilyLevel(cfg)
	if level == kernel.ThinkingOff {
		p.Thinking = anthropic.ThinkingConfigParamUnion{OfDisabled: &anthropic.ThinkingConfigDisabledParam{}}
		return
	}
	p.Thinking = adaptive
	if level != "" && (cfg.CustomThinking || codec.FamilyEffort(cfg.Family.Name)) {
		p.OutputConfig.Effort = anthropic.OutputConfigEffort(level)
	}
}

// claudeOutputLimit is the Messages API rejection of input plus max_tokens
// over the window: input, then window.
var claudeOutputLimit = regexp.MustCompile("input length and `max_tokens` exceed context limit: (\\d+) \\+ \\d+ > (\\d+)")

// claudeMinOutput is the smallest output budget worth a request; below it
// the input itself has filled the window.
const claudeMinOutput = 3000

// claudeFit is err, or the OutputTooLong naming what the window leaves
// (old fitOutput: window - input - 1000); with less than claudeMinOutput
// left err stays the rejection, a context overflow.
func claudeFit(err error) error {
	m := claudeOutputLimit.FindStringSubmatch(err.Error())
	if m == nil {
		return err
	}
	input, ierr := strconv.Atoi(m[1])
	window, werr := strconv.Atoi(m[2])
	if ierr != nil || werr != nil {
		return err
	}
	if fit := window - input - 1000; fit >= claudeMinOutput {
		return &app.OutputTooLong{MaxOutput: fit, Err: err}
	}
	return err
}

// claudeMaxOutput is the default output ceiling for latest-generation Claude
// models: the Messages API requires max_tokens; asking for the ceiling keeps
// long answers possible, and claudeFit retries with a smaller budget when the
// prompt plus max_tokens exceeds the window.
const claudeMaxOutput = 128_000

// claudeDefaultMaxOutput returns the max_tokens budget for a Messages request:
// claudeMaxOutput by default, clamped down when the catalog records a smaller
// probed max_output limit for the model.
func claudeDefaultMaxOutput(modelMaxOutput int) int {
	if modelMaxOutput > 0 && modelMaxOutput < claudeMaxOutput {
		return modelMaxOutput
	}
	return claudeMaxOutput
}
