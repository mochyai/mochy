package codec

import (
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

// chatFamily is how a family takes thinking on Chat Completions, as its
// vendor documents it (old vendors.go; the sources are listed there and in
// domain's families). Keyed by domain.Family.Name.
type chatFamily struct {
	// effort: levels other than off go as reasoning_effort; without it the
	// family thinks or not, and only its switch is sent.
	effort bool
	// off and on are the fields of the family's switch; nil off sends
	// reasoning_effort none instead. nil auto sends no thinking fields.
	off, on, auto map[string]any
}

func thinkingType(t string) map[string]any {
	return map[string]any{"thinking": map[string]any{"type": t}}
}

var chatFamilies = map[string]chatFamily{
	"deepseek":     {effort: true, off: thinkingType("disabled"), on: thinkingType("enabled")},
	"glm":          {effort: true},
	"kimi":         {effort: true},
	"grok":         {effort: true},
	"minimax":      {off: thinkingType("disabled"), on: thinkingType("adaptive"), auto: thinkingType("adaptive")},
	"qwen":         {off: map[string]any{"enable_thinking": false}, on: map[string]any{"enable_thinking": true}},
	"doubao":       {effort: true, off: thinkingType("disabled"), on: thinkingType("enabled")},
	"mimo":         {off: thinkingType("disabled"), on: thinkingType("enabled")},
	"muse":         {effort: true},
	"claude-haiku": {effort: true},
	"claude":       {effort: true},
	"gpt-6-astra":  {effort: true},
	"gpt-6.1-sol":  {effort: true},
	"gpt-6-luna":   {effort: true},
	"openai":       {effort: true},
	"gemini":       {effort: true},
}

// EffortNone is the OpenAI protocol's effort for no reasoning.
const EffortNone = "none"

// ChatThinking is what a Chat Completions request carries for cfg: a
// reasoning effort and the family's switch fields. On the family's ladder
// a level goes to the nearest one there; a model of no family sends
// nothing. On the user's ladder every word but off goes as the effort
// beside the switch on, and off is the switch off, else effort none.
func ChatThinking(cfg app.ModelConfig) (effort string, fields map[string]any) {
	fam, known := chatFamilies[cfg.Family.Name]
	level := cfg.Thinking
	if level == kernel.ThinkingAuto {
		return "", fam.auto
	}
	if !cfg.CustomThinking {
		if !known {
			return "", nil
		}
		level = domain.Nearest(level, cfg.Family.Chat())
	}
	switch {
	case level == "":
		return "", nil
	case level != kernel.ThinkingOff && (fam.effort || cfg.CustomThinking):
		return string(level), fam.on
	case level != kernel.ThinkingOff:
		return "", fam.on
	case fam.off != nil:
		return "", fam.off
	}
	return EffortNone, nil
}

// FamilyLevel is the level cfg sends on any protocol: the user's as
// chosen, else the nearest one on the family's official ladder; "" sends
// nothing, as for a model of no family.
func FamilyLevel(cfg app.ModelConfig) kernel.ThinkingLevel {
	if cfg.Thinking == kernel.ThinkingAuto {
		return ""
	}
	if cfg.CustomThinking {
		return cfg.Thinking
	}
	return domain.Nearest(cfg.Thinking, cfg.Family.Official())
}

// FamilyEffort reports whether the family takes its levels as an effort
// word, whatever protocol carries it; without one it only thinks or not.
func FamilyEffort(name string) bool { return chatFamilies[name].effort }
