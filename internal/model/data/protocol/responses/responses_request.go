package responses

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/responses"
	"github.com/openai/openai-go/v3/shared"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
)

// responsesManaged are the request fields the Responses row owns or reserves:
// the stateless contract (no stored or chained responses, no background
// mode), the input, instructions (omitted so system instructions travel as
// leading developer items in input), the tools and the search budget. A
// channel's dialect params may set any other field, never one of these.
var responsesManaged = map[string]bool{
	"model": true, "input": true, "instructions": true, "stream": true, "store": true,
	"previous_response_id": true, "conversation": true, "background": true,
	"include": true, "tools": true, "tool_choice": true, "max_tool_calls": true,
}

// responsesParams is cfg's dialect params as request options, refused when
// one names a field the row manages: the check runs when the client is
// built, so a misconfigured channel fails over instead of failing the call.
// A dotted key sets a nested field and is judged by its first segment.
func responsesParams(cfg app.ModelConfig) ([]option.RequestOption, error) {
	var opts []option.RequestOption
	// In key order: each param is appended to the body as set, and the same
	// channel must send the same bytes.
	for _, k := range slices.Sorted(maps.Keys(cfg.Params)) {
		if !codec.PlainPath(k) {
			return nil, fmt.Errorf("protocol: channel param %q is not a plain dotted path", k)
		}
		top, _, _ := strings.Cut(k, ".")
		if responsesManaged[top] {
			return nil, fmt.Errorf("protocol: channel param %q sets a field the Responses API row manages", k)
		}
		opts = append(opts, option.WithJSONSet(k, cfg.Params[k]))
	}
	return opts, nil
}

// errResponsesStop: the Responses API has no stop sequences.
var errResponsesStop = errors.New("protocol: the Responses API takes no stop sequences")

// responsesRequest is the stateless request for in: the whole history every
// turn, nothing stored upstream. The callback input comes back even when
// the request cannot be built, so the failure is reported as the call's.
func (m *responsesModel) responsesRequest(in []*schema.Message, opts []einomodel.Option) (responses.ResponseNewParams, *einomodel.CallbackInput, error) {
	o := einomodel.GetCommonOptions(&einomodel.Options{Tools: m.tools}, opts...)
	conf := &einomodel.Config{Model: m.cfg.Upstream}
	cb := &einomodel.CallbackInput{Messages: in, Tools: o.Tools, ToolChoice: o.ToolChoice, Config: conf}
	p, err := m.build(in, o, conf)
	return p, cb, err
}

func (m *responsesModel) build(in []*schema.Message, o *einomodel.Options, conf *einomodel.Config) (responses.ResponseNewParams, error) {
	if len(o.Stop) > 0 {
		return responses.ResponseNewParams{}, errResponsesStop
	}
	input, err := responsesInput(in)
	if err != nil {
		return responses.ResponseNewParams{}, err
	}
	p := responses.ResponseNewParams{
		Model: shared.ResponsesModel(m.cfg.Upstream),
		Input: responses.ResponseNewParamsInputUnion{OfInputItemList: input},
		Store: param.NewOpt(false),
	}
	if m.cfg.UserID != "" {
		p.PromptCacheKey = param.NewOpt(responsesPromptCacheKey(m.cfg.UserID))
	}
	if p.Tools, err = responsesTools(o.Tools); err != nil {
		return responses.ResponseNewParams{}, err
	}
	if len(p.Tools) > 0 {
		if p.ToolChoice, err = responsesToolChoice(o.ToolChoice, o.AllowedToolNames, o.Tools); err != nil {
			return responses.ResponseNewParams{}, err
		}
	}
	searchRequest(m.cfg.Search, &p)
	responsesReasoning(m.cfg, &p)
	if err := responsesOutput(m.cfg, &p); err != nil {
		return responses.ResponseNewParams{}, err
	}
	switch {
	case m.cfg.MaxOutput > 0:
		p.MaxOutputTokens, conf.MaxTokens = param.NewOpt(int64(m.cfg.MaxOutput)), m.cfg.MaxOutput
	case o.MaxTokens != nil:
		p.MaxOutputTokens, conf.MaxTokens = param.NewOpt(int64(*o.MaxTokens)), *o.MaxTokens
	}
	if o.Temperature != nil {
		p.Temperature, conf.Temperature = param.NewOpt(float64(*o.Temperature)), *o.Temperature
	}
	if o.TopP != nil {
		p.TopP, conf.TopP = param.NewOpt(float64(*o.TopP)), *o.TopP
	}
	return p, nil
}

// responsesPromptCacheKey derives a deterministic RFC 4122 v4-shaped UUID from
// the opaque end-user hash so OpenAI and upstream gateways bucket the user's
// requests onto one prompt-cache domain without exposing the raw owner ID.
func responsesPromptCacheKey(id string) string {
	sum := sha256.Sum256([]byte("mochy/openai-prompt-cache-key/v1:" + id))
	sum[6] = (sum[6] & 0x0f) | 0x40
	sum[8] = (sum[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// responsesReasoning sets the reasoning fields cfg asks for. A model is
// treated as reasoning when it has a family, the user's own ladder, or an
// explicit effort. Its level resolves as on every protocol: cfg.Effort,
// else the user's ladder, else the nearest level on the family's official
// ladder (off on a family without off lands on its lowest level). None is
// sent as such, since leaving the effort out lets the upstream pick its
// default; auto and unset leave it out on purpose. Summaries and the
// encrypted reasoning, which a stateless next turn replays, are asked for
// whenever the model reasons.
func responsesReasoning(cfg app.ModelConfig, p *responses.ResponseNewParams) {
	if cfg.Family.Name == "" && !cfg.CustomThinking && cfg.Effort == "" {
		return
	}
	effort := cfg.Effort
	if effort == "" {
		effort = string(codec.FamilyLevel(cfg))
	}
	if effort == string(kernel.ThinkingOff) {
		effort = codec.EffortNone
	}
	if effort != "" {
		p.Reasoning.Effort = shared.ReasoningEffort(effort)
	}
	if effort == codec.EffortNone {
		return
	}
	p.Reasoning.Summary = shared.ReasoningSummaryAuto
	p.Include = append(p.Include, responses.ResponseIncludableReasoningEncryptedContent)
}

// responsesOutput constrains the reply to cfg's strict schema, if any.
func responsesOutput(cfg app.ModelConfig, p *responses.ResponseNewParams) error {
	if cfg.Output == nil {
		return nil
	}
	var schema map[string]any
	if err := json.Unmarshal(cfg.Output.Schema, &schema); err != nil {
		return fmt.Errorf("protocol: output schema: %w", err)
	}
	p.Text.Format = responses.ResponseFormatTextConfigUnionParam{OfJSONSchema: &responses.ResponseFormatTextJSONSchemaConfigParam{
		Name: cfg.Output.Name, Schema: schema, Strict: param.NewOpt(true)}}
	return nil
}

// responsesTools declares tools as flat functions, never strict: a strict
// function makes every property required, and the tools have optional
// parameters. A tool without parameters declares an empty object.
func responsesTools(tools []*schema.ToolInfo) ([]responses.ToolUnionParam, error) {
	var out []responses.ToolUnionParam
	for _, t := range tools {
		if t == nil {
			continue
		}
		params := map[string]any{"type": "object", "properties": map[string]any{}}
		if t.ParamsOneOf != nil {
			s, err := t.ToJSONSchema()
			if err != nil {
				return nil, fmt.Errorf("protocol: tool %q schema: %w", t.Name, err)
			}
			if s != nil {
				b, err := json.Marshal(s)
				if err != nil {
					return nil, fmt.Errorf("protocol: tool %q schema: %w", t.Name, err)
				}
				params = nil
				if err := json.Unmarshal(b, &params); err != nil {
					return nil, fmt.Errorf("protocol: tool %q schema: %w", t.Name, err)
				}
			}
		}
		fn := &responses.FunctionToolParam{Name: t.Name, Parameters: params, Strict: param.NewOpt(false)}
		if t.Desc != "" {
			fn.Description = param.NewOpt(t.Desc)
		}
		out = append(out, responses.ToolUnionParam{OfFunction: fn})
	}
	return out, nil
}

// responsesToolChoice maps eino's choice as the Chat Completions row does:
// forbidden is none; allowed is auto, over the allowed tools when names are
// given; forced is required, one allowed name forcing that function and
// several limiting the choice to them. An allowed name the request does
// not declare fails the request.
func responsesToolChoice(c *schema.ToolChoice, allowed []string, tools []*schema.ToolInfo) (responses.ResponseNewParamsToolChoiceUnion, error) {
	mode := func(o responses.ToolChoiceOptions) responses.ResponseNewParamsToolChoiceUnion {
		return responses.ResponseNewParamsToolChoiceUnion{OfToolChoiceMode: param.NewOpt(o)}
	}
	if c == nil {
		return responses.ResponseNewParamsToolChoiceUnion{}, nil
	}
	for _, n := range allowed {
		if !slices.ContainsFunc(tools, func(t *schema.ToolInfo) bool { return t != nil && t.Name == n }) {
			return responses.ResponseNewParamsToolChoiceUnion{}, fmt.Errorf("protocol: allowed tool %q is not among the request's tools", n)
		}
	}
	only := func(m responses.ToolChoiceAllowedMode) responses.ResponseNewParamsToolChoiceUnion {
		list := make([]map[string]any, len(allowed))
		for i, n := range allowed {
			list[i] = map[string]any{"type": "function", "name": n}
		}
		return responses.ResponseNewParamsToolChoiceUnion{OfAllowedTools: &responses.ToolChoiceAllowedParam{Mode: m, Tools: list}}
	}
	switch {
	case *c == schema.ToolChoiceForbidden:
		return mode(responses.ToolChoiceOptionsNone), nil
	case *c == schema.ToolChoiceForced && len(allowed) == 1:
		return responses.ResponseNewParamsToolChoiceUnion{OfFunctionTool: &responses.ToolChoiceFunctionParam{Name: allowed[0]}}, nil
	case *c == schema.ToolChoiceForced && len(allowed) > 1:
		return only(responses.ToolChoiceAllowedModeRequired), nil
	case *c == schema.ToolChoiceForced:
		return mode(responses.ToolChoiceOptionsRequired), nil
	case len(allowed) > 0:
		return only(responses.ToolChoiceAllowedModeAuto), nil
	}
	return mode(responses.ToolChoiceOptionsAuto), nil
}
