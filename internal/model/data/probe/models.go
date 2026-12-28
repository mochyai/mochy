package probe

import (
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/mochyai/mochy/internal/model/domain"
)

var errShape = errors.New("unexpected list shape")

// raw is one model as an upstream lists it; only the fields read here.
type raw struct {
	ID                  string          `json:"id"`
	Name                string          `json:"name"`
	ContextLength       num             `json:"context_length"`
	ContextWindow       num             `json:"context_window"`
	MaxContextLength    num             `json:"max_context_length"`
	MaxOutputTokens     num             `json:"max_output_tokens"`
	MaxCompletionTokens num             `json:"max_completion_tokens"`
	MaxTokens           num             `json:"max_tokens"`
	DisplayName         string          `json:"display_name"`
	MaxInputTokens      num             `json:"max_input_tokens"`
	Pricing             json.RawMessage `json:"pricing"`
	TopProvider         *struct {
		MaxCompletionTokens num `json:"max_completion_tokens"`
	} `json:"top_provider"`
}

// rows reads {data:[…]} or a bare array.
func rows(body []byte) ([]raw, error) {
	var wrapped struct {
		Data *[]raw `json:"data"`
	}
	if err := json.Unmarshal(body, &wrapped); err == nil && wrapped.Data != nil {
		return *wrapped.Data, nil
	}
	var list []raw
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, errShape
	}
	return list, nil
}

// num is a number an upstream gives as a number or as text. Anything else
// (null, an object, words, and the words ParseFloat reads as numbers: NaN,
// Inf) reads as none, so one odd field never fails the whole list.
type num struct {
	v  float64
	ok bool
}

func (n *num) UnmarshalJSON(b []byte) error {
	v, err := strconv.ParseFloat(strings.Trim(string(b), `"`), 64)
	*n = num{v: v, ok: err == nil && finite(v)}
	return nil
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// positive is the first of ns that is at least 1 and at most MaxInt32, as a
// whole number; else 0. A count past that is no window: converting it to int
// would give a platform's guess.
func positive(ns ...num) int {
	for _, n := range ns {
		if n.ok && n.v >= 1 && n.v <= math.MaxInt32 {
			return int(n.v)
		}
	}
	return 0
}

// parseOpenAI reads an OpenAI-style list: DeepSeek, Kimi, xAI, 硅基流动,
// 百炼, MiniMax and any channel not known.
func parseOpenAI(body []byte) ([]domain.ChannelModel, error) {
	list, err := rows(body)
	if err != nil {
		return nil, err
	}
	out := make([]domain.ChannelModel, 0, len(list))
	for _, m := range list {
		if m.ID == "" {
			continue
		}
		out = append(out, domain.ChannelModel{
			ID:            m.ID,
			Name:          m.Name,
			ContextWindow: positive(m.ContextLength, m.ContextWindow, m.MaxContextLength),
			MaxOutput:     positive(m.MaxOutputTokens, m.MaxCompletionTokens),
		})
	}
	return out, nil
}

// parseAnthropic reads Anthropic's list.
func parseAnthropic(body []byte) ([]domain.ChannelModel, error) {
	list, err := rows(body)
	if err != nil {
		return nil, err
	}
	out := make([]domain.ChannelModel, 0, len(list))
	for _, m := range list {
		if m.ID == "" {
			continue
		}
		out = append(out, domain.ChannelModel{
			ID:            m.ID,
			Name:          m.DisplayName,
			ContextWindow: positive(m.MaxInputTokens),
			MaxOutput:     positive(m.MaxTokens, m.MaxOutputTokens),
		})
	}
	return out, nil
}

// parseOpenRouter reads OpenRouter's public list. Its prices are USD per
// token as text; a negative one (its router) is dropped.
func parseOpenRouter(body []byte) ([]domain.ChannelModel, error) {
	list, err := rows(body)
	if err != nil {
		return nil, err
	}
	out := make([]domain.ChannelModel, 0, len(list))
	for _, m := range list {
		if m.ID == "" {
			continue
		}
		cm := domain.ChannelModel{ID: m.ID, Name: m.Name, ContextWindow: positive(m.ContextLength)}
		if m.TopProvider != nil {
			cm.MaxOutput = positive(m.TopProvider.MaxCompletionTokens)
		}
		var p struct{ Prompt, Completion string }
		if json.Unmarshal(m.Pricing, &p) == nil {
			in, okIn := perMillion(p.Prompt)
			outP, okOut := perMillion(p.Completion)
			if okIn && okOut {
				cm.PriceIn, cm.PriceOut, cm.PriceCurrency = &in, &outP, "USD"
				cm.Free = in == 0 && outP == 0
			}
		}
		out = append(out, cm)
	}
	return out, nil
}

// perMillion turns a per-token price into one per million tokens, to six
// significant digits; false for none, a negative one, or one too large to
// scale.
func perMillion(s string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || v < 0 || !finite(v*1e6) {
		return 0, false
	}
	r, _ := strconv.ParseFloat(strconv.FormatFloat(v*1e6, 'g', 6, 64), 64) // formatted finite float always parses
	return r, true
}
