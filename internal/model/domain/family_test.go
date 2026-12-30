package domain

import (
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
)

// The family is the catalog model id's, without a gateway's "vendor/"
// prefix, case-insensitive, first match in table order (old vendors.go
// vendorOf; TestRenamedUpstreamFollowsCatalogFamily keys on the catalog id).
func TestFamilyOf(t *testing.T) {
	for _, c := range []struct {
		id, want string
	}{
		{"deepseek-v4-pro", "deepseek"},
		{"deepseek-ai/DeepSeek-V4-Pro", "deepseek"},
		{"glm-5.3", "glm"},
		{"kimi-k3", "kimi"},
		{"grok-4.7", "grok"},
		{"MiniMax-M3", "minimax"},
		{"qwen3.8-max", "qwen"},
		{"doubao-seed-2-1-pro", "doubao"},
		{"mimo-v2.6-flash", "mimo"},
		{"muse-spark-1.3", "muse"},
		{"claude-haiku-5-5", "claude-haiku"},
		{"anthropic/claude-opus-5-5", "claude"},
		{"gpt-6-astra", "gpt-6-astra"},
		{"gpt-6.1-sol", "gpt-6.1-sol"},
		{"gpt-6-luna", "gpt-6-luna"},
		{"openai/gpt-5.6-terra", "openai"},
		{"o3-mini", "openai"},
		{"gemini-4-argon", "gemini"},
		{"gemini-3-pro-image", "gemini"},
		{"ernie-5", ""},
		{"gpt-4o", ""},
		{"", ""},
	} {
		f, ok := EmbeddedModelBundle().FamilyOf(c.id)
		if got := f.Name; got != c.want || ok != (c.want != "") {
			t.Errorf("EmbeddedModelBundle().FamilyOf(%q) = %q %v, want %q", c.id, got, ok, c.want)
		}
	}
}

// Official ladders as main 910e189 lists them in official_thinking_levels.
func TestFamilyLadders(t *testing.T) {
	l := func(ls ...kernel.ThinkingLevel) []kernel.ThinkingLevel { return ls }
	off, low, med, high, xhigh, max := kernel.ThinkingOff, kernel.ThinkingLow, kernel.ThinkingMedium,
		kernel.ThinkingHigh, kernel.ThinkingXhigh, kernel.ThinkingMax
	for _, c := range []struct {
		id       string
		official []kernel.ThinkingLevel
	}{
		{"deepseek-v4-pro", l(off, low, high, max)},
		{"gpt-6.3-astra", l(low, med, high, xhigh, max)},
		{"gpt-6.2-astra", l(low, med, high, xhigh, max)},
		{"gpt-6.2-sol", l(low, med, high, xhigh, max)},
		{"gpt-6-astra", l(low, med, high, xhigh, max)},
		{"gpt-6-luna", l(off, low, med, high, xhigh, max)},
		{"claude-haiku-5-5", l(off, low, med, high, xhigh, max)},
		{"claude-opus-5-5", l(low, med, high, xhigh, max)},
		{"claude-opus-5-6", l(low, med, high, xhigh, max)},
		{"gemini-4-argon", l(low, med, high)},
		{"gemini-4-neon", l(low, med, high, xhigh)},
		{"gemini-4-hydrogen", l(low, med, high, xhigh)},
		{"gemini-helium", l(low, med, high, xhigh)},
		{"gemini-nano-banana-3", l(kernel.ThinkingMinimal, med, high)},
		{"grok-4.7", l(low, med, high, xhigh)},
		{"qwen3.8-max", l(off, high)},
		{"qwen4-max", l(off, high)},
		{"glm-5.3", l(low, high, max)},
		{"glm-5.4", l(low, high, max)},
		{"kimi-k3.2-flash", l(low, high, max)},
		{"minimax-m4", l(off, high)},
		{"doubao-seed-2-1-pro", l(off, low, med, high)},
		// minimal is a kernel level: official and selectable (main #151).
		{"muse-wonder", l(kernel.ThinkingMinimal, low, med, high, xhigh, max)},
	} {
		f, _ := EmbeddedModelBundle().FamilyOf(c.id)
		if !slices.Equal(f.Official(), c.official) {
			t.Errorf("%s official = %v, want %v", c.id, f.Official(), c.official)
		}
		if got := EmbeddedModelBundle().EffectiveThinking(c.id, ThinkingSupport{}).Levels; !slices.Equal(got, c.official) {
			t.Errorf("%s effective = %v, want %v", c.id, got, c.official)
		}
	}
}

func TestFamilyProtocolLadders(t *testing.T) {
	f, _ := EmbeddedModelBundle().FamilyOf("gpt-6-luna")
	chat := []kernel.ThinkingLevel{kernel.ThinkingOff, kernel.ThinkingLow, kernel.ThinkingMedium,
		kernel.ThinkingHigh, kernel.ThinkingXhigh}
	full := append(slices.Clone(chat), kernel.ThinkingMax)
	for _, format := range []Format{FormatOpenAI, FormatNewAPI, FormatOllama, FormatDeepSeek} {
		if got := f.Levels(format); !slices.Equal(got, chat) {
			t.Errorf("%s: %v, want %v", format, got, chat)
		}
	}
	for _, format := range []Format{FormatOpenAIResponses, FormatOpenRouter, FormatAnthropic, FormatGoogle} {
		if got := f.Levels(format); !slices.Equal(got, full) {
			t.Errorf("%s: %v, want %v", format, got, full)
		}
	}
	if got := f.Official(); !slices.Equal(got, full) {
		t.Errorf("official ladder changed: %v, want %v", got, full)
	}
}

// Following the family stores no ladder: the family's is read as the table
// is now, with no default, and a model of no family has none
// (TestUnknownFamilyHasNoLadder). A declared ladder is the user's even when
// it equals the family's (main-910e189#12: null versus a list).
func TestEffectiveThinking(t *testing.T) {
	toggle := []kernel.ThinkingLevel{kernel.ThinkingOff, kernel.ThinkingHigh}
	for _, c := range []struct {
		name, id string
		declared ThinkingSupport
		want     ThinkingSupport
		follows  bool
	}{
		{"family", "qwen3.8-max", ThinkingSupport{}, ThinkingSupport{Levels: toggle}, true},
		{"no family", "ernie-5", ThinkingSupport{}, ThinkingSupport{}, true},
		{"user ladder equal to the family's", "qwen3.8-max", ThinkingSupport{Levels: toggle}, ThinkingSupport{Levels: toggle}, false},
		{"user ladder, no family", "ernie-5", ThinkingSupport{Levels: toggle, Default: kernel.ThinkingHigh},
			ThinkingSupport{Levels: toggle, Default: kernel.ThinkingHigh}, false},
	} {
		got := EmbeddedModelBundle().EffectiveThinking(c.id, c.declared)
		if !slices.Equal(got.Levels, c.want.Levels) || got.Default != c.want.Default || c.declared.FollowsFamily() != c.follows {
			t.Errorf("%s: EffectiveThinking = %+v, want %+v", c.name, got, c.want)
		}
	}
}

// Candidates carry the family of the catalog model's client key, not of the
// upstream id the channel sends (TestRenamedUpstreamFollowsCatalogFamily),
// and whether its levels are the user's.
func TestCandidateFamily(t *testing.T) {
	ch := compatChannel(t)
	ready := map[Location]Readiness{server: {Ready: true}}
	for _, c := range []struct {
		key    string
		caps   ThinkingSupport
		family string
		custom bool
	}{
		{"claude-opus-5-5", ThinkingSupport{}, "claude", false},
		{"claude-opus-5-5", ThinkingSupport{Levels: []kernel.ThinkingLevel{kernel.ThinkingOff, kernel.ThinkingHigh}, Default: kernel.ThinkingHigh}, "claude", true},
		{"ernie-5", ThinkingSupport{}, "", false},
	} {
		caps := thinkingCaps
		caps.Thinking = c.caps
		m, err := NewCatalogModel("m", alice, "n", caps)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.SetClientKey(c.key); err != nil {
			t.Fatal(err)
		}
		if err := m.Bind(ModelBinding{Channel: "p", Upstream: "gateway-opus"}, alice); err != nil {
			t.Fatal(err)
		}
		r, err := resolveCandidates(m, map[ChannelID]*Channel{"p": ch}, ready, "alice", "")
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Candidates[0]; got.Family.Name != c.family || got.CustomThinking != c.custom || got.Thinking != c.caps.Default {
			t.Errorf("%s %v: candidate %+v", c.key, c.caps.Levels, got)
		}
	}
}

// Old TestWithin: off the ladder, a canonical level goes to the nearest
// canonical one, the stronger on a tie, never to off.
func TestNearest(t *testing.T) {
	l := func(ls ...kernel.ThinkingLevel) []kernel.ThinkingLevel { return ls }
	for _, c := range []struct {
		level  kernel.ThinkingLevel
		ladder []kernel.ThinkingLevel
		want   kernel.ThinkingLevel
	}{
		{"", l("off", "high"), ""},
		{"high", l("off", "high"), "high"},
		{"medium", l("low", "high", "max"), "high"},
		{"max", l("off", "low", "medium", "high", "xhigh"), "xhigh"},
		{"off", l("low", "high", "max"), "low"},
		{"off", l(kernel.ThinkingMinimal, "low"), kernel.ThinkingMinimal},
		{"low", l("off", "high"), "high"},
		{"high", l("off", "fast", "low", "deep"), "low"},
		{"high", l("off"), ""},
		{"ultra", l("off", "high"), ""},
	} {
		if got := Nearest(c.level, c.ladder); got != c.want {
			t.Errorf("Nearest(%q, %v) = %q, want %q", c.level, c.ladder, got, c.want)
		}
	}
}
