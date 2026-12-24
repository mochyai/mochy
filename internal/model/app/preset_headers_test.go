package app

import (
	"context"
	"slices"
	"testing"
)

// presetEnv is a bind env of one channel at base, headers set for site.
func presetEnv(t *testing.T, base, site string) *bindEnv {
	t.Helper()
	e := newBindEnv(t, "ch")
	snap := e.routes.chans["ch"]
	snap.BaseURL = base
	e.routes.chans["ch"] = snap
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true, WithSiteURL(site), noBackoff)
	return e
}

// Port of TestChatSendsTheChannelsHeaders (main #161): a known channel's
// headers, with the site address, go on its chat requests; a header whose
// value is empty, and a channel that has none, add nothing. Every channel's
// requests name Mochy as their only User-Agent, over the row's own.
func TestChatSendsPresetHeaders(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, base, site string
		want             map[string]string
		absent           []string
	}{
		{"openrouter", "https://openrouter.ai/api/v1", "https://chat.example.com",
			map[string]string{"Http-Referer": "https://chat.example.com", "X-Openrouter-Title": "Mochy"}, nil},
		{"openrouter without site", "https://openrouter.ai/api/v1", "",
			map[string]string{"X-Openrouter-Title": "Mochy"}, []string{"Http-Referer"}},
		{"aihubmix empty app code", "https://aihubmix.com/v1", "https://chat.example.com", nil, []string{"App-Code"}},
		{"unknown channel", "https://relay.example.com/v1", "https://chat.example.com", nil,
			[]string{"Http-Referer", "X-Openrouter-Title"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := presetEnv(t, tt.base, tt.site)
			b, err := e.router.Bind(context.Background(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			var n int
			if _, err := agentRun(t, b, false, &n); err != nil {
				t.Fatal(err)
			}
			if len(e.sender.sent) != 1 {
				t.Fatalf("sent %d", len(e.sender.sent))
			}
			h := e.sender.sent[0].Header
			for k, v := range tt.want {
				if h.Get(k) != v {
					t.Errorf("%s = %q, want %q (%v)", k, h.Get(k), v, h)
				}
			}
			for _, k := range tt.absent {
				if _, has := h[k]; has {
					t.Errorf("%s sent: %v", k, h)
				}
			}
			if ua := h.Values("User-Agent"); !slices.Equal(ua, []string{"Mochy"}) {
				t.Errorf("User-Agent = %q, want only Mochy", ua)
			}
			if h.Get("X-Loc") != "server" {
				t.Errorf("the format's own headers are kept: %v", h)
			}
		})
	}
}
