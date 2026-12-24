package app

import (
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

// Ports old TestWithLeadingField: the id goes in as the body's first
// field, even when the body names the field elsewhere; the rest of the
// body is byte for byte what it was, and a body that is not an object is
// left alone.
func TestWithLeadingField(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ in, want string }{
		{`{"model":"m","messages":[]}`, `{"user_id":"h","model":"m","messages":[]}`},
		{`{}`, `{"user_id":"h"}`},
		{" \n{ }", `{"user_id":"h" }`},
		{`{"model":"m","tools":[{"parameters":{"properties":{"user_id":{"type":"string"}}}}]}`,
			`{"user_id":"h","model":"m","tools":[{"parameters":{"properties":{"user_id":{"type":"string"}}}}]}`},
		{`{"messages":[{"content":"say \"user_id\":"}]}`, `{"user_id":"h","messages":[{"content":"say \"user_id\":"}]}`},
		{`[1]`, `[1]`},
		{``, ``},
	} {
		if got := string(withLeadingField([]byte(tt.in), "user_id", "h")); got != tt.want {
			t.Errorf("%q -> %q, want %q", tt.in, got, tt.want)
		}
	}
}

// hashEnv is alice's channel "a" with the deployment's "tagged", sending
// the owner's hash in user_id, and "plain", sending none, all serving m1
// in that order.
func hashEnv(t *testing.T, o kernel.OwnerID) *bindEnv {
	t.Helper()
	e := newBindEnv(t, "a")
	listing := []SystemListing{{Model: "m1", Upstream: "flash"}}
	s, err := NewSystemChannels([]SystemChannel{
		{ID: "tagged", Format: domain.FormatOpenAI, BaseURL: "https://ds.test", Key: kernel.NewSecret("k"),
			Models: listing, UserIDField: "user_id"},
		{ID: "plain", Format: domain.FormatOpenAI, BaseURL: "https://ds.test", Key: kernel.NewSecret("k"), Models: listing},
	}, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	e.spec.Owner = o
	e.routes.model.Scope = domain.OwnerScope(o)
	for id, c := range e.routes.chans {
		c.Scope = domain.OwnerScope(o)
		e.routes.chans[id] = c
	}
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, NewCredentials(e.creds, nil, s, nil), e.images,
		e.usage.log(), true, WithSystem(s), noBackoff)
	return e
}

// bodies are the bodies each channel was sent, by channel id, with a, the
// owner's own channel, failing so every channel is tried.
func bodies(t *testing.T, o kernel.OwnerID) map[string]string {
	t.Helper()
	e := hashEnv(t, o)
	e.sender.script["a"] = failing(11, 503, overloaded)
	e.sender.script["managed:tagged"] = failing(11, 503, overloaded)
	if _, err := e.run(t, nil, false); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, r := range e.sender.sent {
		out[r.Attempt.ChannelID] = string(r.Body)
	}
	return out
}

// Ports old TestManagedTransportSendsUserHash: a deployment channel with
// UserIDField sends each owner's stable hash in it, never the owner id;
// owners get different hashes; a channel without the field, and the
// owner's own channel, are sent unchanged.
func TestSystemChannelSendsUserHash(t *testing.T) {
	t.Parallel()
	a1, a2, b := bodies(t, "alice"), bodies(t, "alice"), bodies(t, "bob")
	tagged := a1["managed:tagged"]
	if !strings.HasPrefix(tagged, `{"user_id":"`) || tagged != a2["managed:tagged"] || tagged == b["managed:tagged"] ||
		strings.Contains(tagged, "alice") || len(tagged) != len(`{"user_id":""}`)+32 {
		t.Fatalf("alice %s / %s, bob %s", tagged, a2["managed:tagged"], b["managed:tagged"])
	}
	if a1["a"] != "{}" || a1["managed:plain"] != "{}" {
		t.Fatalf("own %s, plain %s", a1["a"], a1["managed:plain"])
	}
}

func TestAttemptPassesUserID(t *testing.T) {
	t.Parallel()
	key := []byte("0123456789abcdef0123456789abcdef")
	s := &SystemChannels{hashKey: key}
	if got := s.userID(""); got != "" {
		t.Fatalf("empty owner = %q, want empty", got)
	}
	if got := (&SystemChannels{}).userID("alice"); got != "" {
		t.Fatalf("empty key = %q, want empty", got)
	}

	e := hashEnv(t, "alice")
	if _, err := e.run(t, nil, false); err != nil {
		t.Fatal(err)
	}
	if len(e.chats.configs) == 0 {
		t.Fatal("expected at least one model config")
	}
	want := userHash(key, "alice")
	for i, cfg := range e.chats.configs {
		if cfg.UserID != want {
			t.Fatalf("cfg[%d].UserID = %q, want %q", i, cfg.UserID, want)
		}
	}
}
