package control

import (
	"slices"
	"testing"
)

func TestMatchCatalogPrefersUserAndStopsOnTies(t *testing.T) {
	t.Parallel()
	own := []ModelEntry{{Key: "grok-5", Name: "Grok 5"}, {Key: "gpt-5.5", Name: "A"}, {Key: "gpt-5-5", Name: "B"}, {Key: "custom", Name: "User Model"}}
	presets := []DefaultModel{{ID: "claude-haiku-5-5", Name: "Claude Haiku 5.5"}, {ID: "grok-5", Name: "Grok 5 (built-in)"}, {ID: "gpt-5.5", Name: "P"}, {ID: "gpt_5_5", Name: "Other"}, {ID: "user-model", Name: "Another"}, {ID: "managed"}}
	ids := []string{"x-ai/grok-5", "claude-haiku-5-5-20261001", "claude-haiku-5-5-mini", "openai/gpt_5_5", "gpt-5.5", "user-model", "managed", "Grok 5 built-in", "P"}
	want := []string{"grok-5", "claude-haiku-5-5", "", "", "gpt-5.5", "custom", "", "", ""}
	if got := matchCatalog(own, presets, map[string]bool{"managed": true}, ids); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := matchCatalog(own, nil, nil, []string{"claude-haiku-5-5"}); got[0] != "" {
		t.Errorf("absent preset matched %q", got)
	}
}
