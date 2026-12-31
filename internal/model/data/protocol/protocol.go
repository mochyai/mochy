// Package protocol implements model/app.ChatModels: one row per wire
// format in a static table, how to build a client and where the key goes.
// The Chat Completions formats (openai, and deepseek, ollama and newapi,
// which speak it too), openrouter, openairesponses and anthropic are built
// on the official SDKs' services; google is written with genai's types and
// sent and read here. Other formats return domain.ErrUnsupportedFormat.
package protocol

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/mochyai/mochy/internal/llm"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/anthropic"
	"github.com/mochyai/mochy/internal/model/data/protocol/chat"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/data/protocol/gemini"
	"github.com/mochyai/mochy/internal/model/data/protocol/pureimage"
	"github.com/mochyai/mochy/internal/model/data/protocol/responses"
	"github.com/mochyai/mochy/internal/model/domain"
)

var wireFormats = map[domain.WireProtocol]codec.Format{
	domain.WireChatCompletions: chat.ChatCompletions,
	domain.WireChatOpenRouter:  chat.OpenRouter,
	domain.WireAnthropic:       anthropic.Row,
	domain.WireGemini:          gemini.Row,
	domain.WireResponses:       responses.Row,
}

var publicExtraScrubbers = []codec.ExtraScrubber{
	responses.ScrubPublicExtra,
	anthropic.ScrubPublicExtra,
}

var redundantExtras = func() []string {
	var out []string
	out = append(out, chat.RedundantExtras()...)
	out = append(out, responses.RedundantExtras()...)
	out = append(out, anthropic.RedundantExtras()...)
	out = append(out, gemini.RedundantExtras()...)
	return out
}()

// Models is stateless and safe for concurrent use.
type Models struct{}

var _ app.ChatModels = Models{}

// New builds a fresh client for one attempt: the key is
// egress.PlaceholderKey, rt is the only transport (behind the rewrite to
// cfg.Endpoint when set), redirects fail without being followed, and the
// SDK does not retry. The client is wrapped to keep foreign Extras out of
// the request and record cfg.Origin on its output, and, for a format whose
// tool messages carry only text, to move tool result images into a user
// message. With cfg.Search the format's search goes on every request and
// each reply reports what it found (searchModel); a format without one
// refuses.
func (Models) New(ctx context.Context, f domain.Format, cfg app.ModelConfig, rt http.RoundTripper) (llm.ToolCallingChatModel, error) {
	row, err := lookup(f)
	if err != nil {
		return nil, err
	}
	if cfg.Search != nil && row.Found == nil {
		return nil, fmt.Errorf("protocol: format %q has no built-in search", f)
	}
	if cfg.Search != nil && cfg.Caps.IsPureImage() {
		return nil, errors.New("protocol: image-only model has no built-in search")
	}
	hc := &http.Client{
		Transport:     codec.WithEndpoint(rt, cfg.Endpoint, cfg.Upstream),
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("protocol: upstream redirect refused") },
	}
	wire := domain.TraitsOf(f).Wire
	var inner llm.ToolCallingChatModel
	if cfg.Caps.IsPureImage() && (wire == domain.WireChatCompletions || wire == domain.WireChatOpenRouter) {
		if cfg.Upstream == "" {
			return nil, errors.New("protocol: a chat completions model needs its upstream name")
		}
		inner, err = pureimage.New(cfg, hc, wire == domain.WireChatOpenRouter)
	} else {
		inner, err = row.NewClient(ctx, cfg, hc)
	}
	if err != nil {
		return nil, err
	}
	if cfg.Search != nil {
		inner = codec.NewSearchModel(inner, row.Found)
	}
	if !cfg.Caps.IsPureImage() {
		if !row.ToolImages {
			inner = codec.NewHoistModel(inner)
		}
		inner = codec.NewAssistantImageModel(inner, cfg.Origin, row.PreserveAssistantImages)
	}
	return codec.NewOriginModel(
		inner,
		cfg.Origin,
		codec.EndpointPrint(string(f), cfg.BaseURL, cfg.Endpoint),
		publicExtraScrubbers,
		redundantExtras,
	), nil
}

// Slot is where the key goes and any location-specific headers the wire
// protocol requires. An unregistered format gets the zero slot; New already
// refuses it, so nothing is sent.
func (Models) Slot(f domain.Format, loc egress.Location) (egress.AuthSlot, http.Header) {
	if !domain.Servable(f) {
		return egress.AuthSlot{}, nil
	}
	wire := domain.TraitsOf(f).Wire
	row := wireFormats[wire]
	if loc == egress.LocationBrowser && wire == domain.WireAnthropic {
		return row.Slot, http.Header{"Anthropic-Dangerous-Direct-Browser-Access": {"true"}}
	}
	return row.Slot, nil
}

func lookup(f domain.Format) (codec.Format, error) {
	if !domain.Servable(f) {
		return codec.Format{}, fmt.Errorf("%w: %q is not registered in protocol", domain.ErrUnsupportedFormat, f)
	}
	row, ok := wireFormats[domain.TraitsOf(f).Wire]
	if !ok {
		return codec.Format{}, fmt.Errorf("%w: %q is not registered in protocol", domain.ErrUnsupportedFormat, f)
	}
	return row, nil
}
